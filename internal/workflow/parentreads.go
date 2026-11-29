package workflow

import (
	"fmt"
	"slices"

	"go.starlark.net/syntax"
)

// parentTarget is the value of the of keyword of item_read that names the parent of the item of the run.
const parentTarget = "parent"

// CheckParentReads returns one diagnostic for each item_read call with the literal of = "parent" in the workflow file and the files it loads.
// The tracker of the project has no parent link between its items, and the engine refuses such a call at run time. A value that the file computes is left to the engine.
// It runs no workflow code.
func (c Checker) CheckParentReads(file, project, tracker string) []Diagnostic {
	var found []Diagnostic

	for _, call := range c.scan(file).parentReads {
		call.Text = fmt.Sprintf("item_read reads a parent, and project %s uses the tracker %q, which has no parent link between items. Remove the call, or use the \"local\", \"beads\" or \"github\" tracker.", project, tracker)
		found = append(found, call)
	}

	return found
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
