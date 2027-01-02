package flow

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/workflow"
)

// listsRun runs one agent call with the violations and then the body, which reads its result as a.
func listsRun(t *testing.T, violations []string, body string) *agentRig {
	t.Helper()

	rig := newAgentRig(t)
	result := exited
	result.Violations = violations
	rig.reply("", result)

	_, err := rig.run(t, bodyFlow(`a = agent(model = "m", prompt = "prompts/a.md", name = "a")`+"\n"+body), "x")
	require.NoError(t, err)

	return rig
}

func TestAgentLists_TheViolationsAreOneEntryForEachLineAndTheRecordStaysOneText(t *testing.T) {
	t.Parallel()

	rig := listsRun(t, []string{"git push --force", "rm -rf x"}, `command(run = ["show", str(len(a.violations))] + a.violations)`)

	assert.Equal(t, []string{"show 2 git push --force rm -rf x"}, rig.h.commands.ran())

	assert.Positive(t, stripRecords(t, rig.h, `"violations":"git push --force\nrm -rf x"`), "the record holds the one text that an older build wrote")
}

func TestAgentLists_AStepWithNoViolationAndNoLeftFileGivesEmptyLists(t *testing.T) {
	t.Parallel()

	rig := listsRun(t, nil, `command(run = ["show", repr(a.violations), repr(a.uncommitted)])`)

	assert.Equal(t, []string{"show [] []"}, rig.h.commands.ran())
}

func TestAgentLists_EachListFieldOfTheStubsIsAList(t *testing.T) {
	t.Parallel()

	fields := workflow.ListFields("agent")
	shown := "type(a." + strings.Join(fields, "), type(a.") + ")"

	rig := listsRun(t, nil, `command(run = ["show", `+shown+`])`)

	assert.Equal(t, []string{"show list list list"}, rig.h.commands.ran())
}

func TestAgentLists_TheOutputCheckReadsListsToo(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	result := exited
	result.Violations = []string{"git push --force"}
	rig.reply(`{"verdict": "v"}`, result)

	_, err := rig.run(t, bodyFlow(`def check(r):
    return "" if r.violations == ["git push --force"] and r.uncommitted == [] else "got %r %r" % (r.violations, r.uncommitted)

a = agent(model = "m", prompt = "prompts/a.md", name = "a", outputs = ["verdict"], output_check = check)
`), "Write to {{ .output_file }}\n")

	require.NoError(t, err)
	assert.Len(t, rig.h.agents.seen(), 1, "the check accepted the first try")
}
