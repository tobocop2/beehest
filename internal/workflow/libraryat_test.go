package workflow_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/syntax"
)

// A workflow that fetched a pull request can still call the library, because each gate and command call of the library says that it uses the item folder.
func TestLibrary_EachGateAndCommandCallSaysWhatItTests(t *testing.T) {
	t.Parallel()

	files, err := filepath.Glob("lib/*.star")
	require.NoError(t, err)

	calls := 0

	for _, file := range files {
		parsed, err := (&syntax.FileOptions{}).Parse(file, nil, 0)
		require.NoError(t, err)

		syntax.Walk(parsed, func(node syntax.Node) bool {
			if call, ok := node.(*syntax.CallExpr); ok && testsAFolder(call) {
				calls++

				start, _ := call.Span()
				assert.Contains(t, keywordsOfCall(call), "at", start.String())
			}

			return true
		})
	}

	assert.Positive(t, calls, "the library holds no gate or command call")
}

// testsAFolder says whether the call is a gate or a command call.
func testsAFolder(call *syntax.CallExpr) bool {
	name, ok := call.Fn.(*syntax.Ident)

	return ok && (name.Name == "gate" || name.Name == "command")
}

// keywordsOfCall returns the names of the keyword arguments of the call.
func keywordsOfCall(call *syntax.CallExpr) []string {
	var names []string

	for _, arg := range call.Args {
		if pair, ok := arg.(*syntax.BinaryExpr); ok && pair.Op == syntax.EQ {
			if name, ok := pair.X.(*syntax.Ident); ok {
				names = append(names, name.Name)
			}
		}
	}

	return names
}
