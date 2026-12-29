package flow

import (
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

const (
	// planMarker is a phrase of the prompt of the plan step of the example.
	planMarker = "This is a DESIGN lane"
	// admitStep is the record name of the admission check of the example. The read of the commit address is the first command.
	admitStep = "command:admit-implement#2"
	// ledgerFolder is the ledger_dir of the rigs below.
	ledgerFolder = "/var/ledger"
)

// admitTool is the fake of `remedy admit` for the rig. It answers the two rules that the tests cover as the tool does: a lane with no acceptance script is a refusal (exit 2),
// and a lane that adds new behavior while the ledger holds no design row is a hold-back (exit 1). Every other command gets the reply of the rig.
// The rules themselves are tested in the tool (tools/brief); the tests here read what the workflow does with each exit code.
type admitTool struct {
	rig      *agentRig
	designed bool
	// ledgerRC is the exit code of every `remedy ledger` command.
	ledgerRC int

	mu sync.Mutex
	// calls is the run list of each admit command, and implementsBefore is the count of implement agents that had started when it ran.
	calls            [][]string
	implementsBefore []int
	// ledgerCalls counts the `remedy ledger` commands the item ran.
	ledgerCalls int
}

// ledgerReply answers a `remedy ledger` command with the exit code the case sets.
func (a *admitTool) ledgerReply() CommandOutput {
	a.mu.Lock()
	a.ledgerCalls++
	a.mu.Unlock()

	if a.ledgerRC == 0 {
		return CommandOutput{}
	}

	return CommandOutput{RC: a.ledgerRC, Stdout: "remedy ledger add: the ledger refused the row\n"}
}

func (a *admitTool) reply(request CommandRequest) (CommandOutput, error) {
	if len(request.Run) >= 2 && request.Run[0] == "remedy" && request.Run[1] == "ledger" {
		return a.ledgerReply(), nil
	}

	if len(request.Run) < 2 || request.Run[0] != "remedy" || request.Run[1] != "admit" {
		return answerMutationClean(request)
	}

	a.mu.Lock()
	a.calls = append(a.calls, request.Run)
	a.implementsBefore = append(a.implementsBefore, len(implementRequests(a.rig)))
	a.mu.Unlock()

	switch {
	case flagValue(request.Run, "--acceptance") == "":
		return CommandOutput{RC: 2, Stdout: "the lane implement has no acceptance; give a path with the acceptance field\n"}, nil
	case slices.Contains(request.Run, "--new-behavior") && !a.designed:
		return CommandOutput{RC: 1, Stdout: "REFUSED: lane implement adds new behavior to " + testItem + ", and the ledger holds no design lane for it.\n"}, nil
	}

	return CommandOutput{Stdout: "ADMITTED kind=fix mechanism=implement\n"}, nil
}

// flagValue is the word after the flag in a run list, or the empty text when the flag is last or missing.
func flagValue(run []string, flag string) string {
	at := slices.Index(run, flag)
	if at < 0 || at+1 >= len(run) {
		return ""
	}

	return run[at+1]
}

// implementRequests are the requests of the implement agents that the rig has seen.
func implementRequests(rig *agentRig) []AgentRequest {
	rig.h.agents.mu.Lock()
	defer rig.h.agents.mu.Unlock()

	var found []AgentRequest

	for _, request := range rig.h.agents.requests {
		if strings.Contains(request.Prompt, implementMarker) && !strings.Contains(request.Prompt, fixMarker) {
			found = append(found, request)
		}
	}

	return found
}

// planWrites makes the plan agent of the rig write the output new_behavior with the value.
func planWrites(rig *agentRig, value string) {
	inner := rig.h.agents.result

	rig.h.agents.result = func(request AgentRequest) agent.Result {
		result := inner(request)

		if strings.Contains(request.Prompt, planMarker) {
			rig.putOutputs(request.OutputFile, map[string]string{"regressions": "0", "new_behavior": value, "hold": "", "acceptance_script": ""})
		}

		return result
	}
}

// admitRig is the example rig of a round that keeps a ledger folder, with the acceptance script and the base result as given, a plan that writes new_behavior, and the fake tool.
func admitRig(t *testing.T, acceptance, baseResult, newBehavior string, designed bool) (*agentRig, string, *admitTool) {
	t.Helper()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	rig.setRound("ledger_dir", ledgerFolder)
	rig.setRound("acceptance", acceptance)
	rig.setRound("base_result", baseResult)
	planWrites(rig, newBehavior)

	tool := &admitTool{rig: rig, designed: designed}
	rig.h.commands.reply = tool.reply

	return rig, file, tool
}

func TestExampleAdmit_AnItemThatAddsBehaviourStartsNoImplementAgentWhileTheLedgerHasNoDesignLane(t *testing.T) {
	t.Parallel()

	rig, file, tool := admitRig(t, "/work/accept.sh", "/work/base.out", "yes", false)

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err, "a stop is a result and not an error")
	require.NotNil(t, result.Stopped)
	assert.Equal(t, admitStep, result.Stopped.Step)
	assert.Equal(t, 1, result.Stopped.RC)
	assert.Contains(t, result.Stopped.Output, "no design lane")
	assert.Empty(t, implementRequests(rig), "the item stops before the implement agent")
	require.Len(t, tool.calls, 1)
	assert.Contains(t, tool.calls[0], "--new-behavior", "the plan said yes")
}

func TestExampleAdmit_AnImplementWithNoAcceptanceLinesStartsNoAgent(t *testing.T) {
	t.Parallel()

	rig, file, tool := admitRig(t, "", "", "no", true)

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err, "a stop is a result and not an error")
	require.NotNil(t, result.Stopped)
	assert.Equal(t, admitStep, result.Stopped.Step)
	assert.Equal(t, 2, result.Stopped.RC)
	assert.Contains(t, result.Stopped.Output, "no acceptance")
	assert.Empty(t, implementRequests(rig), "the item stops before the implement agent")
	require.Len(t, tool.calls, 1)
	assert.NotContains(t, tool.calls[0], "--new-behavior", "the plan said no")
	assert.Empty(t, flagValue(tool.calls[0], "--acceptance"), "the call carries the unset slot, and the tool refuses it")
}

func TestExampleAdmit_AnItemWithADesignLaneAndAcceptanceLinesStartsTheImplementAgent(t *testing.T) {
	t.Parallel()

	rig, file, tool := admitRig(t, "/work/accept.sh", "/work/base.out", "yes", true)

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.Nil(t, result.Stopped)
	assert.NotEmpty(t, implementRequests(rig), "the check admits the lane, so the implement agent starts")

	require.Len(t, tool.calls, 1)
	assert.Equal(t, []int{0}, tool.implementsBefore, "the check runs before the implement agent")
	assert.Equal(t, []string{
		"remedy", "admit", "impl", "--lane", "implement", "--key", testItem, "--state", ledgerFolder, "--mechanism", "implement",
		"--acceptance", "/work/accept.sh", "--base-result", "/work/base.out", "--new-behavior",
	}, tool.calls[0])
}

func TestExampleAdmit_AnUnknownNewBehaviorAnswerOfThePlanIsHeldLikeYes(t *testing.T) {
	t.Parallel()

	rig, file, tool := admitRig(t, "/work/accept.sh", "/work/base.out", "maybe", false)

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	require.NotNil(t, result.Stopped)
	assert.Equal(t, 1, result.Stopped.RC)
	assert.Contains(t, tool.calls[0], "--new-behavior", "any answer but no fails closed")
	assert.Empty(t, implementRequests(rig))
}

func TestExampleAdmit_ARoundWithNoLedgerFolderRunsNoAdmitCommand(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.NotEmpty(t, implementRequests(rig), "the implement agent starts")

	for _, line := range rig.h.commands.ran() {
		assert.False(t, strings.HasPrefix(line, "remedy admit"), "no admit command: %s", line)
	}

	for _, request := range rig.h.agents.requests {
		assert.NotContains(t, request.Prompt, "new_behavior", "the plan is not asked for an output that no step reads")
	}
}

func TestExampleAdmit_TheDesignDecisionOfTheLoopAddsADesignRowToTheLedger(t *testing.T) {
	t.Parallel()

	rig, file := exampleRigWithDesign(t, alwaysChanges, noFindings, sameMechanism, `{"decision":"replace","reason":"the framework already retries"}`)
	rig.setRound("ledger_dir", ledgerFolder)
	rig.setRound("acceptance", "/work/accept.sh")
	rig.setRound("base_result", "/work/base.out")
	rig.h.writer = newFakeWriter()

	tool := &admitTool{rig: rig, designed: true}
	rig.h.commands.reply = tool.reply

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)

	var rows []string

	for _, line := range rig.h.commands.ran() {
		if strings.HasPrefix(line, "remedy ledger") {
			rows = append(rows, line)
		}
	}

	assert.Equal(t, []string{"remedy ledger add " + testItem + " design design --state " + ledgerFolder}, rows)
}

func TestExampleAdmit_AKeepDecisionOfTheLoopWritesNoDesignRow(t *testing.T) {
	t.Parallel()

	rig, file := exampleRigWithDesign(t, func(review int) string {
		if review <= 5 {
			return "changes"
		}

		return "approve"
	}, noFindings, sameMechanism, `{"decision":"keep","reason":"the retry is the smallest part"}`)
	rig.setRound("ledger_dir", ledgerFolder)
	rig.setRound("acceptance", "/work/accept.sh")
	rig.setRound("base_result", "/work/base.out")

	tool := &admitTool{rig: rig, designed: true}
	rig.h.commands.reply = tool.reply

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)

	var designs int

	for _, request := range rig.h.agents.requests {
		if strings.Contains(request.Prompt, designMarker) {
			designs++
		}
	}

	assert.Equal(t, 1, designs, "the loop ran the design step, and it decided keep")
	assert.Equal(t, 0, tool.ledgerCalls, "a keep decision writes no design row")
	assert.Len(t, tool.calls, 1, "the admission check ran once, before the implement agent")
}

func TestExampleAdmit_ARoundWithNoLedgerFolderWritesNoDesignRow(t *testing.T) {
	t.Parallel()

	rig, file := exampleRigWithDesign(t, alwaysChanges, noFindings, sameMechanism, `{"decision":"replace","reason":"the framework already retries"}`)
	rig.h.writer = newFakeWriter()

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)

	for _, line := range rig.h.commands.ran() {
		assert.False(t, strings.HasPrefix(line, "remedy ledger"), "no ledger command: %s", line)
	}
}

func TestExampleAdmit_AnItemThatAddsNoBehaviorWithBothLinesSetStartsTheImplementAgent(t *testing.T) {
	t.Parallel()

	rig, file, tool := admitRig(t, "/work/accept.sh", "/work/base.out", "no", false)

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.Nil(t, result.Stopped)
	assert.NotEmpty(t, implementRequests(rig), "no new behavior needs no design row")
	require.Len(t, tool.calls, 1)
	assert.NotContains(t, tool.calls[0], "--new-behavior")
}

func TestExampleAdmit_ALedgerThatRefusesTheDesignRowStopsTheItemAtTheLedgerDesignStep(t *testing.T) {
	t.Parallel()

	rig, file := exampleRigWithDesign(t, alwaysChanges, noFindings, sameMechanism, `{"decision":"replace","reason":"the framework already retries"}`)
	rig.setRound("ledger_dir", ledgerFolder)
	rig.setRound("acceptance", "/work/accept.sh")
	rig.setRound("base_result", "/work/base.out")
	rig.h.writer = newFakeWriter()

	tool := &admitTool{rig: rig, designed: true, ledgerRC: 2}
	rig.h.commands.reply = tool.reply

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err, "a stop is a result and not an error")
	require.NotNil(t, result.Stopped)
	assert.Contains(t, result.Stopped.Step, "command:ledger-design#", "the number after the hash is the place of the step in the item, not a count of runs")
	assert.Equal(t, 1, tool.ledgerCalls, "the stop on rc 2 ends the item at the first run of the step")
	assert.Equal(t, 2, result.Stopped.RC)
	assert.Contains(t, result.Stopped.Output, "refused the row")
}
