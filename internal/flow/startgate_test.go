package flow

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

// gitCounts are the answers of the fake git command: the commits that the item has and the base lacks, the commits that the base has and the item lacks, the commit where
// the item left the base, which is empty when git finds none, and the commits that the log of the item branch shows.
type gitCounts struct{ own, behind, fork, made string }

// noOwnCommit is an item with no commit of its own, on the present base.
var noOwnCommit = gitCounts{own: "0", behind: "0"}

// startGateRig runs examples/local with a fake agent that gives the verdict, and a fake git command that gives the counts.
func startGateRig(t *testing.T, verdict string, counts gitCounts, gates ...GateResult) *agentRig {
	t.Helper()

	rig := newAgentRig(t)
	h := rig.h
	h.agents.result = func(request AgentRequest) agent.Result {
		if path := verdictPath(request.Prompt); path != "" {
			rig.put(path, `{"verdict":"`+verdict+`"}`)
		}

		done := costing(1)
		done.Text = "greeting.txt:1 says nothing"

		return done
	}
	h.gate.results = gates
	h.facts = func(string) model.Project { return model.Project{Name: testProject, BaseBranch: "main"} }
	h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		switch request.Run[len(request.Run)-1] {
		case "origin/main..HEAD":
			// The start gate reads the range before any agent. The same range after an agent holds the commit of that agent.
			if len(h.agents.seen()) > 0 {
				return CommandOutput{Stdout: "1\n"}, nil
			}

			return CommandOutput{Stdout: counts.own + "\n"}, nil
		case "HEAD..origin/main":
			return CommandOutput{Stdout: counts.behind + "\n"}, nil
		case "HEAD":
			if counts.fork == "" {
				return CommandOutput{RC: 1}, nil
			}

			return CommandOutput{Stdout: counts.fork + "\n"}, nil
		case "@{0}":
			return CommandOutput{Stdout: counts.made + "\n"}, nil
		case "--show-toplevel":
			return CommandOutput{Stdout: "/trees/item\n"}, nil
		default:
			return CommandOutput{Stdout: "1\n"}, nil
		}
	}

	return rig
}

func runLocalExample(t *testing.T, rig *agentRig) error {
	t.Helper()

	_, err := rig.h.engine(t).RunFile(testItem, testProject, localExampleFile(t, false), modeOff())

	return err
}

// commandsRun returns the last argument of each command of the run, in order.
func commandsRun(rig *agentRig) []string {
	rig.h.commands.mu.Lock()
	defer rig.h.commands.mu.Unlock()

	run := make([]string, len(rig.h.commands.requests))
	for i, request := range rig.h.commands.requests {
		run[i] = request.Run[len(request.Run)-1]
	}

	return run
}

func redGate(head, report string) GateResult {
	return GateResult{Head: head, Report: report, Steps: []GateStep{{Name: "command", Status: "fail"}}}
}

func voidGate(report string) GateResult {
	return GateResult{Head: "aaa", Report: report, Steps: []GateStep{{Name: "command", Status: "unknown"}}}
}

func TestStartGate_ARedGateOnAnItemWithNoCommitOfItsOwnStopsBeforeAnyAgent(t *testing.T) {
	t.Parallel()

	rig := startGateRig(t, "approve", noOwnCommit, redGate("aaa", "make: no rule to make target check"))

	err := runLocalExample(t, rig)

	require.ErrorContains(t, err, "REFUSE: the gate does not pass on main, before any change. No agent started. make: no rule to make target check\n"+
		"Correct `gate` and `test_report` in the project file, or commit the files that the gate needs. A plain beehest resume replays this stop. "+
		"To start the item again, run beehest resume "+testItem+", then beehest cancel "+testItem+", then beehest run "+testItem+".\n"+
		"If this item must repair the gate itself, remove the start gate from workflow.star.")
	assert.Empty(t, rig.h.agents.seen())
	assert.NotContains(t, commandsRun(rig), "origin/main", "an item on the present base is not moved")
}

func TestStartGate_AGateWithNoVerdictStopsTheItemBeforeAnyAgent(t *testing.T) {
	t.Parallel()

	rig := startGateRig(t, "approve", noOwnCommit, voidGate("killed"))

	err := runLocalExample(t, rig)

	require.ErrorContains(t, err, "the gate does not pass on main, before any change. No agent started. killed")
	assert.Empty(t, rig.h.agents.seen())
}

func TestStartGate_AGateWithNoVerdictOnAnItemWithACommitOfItsOwnStops(t *testing.T) {
	t.Parallel()

	rig := startGateRig(t, "approve", gitCounts{own: "1", behind: "1"}, voidGate("killed"))

	err := runLocalExample(t, rig)

	require.ErrorContains(t, err, "No agent started. killed")
	assert.Empty(t, rig.h.agents.seen())
	assert.NotContains(t, commandsRun(rig), "origin/main", "an item with a commit of its own is never moved")
}

func TestStartGate_AnItemBehindTheBaseMovesForwardAndTheGateRunsOnceMore(t *testing.T) {
	t.Parallel()

	for name, first := range map[string]GateResult{"red": redGate("old", "red"), "no verdict": voidGate("killed")} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := startGateRig(t, "approve", gitCounts{own: "0", behind: "1"})
			rig.h.gate.results = []GateResult{first, {Passed: true, Head: rig.head}}

			require.NoError(t, runLocalExample(t, rig))

			assert.Contains(t, commandsRun(rig), "origin/main", "git merge --ff-only origin/main")
			assert.NotEmpty(t, rig.h.agents.seen())
		})
	}
}

func TestStartGate_AFetchThatFailsOnceRunsAgainAndTheItemMovesForward(t *testing.T) {
	t.Parallel()

	rig := startGateRig(t, "approve", gitCounts{own: "0", behind: "1"})
	rig.h.gate.results = []GateResult{redGate("old", "red"), {Passed: true, Head: rig.head}}
	answers := rig.h.commands.reply
	fetches := 0
	rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if len(request.Run) > 1 && request.Run[1] == "fetch" {
			fetches++
			if fetches == 1 {
				return CommandOutput{RC: 128}, nil
			}
		}

		return answers(request)
	}

	require.NoError(t, runLocalExample(t, rig))
	assert.Equal(t, 2, fetches, "the failed fetch runs again")
	assert.Contains(t, commandsRun(rig), "origin/main", "git merge --ff-only origin/main")
}

func TestStartGate_AnItemOnAnOldTipOfAChangedBaseStopsBeforeAnyAgentAndNamesANewItem(t *testing.T) {
	t.Parallel()

	for name, first := range map[string]GateResult{"red": redGate("aaa", "still broken"), "no verdict": voidGate("still broken")} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := startGateRig(t, "approve", gitCounts{own: "1", behind: "1", fork: "aaa"}, first)

			err := runLocalExample(t, rig)

			require.ErrorContains(t, err, "REFUSE: the gate does not pass, and the history of main changed after item "+testItem+" started. "+
				"Git shows no commit that the item made, and the item cannot move to the new history. No agent started. still broken\n"+
				"Correct the gate on main if it still fails there. Then add a new item with beehest item add, and run that item. "+
				"If this item had work of its own, that work is at commit aaa in /trees/item.")
			assert.Empty(t, rig.h.agents.seen())
			assert.NotContains(t, commandsRun(rig), "origin/main", "the item is not moved")
		})
	}
}

func TestStartGate_AGreenGateOnAnOldTipOfAChangedBaseAsksGitNothing(t *testing.T) {
	t.Parallel()

	rig := startGateRig(t, "approve", gitCounts{own: "1", behind: "1", fork: "aaa"})
	rig.h.gate.results = []GateResult{{Passed: true, Head: rig.head}}

	require.NoError(t, runLocalExample(t, rig))

	assert.NotContains(t, commandsRun(rig), "HEAD")
}

func TestStartGate_AGateStillRedOnThePresentBaseStopsBeforeAnyAgent(t *testing.T) {
	t.Parallel()

	rig := startGateRig(t, "approve", gitCounts{own: "0", behind: "1"}, redGate("old", "first"), redGate("new", "still red"))

	err := runLocalExample(t, rig)

	require.ErrorContains(t, err, "No agent started. still red")
	assert.Empty(t, rig.h.agents.seen())
}

func TestStartGate_ARedGateOnAnItemWithACommitOfItsOwnGoesOn(t *testing.T) {
	t.Parallel()

	for name, counts := range map[string]gitCounts{
		"on the present history":   {own: "1", behind: "1", fork: "start"},
		"with no fork point":       {own: "1", behind: "1"},
		"once the tip of the base": {own: "1", behind: "1", fork: "tip", made: "tip"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := startGateRig(t, "approve", counts)
			rig.h.gate.results = []GateResult{redGate("tip", "red"), {Passed: true, Head: rig.head}}

			require.NoError(t, runLocalExample(t, rig))

			assert.NotEmpty(t, rig.h.agents.seen())
			assert.NotContains(t, commandsRun(rig), "origin/main", "an item with a commit of its own is never moved")
		})
	}
}

// changedBaseCheck is the part of the local workflow that a run of the start gate with no check of a changed base does not have.
const changedBaseCheck = "    if own != \"0\" and patched(\"changed-base\") and on_old_base(base, check) and not made_commits():\n"

func TestPatched_AnOpenRunThatWentPastItsStartGateReplaysWithNoCheckOfAChangedBase(t *testing.T) {
	t.Parallel()

	rig := startGateRig(t, "approve", gitCounts{own: "1", behind: "1", fork: "aaa"})
	h := rig.h
	h.gate.results = []GateResult{redGate(rig.head, "red"), {Passed: true, Head: rig.head}}
	h.agents.hangAt = 1
	file := localExampleFile(t, false)
	raw, err := os.ReadFile(file) //nolint:gosec // the file lies in the temp folder of the test
	require.NoError(t, err)

	now := string(raw)
	require.Contains(t, now, changedBaseCheck)
	require.NoError(t, os.WriteFile(file, []byte(strings.Replace(now, changedBaseCheck, "    if False:\n", 1)), 0o600)) //nolint:gosec // the file lies in the temp folder of this test

	stopCtx, stop := context.WithCancel(t.Context())
	first, err := NewEngine(stopCtx, h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	go func() { _, _ = first.RunFile(testItem, testProject, file, modeOff()) }() //nolint:errcheck // the stop of the engine ends the run, and the test reads the store

	waitOn(t, conditionOf(runOfEngine(t, first), func() bool { return len(h.agents.seen()) >= 1 }))
	stop()
	require.NoError(t, first.Shutdown(t.Context()))
	expireLease(h)
	adoptLocalExample(t, file)

	h.agents.hangAt = 0
	client := h.client(t, testVersion)
	require.NoError(t, client.ResumeOnThisFile(testItem))

	last := acc933Last(t, h.engine(t), func(r run) bool { return r.terminal() })
	require.Equal(t, runDone, stateOf(last.Status.Status), acc933Err(last))

	names, err := client.stepNames(testRun)
	require.NoError(t, err)
	assert.NotContains(t, names, "DBOS.patch-changed-base")
	assert.NotContains(t, strings.Join(names, " "), "command:fork")
}

func TestStartGate_AStepThatLeavesChangesAndWritesNoCommitMessageStopsTheItem(t *testing.T) {
	t.Parallel()

	for step, calls := range map[string]int{"implement": 2, "fix": 4} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()

			rig := startGateRig(t, "changes", noOwnCommit)
			rig.h.gate.results = []GateResult{{Passed: true, Head: rig.head}}
			reply := rig.h.agents.result
			seen := 0
			rig.h.agents.result = func(request AgentRequest) agent.Result {
				seen++
				if seen == calls {
					rig.put(filepath.Join(rig.dir, "left.txt"), "left")
				}

				return reply(request)
			}

			err := runLocalExample(t, rig)

			require.ErrorContains(t, err, "REFUSE: the "+step+" step left changes in ")
			require.ErrorContains(t, err, "and wrote no commit message. Commit them or discard them there. A plain beehest resume replays this stop.")
			assert.Len(t, rig.h.agents.seen(), calls)
		})
	}
}

func TestStartGate_AnImplementStepThatChangesNothingStopsBeforeTheReview(t *testing.T) {
	t.Parallel()

	rig := startGateRig(t, "approve", noOwnCommit)
	rig.h.gate.results = []GateResult{{Passed: true, Head: rig.head}}
	reply := rig.h.commands.reply
	rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if request.Run[len(request.Run)-1] == "origin/main..HEAD" {
			return CommandOutput{Stdout: "0\n"}, nil
		}

		return reply(request)
	}

	err := runLocalExample(t, rig)

	require.ErrorContains(t, err, "REFUSE: the implement step changed nothing, so item "+testItem+" has no commit to review or push.")
	assert.Len(t, rig.h.agents.seen(), 2, "plan and implement, no review")
}

func TestStartGate_ThreePassesWithNoApprovalFailTheRunAndNameTheFindings(t *testing.T) {
	t.Parallel()

	rig := startGateRig(t, "changes", noOwnCommit)
	rig.h.gate.results = []GateResult{{Passed: true, Head: rig.head}}

	newCommittingRig(t, rig, "Fix each problem")

	err := runLocalExample(t, rig)

	require.ErrorContains(t, err, "REFUSE: the gate or the review did not accept item "+testItem+" after 3 passes, so no branch was pushed. The findings of the last pass:\ngreeting.txt:1 says nothing\n"+
		"A plain beehest resume replays this stop. To start the item again, run beehest resume "+testItem+", then beehest cancel "+testItem+", then beehest run "+testItem+".")
}

func TestPatched_AnOpenRunAtItsFirstAgentStepReplaysWithNoStartGate(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.reply("", costing(1))
	h := rig.h
	h.gate.results = []GateResult{{Passed: true, Head: rig.head}}
	h.agents.hangAt = 1
	file := localExampleFile(t, false)
	// The workflow of alpha.9, which has no start gate.
	installLocalExample(t, file, "testdata/local_before_review_range.star", "testdata/local_before_review_range.md")

	stopCtx, stop := context.WithCancel(t.Context())
	first, err := NewEngine(stopCtx, h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	go func() { _, _ = first.RunFile(testItem, testProject, file, modeOff()) }() //nolint:errcheck // the stop of the engine ends the run, and the test reads the store

	waitOn(t, conditionOf(runOfEngine(t, first), func() bool { return len(h.agents.seen()) >= 1 }))
	stop()
	require.NoError(t, first.Shutdown(t.Context()))
	expireLease(h)

	adoptLocalExample(t, file)

	h.agents.hangAt = 0
	client := h.client(t, testVersion)
	require.NoError(t, client.ResumeOnThisFile(testItem))

	engine := h.engine(t)

	waitOn(t, conditionOf(runOfEngine(t, engine), func() bool {
		last, found, readErr := latestRun(engine.store(), testItem)

		return readErr == nil && found && last.terminal()
	}))

	names, err := client.stepNames(testRun)
	require.NoError(t, err)
	last, _, err := latestRun(engine.store(), testItem)
	require.NoError(t, err)

	if last.Status.Error != nil {
		assert.NotContains(t, last.Status.Error.Error(), "UnexpectedStep")
	}

	assert.NotContains(t, names, "DBOS.patch-start-gate", "a run that passed the call recorded no marker")
	assert.NotContains(t, strings.Join(names, " "), "gate:start", "no start gate ran: %v", names)
	assert.Contains(t, names, "gate:check#1", "the run went on past the plan step")
}
