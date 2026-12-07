package workflow

import (
	"slices"

	"go.starlark.net/syntax"
)

// peopleWaits lists the wait calls that name people in a parsed file. A name that the file defines is not the builtin.
func peopleWaits(file string, parsed *syntax.File) []Diagnostic {
	shadowed := definedNames(parsed)

	var calls []Diagnostic

	syntax.Walk(parsed, func(n syntax.Node) bool {
		call, ok := n.(*syntax.CallExpr)
		if !ok || callee(call) != waitName || slices.Contains(shadowed, waitName) || !namesKeyword(call, fromKeyword) {
			return true
		}

		at := placeOf(call.Lparen)
		at.File = file
		calls = append(calls, at)

		return true
	})

	return calls
}
