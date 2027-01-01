package flow

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// bareRewindQueues lists, by the function that holds it, each call of WithRewindQueue that has no WithRewindQueuePartitionKey beside it
// in the same option list. src is nil to read the file. A rewind that names a queue and no partition keeps the old partition key since DBOS v1.10.0
// (dbos-inc/dbos-transact-golang#542), so such a call is safe only on a queue that has no partition.
func bareRewindQueues(t *testing.T, name string, src any) []string {
	t.Helper()

	parsed, err := parser.ParseFile(token.NewFileSet(), name, src, 0)
	require.NoError(t, err)

	var (
		bare  []string
		stack []ast.Node
	)

	ast.Inspect(parsed, func(node ast.Node) bool {
		if node == nil {
			stack = stack[:len(stack)-1]

			return true
		}

		stack = append(stack, node)

		call, ok := node.(*ast.CallExpr)
		if !ok || calledName(call) != "WithRewindQueue" || len(stack) < 2 {
			return true
		}

		if !hasSibling(stack[len(stack)-2], "WithRewindQueuePartitionKey") {
			bare = append(bare, enclosingFunc(stack))
		}

		return true
	})

	return bare
}

// calledName is the name of the function that a call names, without its package.
func calledName(call *ast.CallExpr) string {
	switch fun := call.Fun.(type) {
	case *ast.SelectorExpr:
		return fun.Sel.Name
	case *ast.Ident:
		return fun.Name
	}

	return ""
}

// hasSibling reports whether the list of a literal, or the arguments of a call, hold a call of the named function.
func hasSibling(parent ast.Node, name string) bool {
	var list []ast.Expr

	switch parent := parent.(type) {
	case *ast.CompositeLit:
		list = parent.Elts
	case *ast.CallExpr:
		list = parent.Args
	}

	for _, expr := range list {
		if call, ok := expr.(*ast.CallExpr); ok && calledName(call) == name {
			return true
		}
	}

	return false
}

// enclosingFunc is the name of the innermost function declaration on the stack.
func enclosingFunc(stack []ast.Node) string {
	for i := len(stack) - 1; i >= 0; i-- {
		if decl, ok := stack[i].(*ast.FuncDecl); ok {
			return decl.Name.Name
		}
	}

	return ""
}

// bareRewindQueuesOfFlow lists the bare calls of WithRewindQueue in the production files of this package.
func bareRewindQueuesOfFlow(t *testing.T) []string {
	t.Helper()

	files, err := filepath.Glob("*.go")
	require.NoError(t, err)

	var bare []string

	for _, name := range files {
		if !strings.HasSuffix(name, "_test.go") {
			bare = append(bare, bareRewindQueues(t, name, nil)...)
		}
	}

	return bare
}

// An item rewind names its items queue and no partition. That is safe because an items queue has no partition. The three callers are the one that
// puts a canceled item back on its queue, the one that puts a closed run or a run with a canceled phase back on that same queue (it gets the queue from the first caller, or none), and the one that names the queue of a failed item. A rewind onto a partitioned queue fails this test until
// it passes the partition too.
//
// leaveForRun names the held queue, which no engine serves and which has no partition limit. It keeps the partition key on purpose:
// the run of the job puts the job back on its own queue with that key, in rewindAtEnd, which keeps the key because it is the slot of the job.
func TestRewind_OnlyTheItemRewindsNameAQueueWithoutAPartition(t *testing.T) {
	t.Parallel()

	assert.ElementsMatch(t, []string{"leaveForRun", "reopenAgain", "rewindAtEnd", "rewindOnQueue", "rewindQueue"}, bareRewindQueuesOfFlow(t),
		"a rewind that names a queue and no partition keeps the old partition key: pass the partition, or add the caller here only if its queue has none")
}

// The pin above holds only while the items queues have no partition limit.
func TestRewind_TheItemQueuesHaveNoPartitionLimit(t *testing.T) {
	t.Parallel()

	parsed, err := parser.ParseFile(token.NewFileSet(), "engine.go", nil, 0)
	require.NoError(t, err)

	found := false

	for _, decl := range parsed.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "registerDepths" {
			continue
		}

		found = true

		ast.Inspect(fn, func(node ast.Node) bool {
			if call, ok := node.(*ast.CallExpr); ok {
				assert.NotEqual(t, "WithPartitionConcurrency", calledName(call), "an items queue with a partition limit needs a partition on every item rewind")
			}

			return true
		})
	}

	assert.True(t, found, "the function that registers the items queues moved: point this test at it")
}

// The scan flags a rewind that names a queue and no partition, and it passes a rewind that gives both.
func TestRewind_TheScanFlagsAQueueWithoutAPartition(t *testing.T) {
	t.Parallel()

	const source = `package flow

func added() { _ = []dbos.RewindWorkflowOption{dbos.WithRewindQueue(queue)} }

func viaAppend() { _ = append(opts, dbos.WithRewindQueue(queue)) }

func paired() { _ = []dbos.RewindWorkflowOption{dbos.WithRewindQueue(queue), dbos.WithRewindQueuePartitionKey(key)} }
`

	assert.ElementsMatch(t, []string{"added", "viaAppend"}, bareRewindQueues(t, "mutated.go", source))
}
