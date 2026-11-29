package workflow

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"go.starlark.net/syntax"
)

// parentTarget is the value of the of keyword of item_read that names the parent of the item of the run.
const parentTarget = "parent"

// CheckParentReads returns one diagnostic for each item_read call with the literal of = "parent" in the workflow file and the files it loads.
// The tracker of the project has no parent link between its items, and the engine refuses such a call at run time. A value that the file computes is left to the engine.
// It runs no workflow code.
// The others are the names of the trackers that have a parent link. The message offers them as the way out.
func (c Checker) CheckParentReads(file, project, tracker string, others []string) []Diagnostic {
	var found []Diagnostic

	for _, call := range c.scan(file).parentReads {
		call.Text = fmt.Sprintf("item_read reads a parent, and project %s uses the tracker %q, which has no parent link between items. Remove the call, or use the %s tracker.", project, tracker, QuotedNames(others))
		found = append(found, call)
	}

	return found
}

// QuotedNames writes names in quotes, joined as a choice: "a", "b" or "c". A message uses it to offer a list of names.
func QuotedNames(names []string) string {
	if len(names) == 0 {
		return ""
	}

	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = strconv.Quote(name)
	}

	last := quoted[len(quoted)-1]
	head := quoted[:len(quoted)-1]

	if len(head) == 0 {
		return last
	}

	return strings.Join(head, ", ") + " or " + last
}

// parentReads lists the item_read calls with the literal of = "parent" in a parsed file. A name that the file defines is not the builtin.
func parentReads(file string, parsed *syntax.File) []Diagnostic {
	shadowed := definedNames(parsed)

	var calls []Diagnostic

	syntax.Walk(parsed, func(n syntax.Node) bool {
		call, ok := n.(*syntax.CallExpr)
		if !ok || callee(call) != itemReadName || slices.Contains(shadowed, itemReadName) {
			return true
		}

		if target, isText := literal(argument(call, ofKeyword, 0)); isText && target == parentTarget {
			at := placeOf(call.Lparen)
			at.File = file
			calls = append(calls, at)
		}

		return true
	})

	return calls
}
