package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// marksReady says if the call can mark a pull request ready: a SetDraft call whose last argument is not the literal true.
func marksReady(node ast.Node) bool {
	call, ok := node.(*ast.CallExpr)
	if !ok || len(call.Args) == 0 {
		return false
	}

	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != "SetDraft" {
		return false
	}

	flag, named := call.Args[len(call.Args)-1].(*ast.Ident)

	return !named || flag.Name != "true"
}

// readyCallers lists each production file under the folders with a call that can mark a pull request ready, once for each call. The contract test of the forges is no production file.
func readyCallers(t *testing.T, folders ...string) []string {
	t.Helper()

	var found []string

	for _, folder := range folders {
		require.NoError(t, filepath.WalkDir(filepath.Join("..", "..", folder), func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.Contains(path, "forgetest") {
				return err
			}

			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}

			ast.Inspect(file, func(node ast.Node) bool {
				if marksReady(node) {
					found = append(found, strings.TrimPrefix(filepath.ToSlash(path), "../../"))
				}

				return true
			})

			return nil
		}))
	}

	return found
}

// TestReady_OnlyTheGuardedMergeAndTheRoundSyncMarkAPullRequestReady lists the calls that can mark a pull request ready. A new one must run the guards of the merge first.
func TestReady_OnlyTheGuardedMergeAndTheRoundSyncMarkAPullRequestReady(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"internal/merge/finish.go", "internal/roundsync/sync.go"}, readyCallers(t, "cmd", "internal"))
}
