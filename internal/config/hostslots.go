package config

import (
	"fmt"
	"maps"
	"slices"
	"strconv"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"

	"github.com/tobocop2/beehest/internal/model"
)

// wholeHostText is the count of a class whose jobs take the whole host, as a project file writes it.
const wholeHostText = "all"

// slotTable is the slots argument of the host block: a dict of slot class names to counts. The range of the counts is checked later, with the position of the block.
type slotTable map[string]slotValue

// slotValue is the count of a class, or whole for the text "all".
type slotValue struct {
	count starlark.Int
	whole bool
}

// wholeClass is the first class in name order whose jobs take the whole host, or empty.
func (t slotTable) wholeClass() string {
	for _, class := range slices.Sorted(maps.Keys(t)) {
		if t[class].whole {
			return class
		}
	}

	return ""
}

// Unpack stores a dict of class names to whole numbers or "all". It refuses any other value, and the refusal of a count names its class.
func (t *slotTable) Unpack(v starlark.Value) error {
	dict, ok := v.(*starlark.Dict)
	if !ok {
		return fmt.Errorf("`host.slots`: got %s, want a dict of class names to counts", v.Type())
	}

	*t = slotTable{}

	for _, item := range dict.Items() {
		class, count, err := slotEntry(item)
		if err != nil {
			return err
		}

		(*t)[class] = count
	}

	return nil
}

// slotEntry reads one entry of the dict: a class name and its count.
func slotEntry(item starlark.Tuple) (string, slotValue, error) {
	class, isText := starlark.AsString(item[0])
	if !isText {
		return "", slotValue{}, fmt.Errorf("`host.slots` has the key %s, want a class name", item[0].String())
	}

	value, err := slotCount(class, item[1])

	return class, value, err
}

// slotCount reads the count of a class: a whole number or "all".
func slotCount(class string, value starlark.Value) (slotValue, error) {
	switch count := value.(type) {
	case starlark.Int:
		return slotValue{count: count}, nil
	case starlark.String:
		if string(count) == wholeHostText {
			return slotValue{whole: true}, nil
		}

		return slotValue{}, fmt.Errorf("`host.slots` class %q is %q, want a whole number from 0 up, or %q", class, string(count), wholeHostText)
	}

	return slotValue{}, fmt.Errorf("`host.slots` class %q holds a %s, want a whole number from 0 up, or %q", class, value.Type(), wholeHostText)
}

// slotsOf checks the slot classes of a host block and returns them. A block that names none gives nil.
func slotsOf(at syntax.Position, table slotTable) (map[string]int, error) {
	if len(table) == 0 {
		return nil, nil //nolint:nilnil // a host that names no class has no slot map
	}

	slots := make(map[string]int, len(table))

	for _, class := range slices.Sorted(maps.Keys(table)) {
		if err := checkClass(at, class); err != nil {
			return nil, err
		}

		count, err := table[class].slots(at, class)
		if err != nil {
			return nil, err
		}

		slots[class] = count
	}

	return slots, nil
}

// slots checks the count of the class and returns it, or model.WholeHostSlots for a class that takes the whole host.
func (v slotValue) slots(at syntax.Position, class string) (int, error) {
	if v.whole {
		return model.WholeHostSlots, nil
	}

	count, fits := v.count.Int64()
	if !fits || count < 0 || count > maxCount {
		return 0, refuseAt(at, "`host.slots` class %q must be zero or above and at most %d; got %s. Fix the value.", class, maxCount, v.count)
	}

	return int(count), nil
}

// checkClass refuses the name of the class of the gates and a name that is not a plain word.
func checkClass(at syntax.Position, class string) error {
	if class == model.GateClass {
		return refuseAt(at, "`host.slots` has the class %q, which belongs to the gates. Set the number of gates in `host.gate_slots`.", class)
	}

	if !model.SlotClassPattern.MatchString(class) {
		return refuseAt(at, "`host.slots` has the class %q. Use letters, digits, dot, underscore and hyphen, and start with a letter or a digit.", class)
	}

	return nil
}

// SlotCount returns the number of jobs of one slot class that a build host runs at once, and whether any project names the class on the host. A host refuses a class that is named with 0.
// Projects share a host by name. The config load refuses two projects that give different counts for one class on one host, so every project that names the class gives the same count.
func SlotCount(projects map[string]Project, cluster, class string) (int, bool) {
	for _, name := range slices.Sorted(maps.Keys(projects)) {
		if count, named := projects[name].slotsOn(cluster)[class]; named {
			return count, true
		}
	}

	return 0, false
}

// TakesWholeHost reports whether a job of the class takes the whole host. The config load makes every project that names the class on the host agree.
func TakesWholeHost(projects map[string]Project, cluster, class string) bool {
	for _, project := range projects {
		if block := project.blockOn(cluster); block != nil && block.Slots[class] == model.WholeHostSlots {
			return true
		}
	}

	return false
}

// slotsOn is the slot counts of the block of the cluster. It is nil when the project does not declare the cluster or the cluster has no block.
func (p Project) slotsOn(cluster string) map[string]int {
	if block := p.blockOn(cluster); block != nil {
		return SlotCaps(block)
	}

	return nil
}

// blockOn is the host block of the cluster, or nil when the project does not declare the cluster or the cluster has no block.
func (p Project) blockOn(cluster string) *model.HostConfig {
	chosen, err := p.HostFor(cluster)
	if err != nil {
		return nil
	}

	return p.HostOf(chosen)
}

// slotProblems refuses two projects that name one host and give different counts for one slot class. A host has one capacity, so the projects cannot
// each set it. Equal counts are fine.
func (c Config) slotProblems() Problems {
	var problems Problems

	seen := map[hostClass]slotClaim{}

	for _, name := range slices.Sorted(maps.Keys(c.Projects)) {
		project := c.Projects[name]

		for _, host := range project.DeclaredHosts() {
			if block := project.HostOf(host); block != nil {
				problems = append(problems, claimSlots(seen, name, host, writtenSlots(block))...)
			}
		}
	}

	return problems
}

// SlotCaps is the number of jobs of each class that a host runs at once: the slot counts of its block, the gate slots under the reserved class, and the default class when the block does not name it.
// A class whose jobs take the whole host runs one job at once. A class with 0 is refused.
func SlotCaps(host *model.HostConfig) map[string]int {
	caps := writtenSlots(host)

	for class, count := range caps {
		if count == model.WholeHostSlots {
			caps[class] = 1
		}
	}

	return caps
}

// writtenSlots is the slot counts of a host block with the gate slots and the default class added. A class whose jobs take the whole host keeps model.WholeHostSlots.
func writtenSlots(host *model.HostConfig) map[string]int {
	counts := maps.Clone(host.Slots)

	if counts == nil {
		counts = map[string]int{}
	}

	if _, named := counts[model.DefaultClass]; !named {
		counts[model.DefaultClass] = model.DefaultSlots
	}

	counts[model.GateClass] = host.GateSlots

	return counts
}

// slotText is a slot count as a project file writes it.
func slotText(count int) string {
	if count == model.WholeHostSlots {
		return strconv.Quote(wholeHostText)
	}

	return strconv.Itoa(count)
}

// hostClass is one slot class on one build host.
type hostClass struct{ host, class string }

// slotClaim is the count that a project gives to a hostClass.
type slotClaim struct {
	project string
	count   int
}

// claimSlots records the counts that a project gives on a host in seen, and refuses a count that differs from the count of an earlier project.
func claimSlots(seen map[hostClass]slotClaim, project, host string, slots map[string]int) Problems {
	var problems Problems

	for _, class := range slices.Sorted(maps.Keys(slots)) {
		key := hostClass{host, class}

		first, known := seen[key]
		if !known {
			seen[key] = slotClaim{project, slots[class]}

			continue
		}

		if first.count != slots[class] {
			problems = append(problems, refuse("projects %s and %s both use host %s and give a different count for the slot class %q: %s and %s. A host has one count for each class. Give both projects the same count in `slots` of the `host` block.",
				first.project, project, host, class, slotText(first.count), slotText(slots[class])))
		}
	}

	return problems
}
