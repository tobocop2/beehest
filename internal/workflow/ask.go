package workflow

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

// The keywords of a wait that name who answers and what an answer may be.
const (
	fromKeyword    = "to"
	quorumKeyword  = "quorum"
	choicesKeyword = "choices"
	remindKeyword  = "remind"
	holdsKeyword   = "holds"
	// viaKeyword names the pull request or issue whose comments answer a wait with people.
	viaKeyword = "via"
)

// maxVia keeps the number of a forge item inside the range that every forge reads.
const maxVia = 1 << 31

// CheckViaNumber refuses a number of a forge item that is not a whole number of 1 or more.
func CheckViaNumber(n int) error {
	if n < 1 || n >= maxVia {
		return errors.New("via must be the number of a pull request or issue, a whole number of 1 or more")
	}

	return nil
}

// CheckVia refuses a wait that sets one of `to` and `via` without the other: the people who answer and the item whose comments they answer on go together.
func CheckVia(hasPeople, hasVia bool) error {
	switch {
	case hasPeople && !hasVia:
		return errors.New("to needs `via`, the number of the pull request or issue whose comments answer. Add via = 12 to the call, or leave to out")
	case hasVia && !hasPeople:
		return errors.New("via needs `to`, the people whose comments answer. Add to = [...] to the call, or leave via out")
	}

	return nil
}

// viaRule is the rule of the via keyword. The unpack check has refused a value that is not an int or does not fit an int64 before this rule runs.
// If one still arrives, the number stays 0, which CheckViaNumber refuses, and the error of the read is part of the refusal.
func viaRule(v starlark.Value) error {
	var n int64

	err := starlark.AsInt(v, &n)

	return errors.Join(err, CheckViaNumber(int(min(n, maxVia))))
}

// Remind reads the reminders of a wait: a list of shares of the window, each above 0 and below 1, from the smallest to the largest, with no share twice.
func Remind(v starlark.Value) ([]float64, error) {
	seq, ok := v.(starlark.Indexable)
	if !ok {
		return nil, errors.New("remind must be a list of shares of the window, such as [0.5, 0.9]")
	} else if seq.Len() == 0 {
		return nil, errors.New("remind is an empty list. Leave the argument out, or give at least one share")
	}

	var shares []float64

	for i := range seq.Len() {
		share, err := nextShare(shares, seq.Index(i))
		if err != nil {
			return nil, err
		}

		shares = append(shares, share)
	}

	return shares, nil
}

// nextShare reads one share of a remind list that follows the shares before it.
func nextShare(before []float64, v starlark.Value) (float64, error) {
	share, isNumber := starlark.AsFloat(v)

	switch {
	case !isNumber || math.IsNaN(share) || share <= 0 || share >= 1:
		return 0, fmt.Errorf("remind holds %s, which is not a share of the window. Use a number above 0 and below 1, such as 0.5", v)
	case slices.Contains(before, share):
		return 0, fmt.Errorf("remind holds %s twice", v)
	case len(before) > 0 && share < before[len(before)-1]:
		return 0, fmt.Errorf("remind holds %s after %s. List the shares from the smallest to the largest", v, strconv.FormatFloat(before[len(before)-1], 'g', -1, 64))
	}

	return share, nil
}

// CheckRemind refuses reminders that have no window to divide or no people to tell. The caller asks for a wait that sets remind. Each flag is true when the call sets that keyword.
func CheckRemind(hasDeadline, hasPeople bool) error {
	switch {
	case !hasDeadline:
		return errors.New("remind needs `timeout`, the window that the shares divide. Add timeout = \"48h\" to the call, or leave remind out")
	case !hasPeople:
		return errors.New("remind needs `to`, the people who get the reminders. Add to = [...] to the call, or leave remind out")
	}

	return nil
}

// Names reads a list of names that are each text, with no empty name, no name with spaces around it and no name twice.
// The keyword is one of `to` and `choices`, and it names the list in the error.
func Names(keyword string, v starlark.Value) ([]string, error) {
	names, err := Words(keyword, v)
	if err != nil {
		return nil, err
	}

	return names, CheckNames(keyword, names)
}

// OptionalNames is Names for a keyword that the call may leave out. An absent keyword gives no names.
func OptionalNames(keyword string, v starlark.Value) ([]string, error) {
	if v == nil {
		return nil, nil
	}

	return Names(keyword, v)
}

// CheckNames refuses a list of names that is empty, holds an empty name or a name with spaces around it, or holds a name twice.
func CheckNames(keyword string, names []string) error {
	if len(names) == 0 {
		return fmt.Errorf("%s is an empty list. Leave the argument out, or name at least one", keyword)
	}

	for i, name := range names {
		switch {
		case name == "" || name != strings.TrimSpace(name):
			return fmt.Errorf("%s holds %q, which is empty or has spaces around it", keyword, name)
		case slices.Contains(names[:i], name):
			return fmt.Errorf("%s holds %q twice", keyword, name)
		}
	}

	return nil
}

// Quorum reads the quorum of a wait: a whole number of 1 or more.
func Quorum(v starlark.Value) (int, error) {
	count, ok := v.(starlark.Int)
	if !ok {
		return 0, errors.New("quorum must be a whole number of 1 or more")
	}

	n, ok := count.Int64()
	if !ok || n < 1 || n > maxQuorum {
		return 0, errors.New("quorum must be a whole number of 1 or more")
	}

	return int(n), nil
}

// maxQuorum keeps a quorum that no list of names can reach from overflowing the check against the length of the list.
const maxQuorum = 1 << 20

// CheckQuorum refuses a quorum that no answer from the named people can reach. A quorum of 0 means the call set none.
func CheckQuorum(quorum int, from []string) error {
	switch {
	case quorum == 0:
		return nil
	case len(from) == 0:
		return errors.New("quorum needs `to`, the list of people who answer. Add to = [...] to the call, or leave quorum out")
	case quorum > len(from):
		return fmt.Errorf("quorum is %d, and `to` names %d people. Lower the quorum, or name more people", quorum, len(from))
	}

	return nil
}

// waitParams are the keywords of a wait: the question, a deadline, the people who answer, how many of them must, the texts an answer may be, the name, and the schema of the answer.
func waitParams() []Param {
	return []Param{
		byPosition(opt("question", KindText)), ruled("timeout", KindText, deadlineRule("timeout")),
		ruled(fromKeyword, KindList, fromRule), ruled(quorumKeyword, KindInt, quorumRule), ruled(choicesKeyword, KindList, choicesRule),
		ruled(remindKeyword, KindList, remindRule), opt(nameKeyword, KindText), ruled(schemaKeyword, KindAny, schemaRule), opt(holdsKeyword, KindText),
		ruled(viaKeyword, KindInt, viaRule),
	}
}

func remindRule(v starlark.Value) error {
	_, err := Remind(v)

	return err
}

func fromRule(v starlark.Value) error {
	_, err := Names(fromKeyword, v)

	return err
}

func choicesRule(v starlark.Value) error {
	_, err := Names(choicesKeyword, v)

	return err
}

func quorumRule(v starlark.Value) error {
	_, err := Quorum(v)

	return err
}

// asking checks the rule of a wait that ties quorum to from. The check reads the lists that are literals of text, and leaves the rest to the run.
func (g *graph) asking(call *syntax.CallExpr, params []Param) {
	index := func(name string) int {
		return slices.IndexFunc(params, func(p Param) bool { return p.Name == name })
	}

	g.pairing(call, index)

	arg := argument(call, quorumKeyword, index(quorumKeyword))
	quorum, ok := literalQuorum(arg)

	fromArg := argument(call, fromKeyword, index(fromKeyword))
	from, known := textList(fromArg)

	// An empty list is reported by the rule of its keyword.
	if !ok || !known || (fromArg != nil && len(from) == 0) {
		return
	}

	if err := CheckQuorum(quorum, from); err != nil {
		g.report(placeOf(syntax.Start(arg)), waitName+": "+err.Error()+".")
	}
}

// pairing checks the keywords of a wait that need another keyword beside them: remind and via.
func (g *graph) pairing(call *syntax.CallExpr, index func(string) int) {
	g.reminding(call, index)
	g.forging(call, index)
}

// forging checks that a wait sets `to` and `via` together. The check reads only whether the keywords are there.
func (g *graph) forging(call *syntax.CallExpr, index func(string) int) {
	people := argument(call, fromKeyword, index(fromKeyword))
	item := argument(call, viaKeyword, index(viaKeyword))

	if err := CheckVia(people != nil, item != nil); err != nil {
		at := cmp.Or(people, item)
		g.report(placeOf(syntax.Start(at)), waitName+": "+err.Error()+".")
	}
}

// reminding checks that a wait with reminders sets a deadline and names people. The check reads only whether the keywords are there.
func (g *graph) reminding(call *syntax.CallExpr, index func(string) int) {
	remind := argument(call, remindKeyword, index(remindKeyword))
	if remind == nil {
		return
	}

	hasDeadline := argument(call, "timeout", index("timeout")) != nil
	hasPeople := argument(call, fromKeyword, index(fromKeyword)) != nil

	if err := CheckRemind(hasDeadline, hasPeople); err != nil {
		g.report(placeOf(syntax.Start(remind)), waitName+": "+err.Error()+".")
	}
}

// literalQuorum is the quorum of an argument that is a literal whole number of 1 or more. Any other value is left to the rule of the keyword and to the run.
func literalQuorum(arg syntax.Expr) (int, bool) {
	if arg == nil {
		return 0, false
	}

	value, isLiteral := literalValue(arg)
	if !isLiteral {
		return 0, false
	}

	quorum, err := Quorum(value)

	return quorum, err == nil
}
