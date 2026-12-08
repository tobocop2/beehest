package workflowtest_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/workflow/workflowtest"
)

func TestConstant_ReadsTheLiteralsOfATopLevelAssignment(t *testing.T) {
	t.Parallel()

	text := []byte("A = [\"x\", \"y\"]\nB = [\"z\"]\nA += [\"w\"]\ndef main(item):\n    A = [\"inner\"]\n")

	found, err := workflowtest.Constant("workflow.star", text, "A")
	require.NoError(t, err)
	assert.Equal(t, []string{"x", "y"}, found, "a plain assignment at the top level, not an augmented one or one in a function")

	none, err := workflowtest.Constant("workflow.star", text, "C")
	require.NoError(t, err)
	assert.Empty(t, none)

	_, err = workflowtest.Constant("workflow.star", []byte("A = ("), "A")
	require.Error(t, err)
}

func TestCallsTo_ListsTheCallsOfTheBuiltinsWithTheirKeywordArguments(t *testing.T) {
	t.Parallel()

	calls, err := workflowtest.CallsTo("workflow.star", []byte(`def main(item):
    helper(name = "not a builtin")
    if item:
        command(run = ["remedy", "cut"], name = "cut")
    other.command(name = "a method")
    gate("positional", name = "check")
`), "command", "gate")

	require.NoError(t, err)
	require.Len(t, calls, 2)

	assert.Equal(t, "command", calls[0].Builtin)
	assert.Equal(t, []string{"remedy", "cut"}, workflowtest.Literals(calls[0].Args["run"]))
	assert.Equal(t, []string{"cut"}, workflowtest.Literals(calls[0].Args["name"]))
	assert.Equal(t, "gate", calls[1].Builtin)
	assert.Empty(t, workflowtest.Literals(calls[1].Args["run"]), "an argument the call leaves out has no text")
	assert.Equal(t, []string{"check"}, workflowtest.Literals(calls[1].Args["name"]))
}

func TestCallsTo_ListsTheCallsOfTheNamedFunctionsOnly(t *testing.T) {
	t.Parallel()

	calls, err := workflowtest.CallsTo("workflow.star", []byte(`def main(item):
    batch_merge(name = "land", prs = [])
    merge(name = "one")
    other.batch_merge(name = "a method")
`), "batch_merge")

	require.NoError(t, err)
	require.Len(t, calls, 1)
	assert.Equal(t, "batch_merge", calls[0].Builtin)
	assert.Equal(t, []string{"land"}, workflowtest.Literals(calls[0].Args["name"]))
}

func TestCallsTo_ReadsACallThroughAHookWithADefaultAsACallOfTheDefault(t *testing.T) {
	t.Parallel()

	calls, err := workflowtest.CallsTo("workflow.star", []byte(`def main(item, hook):
    (hook or agent)(name = "by hook")
    (hook or other)(name = "another default")
    (hook or other())(name = "default is a call")
    (hook and agent)(name = "and is no default")
    (agent)(name = "a plain parenthesis")
`), "agent")

	require.NoError(t, err)
	require.Len(t, calls, 1)
	assert.Equal(t, "agent", calls[0].Builtin)
	assert.Equal(t, []string{"by hook"}, workflowtest.Literals(calls[0].Args["name"]))
}

func TestCallsTo_RefusesTextThatDoesNotParse(t *testing.T) {
	t.Parallel()

	_, err := workflowtest.CallsTo("workflow.star", []byte("def main(item:\n"), "command")

	require.Error(t, err)
}

func TestLiterals_SkipsNumbersAndNames(t *testing.T) {
	t.Parallel()

	calls, err := workflowtest.CallsTo("workflow.star", []byte(`command(run = [1, "a", x, "b"], stop_on_rc = [2])`), "command")

	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b"}, workflowtest.Literals(calls[0].Args["run"]))
	assert.Empty(t, workflowtest.Literals(calls[0].Args["stop_on_rc"]))
}
