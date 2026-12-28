package config

import (
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/model"
)

const (
	pressureKeyName = "host.max_memory_pressure"
	loadKeyName     = "host.target_load"
	memoryKeyName   = "host.slot_memory"
	cleanupKeyName  = "host.cleanup_command"
	maxPressure     = 100
	// sizeUnits holds the unit letters of a memory size. The position of a letter is its power of 1024.
	sizeUnits = "_KMGT"
	// bitsPerUnit is the number of bits that one unit letter adds to a size.
	bitsPerUnit = 10
)

// memorySize is the text of one value of host.slot_memory: a whole number above zero with an optional unit letter.
var memorySize = regexp.MustCompile(`^([1-9][0-9]*)([KMGT]?)$`)

// pressureKey is the max_memory_pressure argument of the host block. The range is checked later, with the position of the block.
type pressureKey struct {
	Value starlark.Int
	Set   bool
}

// Unpack stores a whole number. It refuses any other value.
func (k *pressureKey) Unpack(v starlark.Value) error {
	value, ok := v.(starlark.Int)
	if !ok {
		return fmt.Errorf("`%s`: got %s, want a whole number from 0 to %d", pressureKeyName, v.Type(), maxPressure)
	}

	k.Value, k.Set = value, true

	return nil
}

// loadKey is the target_load argument of the host block. The range is checked later, with the position of the block.
type loadKey struct {
	Value float64
	Set   bool
}

// Unpack stores an int or a float. It refuses any other value.
func (k *loadKey) Unpack(v starlark.Value) error {
	value, ok := starlark.AsFloat(v)
	if !ok {
		return fmt.Errorf("`%s`: got %s, want a number from 0 to %d", loadKeyName, v.Type(), model.MaxTargetLoad)
	}

	k.Value, k.Set = value, true

	return nil
}

// memoryKey is the slot_memory argument of the host block: a dict of slot class names to size texts. The classes and the sizes are checked later, with the position of the block.
type memoryKey struct {
	Value map[string]string
	Set   bool
}

// Unpack stores a dict of class names to texts. It refuses any other value.
func (k *memoryKey) Unpack(v starlark.Value) error {
	dict, ok := v.(*starlark.Dict)
	if !ok {
		return fmt.Errorf("`%s`: got %s, want a dict of class names to sizes", memoryKeyName, v.Type())
	}

	k.Value, k.Set = map[string]string{}, true

	for _, item := range dict.Items() {
		class, named := starlark.AsString(item[0])
		size, sized := starlark.AsString(item[1])

		if !named || !sized {
			return fmt.Errorf("`%s` holds %s: %s, want a class name and a size such as \"4G\"", memoryKeyName, describe(item[0]), describe(item[1]))
		}

		k.Value[class] = size
	}

	return nil
}

// checkAdmissionKeys refuses an admission key on a provider that does not take it. The refusal names the key and the providers that take it.
func checkAdmissionKeys(raw rawHost, provider model.HostProvider, entry *Entry, registry Adapters) error {
	if entry.Admission {
		return nil
	}

	for _, key := range []struct {
		name string
		set  bool
	}{{pressureKeyName, raw.MaxMemoryPressure.Set}, {loadKeyName, raw.TargetLoad.Set}, {memoryKeyName, raw.SlotMemory.Set}} {
		if key.set {
			return refuseAt(raw.At, "`%s` is not allowed for provider %q: only the providers %s take it. Remove the key.", key.name, provider, providersThat(registry, func(entry *Entry) bool { return entry.Admission }))
		}
	}

	return nil
}

// providersThat lists the host providers whose entry passes takes, in name order.
func providersThat(registry Adapters, takes func(*Entry) bool) string {
	var names []string

	for provider, entry := range registry.Hosts {
		if takes(entry) {
			names = append(names, string(provider))
		}
	}

	slices.Sort(names)

	return strings.Join(names, ", ")
}

// fillAdmission sets the admission keys of host. A key that the block leaves out stays zero.
func fillAdmission(raw rawHost, host *model.HostConfig) error {
	if raw.MaxMemoryPressure.Set {
		percent, fits := raw.MaxMemoryPressure.Value.Int64()
		if !fits || percent < 0 || percent > maxPressure {
			return refuseAt(raw.At, "`%s` must be a whole number from 0 to %d; got %s. Fix the value.", pressureKeyName, maxPressure, raw.MaxMemoryPressure.Value)
		}

		host.MaxMemoryPressure = int(percent)
	}

	if raw.TargetLoad.Set {
		if load := raw.TargetLoad.Value; math.IsNaN(load) || load < 0 || load > model.MaxTargetLoad {
			return refuseAt(raw.At, "`%s` must be a number from 0 to %d; got %s. Fix the value.", loadKeyName, model.MaxTargetLoad, strconv.FormatFloat(load, 'g', -1, 64))
		}

		host.TargetLoad = raw.TargetLoad.Value
	}

	return fillSlotMemory(raw, host)
}

// fillSlotMemory sets host.slot_memory. A class must be a class of host.slots, or the default class, or the class of the gates.
func fillSlotMemory(raw rawHost, host *model.HostConfig) error {
	if len(raw.SlotMemory.Value) == 0 {
		return nil
	}

	for _, class := range slices.Sorted(maps.Keys(raw.SlotMemory.Value)) {
		if _, named := raw.Slots[class]; !named && class != model.DefaultClass && class != model.GateClass {
			return refuseAt(raw.At, "`%s` has the class %q, which `host.slots` does not name. Use a class of `host.slots`, %q or %q.", memoryKeyName, class, model.DefaultClass, model.GateClass)
		}

		if size := raw.SlotMemory.Value[class]; !sizeFits(size) {
			return refuseAt(raw.At, "`%s` class %q must be a whole number above zero with an optional K, M, G or T, such as \"4G\"; got %q. Fix the value.", memoryKeyName, class, size)
		}
	}

	host.SlotMemory = maps.Clone(raw.SlotMemory.Value)

	return nil
}

// sizeFits reports whether text is a size that systemd reads: a whole number above zero with an optional unit, in at most 64 bits.
func sizeFits(text string) bool {
	parts := memorySize.FindStringSubmatch(text)
	if parts == nil {
		return false
	}

	number, err := strconv.ParseUint(parts[1], 10, 64)

	return err == nil && number <= math.MaxUint64>>(strings.Index(sizeUnits, parts[2])*bitsPerUnit)
}
