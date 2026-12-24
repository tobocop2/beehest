package flow

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

// The flows of the patched() tests. A change to the step after the question sits behind patched("greeting"): the new code reads the facts, the old code reads the clock.
const (
	patchedAskFirst = "def main(item):\n    wait(name = \"ask\", question = \"What now?\")\n    now()\n"
	patchedAskAfter = "def main(item):\n    wait(name = \"ask\", question = \"What now?\")\n    if patched(\"greeting\"):\n        facts()\n    else:\n        now()\n"
	patchedNowFirst = "def main(item):\n    now()\n    wait(name = \"ask\", question = \"What now?\")\n"
	patchedNowAfter = "def main(item):\n    if patched(\"greeting\"):\n        facts()\n    else:\n        now()\n    wait(name = \"ask\", question = \"What now?\")\n"
	patchedMarker   = "DBOS.patch-greeting"
)

// patchedAdopted moves the open run onto the file as it is now, lets the engine replay it, answers its question, and returns the names of the steps it recorded.
func patchedAdopted(t *testing.T, h *harness, client *Client) []string {
	t.Helper()

	require.NoError(t, client.ResumeOnThisFile(testItem))

	engine := h.engine(t)

	waitOn(t, waiting[struct{}]{what: "the replayed run to take the answer", run: runOfClient(t, client), read: func() (struct{}, bool, error) {
		return struct{}{}, client.Reply(testItem, Reply{Text: "yes"}) == nil, nil
	}})

	waitOn(t, conditionOf(runOfEngine(t, engine), func() bool {
		last, found, err := latestRun(engine.store(), testItem)

		return err == nil && found && last.terminal()
	}))

	last, found, err := latestRun(engine.store(), testItem)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, runDone, stateOf(last.Status.Status), "the run ends done: %v", last.Status.Error)

	names, err := client.stepNames(testRun)
	require.NoError(t, err)

	return names
}

func TestPatched_AnOpenRunThatHasNotReachedTheCallTakesTheNewBranchAfterAdoption(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	file := onThisFileRun(t, h, patchedAskFirst)
	acc933Write(t, file, patchedAskAfter)

	names := patchedAdopted(t, h, h.client(t, testVersion))

	assert.Contains(t, names, patchedMarker, "the call recorded its marker")
	assert.Contains(t, names, "facts#1", "the run took the new branch")
	assert.NotContains(t, names, "now#1", "the old branch did not run")
}

func TestPatched_ARunThatPassedTheCallKeepsTheOldBranchAndReplaysWithNoUnexpectedStep(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	file := onThisFileRun(t, h, patchedNowFirst)
	acc933Write(t, file, patchedNowAfter)

	names := patchedAdopted(t, h, h.client(t, testVersion))

	assert.Contains(t, names, "now#1", "the recorded step of the old branch replays")
	assert.NotContains(t, names, "facts#1", "the new branch did not run")
	assert.NotContains(t, names, patchedMarker, "a run that passed the call records no marker")
}

func TestPatched_ARunThatStartsOnTheFileTakesTheNewBranch(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := h.engine(t)
	client := h.client(t, testVersion)
	done := make(chan runOutcome, 1)
	file := writeFlow(t, patchedNowAfter)

	go func() {
		result, err := engine.RunFile(testItem, testProject, file, modeOff())
		done <- runOutcome{result: result, err: err}
	}()

	waitOn(t, waiting[struct{}]{what: "the new run to take the answer", run: runOfClient(t, client), read: func() (struct{}, bool, error) {
		return struct{}{}, client.Reply(testItem, Reply{Text: "yes"}) == nil, nil
	}})

	require.NoError(t, receive(t, done).err)

	names, err := client.stepNames(testRun)
	require.NoError(t, err)
	assert.Equal(t, 1, slices.Index(names, "facts#1")-slices.Index(names, patchedMarker), "the marker comes right before the step of the new branch")
	assert.NotContains(t, names, "now#1")
}

// localExampleFile copies examples/local beside a fresh folder and returns the path of its workflow file. The folder holds the texts of before when before is set:
// the workflow of the example before it used patched and the review prompt of that time, as the committed fixtures keep them.
func localExampleFile(t *testing.T, before bool) string {
	t.Helper()

	folder := filepath.Join(t.TempDir(), "local")
	require.NoError(t, os.CopyFS(folder, os.DirFS(filepath.Join("..", "..", "examples", "local"))))

	file := filepath.Join(folder, "workflow.star")

	if before {
		installLocalExample(t, file, filepath.Join("testdata", "local_before_patched.star"), filepath.Join("testdata", "local_before_review_range.md"))
	}

	return file
}

// installLocalExample writes the workflow and the review prompt over the copy of the example whose workflow file is file.
func installLocalExample(t *testing.T, file, workflow, review string) {
	t.Helper()

	for target, source := range map[string]string{file: workflow, filepath.Join(filepath.Dir(file), "prompts", "review.md"): review} {
		text, err := os.ReadFile(source) //nolint:gosec // a test reads files of the repository
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(target, text, 0o600)) //nolint:gosec // the file lies in the temp folder of this test
	}
}

// adoptLocalExample installs the example as it is now over an open run.
func adoptLocalExample(t *testing.T, file string) {
	t.Helper()

	example := filepath.Join("..", "..", "examples", "local")
	installLocalExample(t, file, filepath.Join(example, "workflow.star"), filepath.Join(example, "prompts", "review.md"))
}

// reviewPrompts are the prompts of the review calls that the fake agent got, in order.
func reviewPrompts(agents *fakeAgents) []string {
	prompts := []string{}

	for _, request := range agents.seen() {
		if strings.HasPrefix(request.Prompt, "Review the ") {
			prompts = append(prompts, request.Prompt)
		}
	}

	return prompts
}

func TestPatched_AnOpenRunOfTheOldLocalExampleReplaysAfterAdoptionWithNoUnexpectedStep(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.reply("", costing(1))
	h := rig.h
	h.gate.results = []GateResult{{Passed: true, Head: rig.head}}
	h.agents.hangAt = 3 // the review agent holds, so the run is open after it recorded the plan and implement steps
	file := localExampleFile(t, true)

	stopCtx, stop := context.WithCancel(t.Context())
	first, err := NewEngine(stopCtx, h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	go func() { _, _ = first.RunFile(testItem, testProject, file, modeOff()) }() //nolint:errcheck // the stop of the engine ends the run, and the test reads the store

	waitOn(t, conditionOf(runOfEngine(t, first), func() bool { return len(h.agents.seen()) >= 3 }))
	stop()
	require.NoError(t, first.Shutdown(t.Context()))
	expireLease(h)

	// The author installs the example as it is now over the open run.
	adoptLocalExample(t, file)

	h.agents.hangAt = 0
	client := h.client(t, testVersion)
	require.NoError(t, client.ResumeOnThisFile(testItem))

	engine := h.engine(t)

	waitOn(t, conditionOf(runOfEngine(t, engine), func() bool {
		last, found, readErr := latestRun(engine.store(), testItem)

		return readErr == nil && found && last.terminal()
	}))

	last, found, err := latestRun(engine.store(), testItem)
	require.NoError(t, err)
	require.True(t, found)
	require.Error(t, last.Status.Error, "the fake review agent writes no verdict, so the run ends after the replay")
	assert.NotContains(t, last.Status.Error.Error(), "UnexpectedStep", "the replay of the recorded steps meets no other step")

	names, err := client.stepNames(testRun)
	require.NoError(t, err)
	assert.Equal(t, 1, stepCount(names, "agent:implement#2/start"), "the recorded implement step replays and does not run again: %v", names)
	assert.NotContains(t, names, "DBOS.patch-implement-base", "a run that passed the call recorded no marker")
	assert.NotContains(t, names, "facts#1", "the old branch does not read the facts")
	assert.Contains(t, names, "gate:check#1", "the run went on past the implement step")
}

func TestPatched_AnOpenRunOfTheOldLocalExampleThatRecordedAVoidGateReplaysAfterAdoptionWithNoUnexpectedStep(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.reply("", costing(1))
	h := rig.h
	h.gate.results = []GateResult{{Passed: false, Steps: []GateStep{{Name: "command", Status: "unknown"}}}, {Passed: true, Head: rig.head}}
	h.agents.hangAt = 3 // the old example sends the void gate to the fix agent, which holds, so the run is open after it recorded the gate
	file := localExampleFile(t, true)

	stopCtx, stop := context.WithCancel(t.Context())
	first, err := NewEngine(stopCtx, h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	go func() { _, _ = first.RunFile(testItem, testProject, file, modeOff()) }() //nolint:errcheck // the stop of the engine ends the run, and the test reads the store

	waitOn(t, conditionOf(runOfEngine(t, first), func() bool { return len(h.agents.seen()) >= 3 }))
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

	last, found, err := latestRun(engine.store(), testItem)
	require.NoError(t, err)
	require.True(t, found)
	require.Error(t, last.Status.Error, "the fake review agent writes no verdict, so the run ends after the replay")
	assert.NotContains(t, last.Status.Error.Error(), "UnexpectedStep", "the replay of the recorded void gate and fix step meets no other step")

	names, err := client.stepNames(testRun)
	require.NoError(t, err)
	assert.Equal(t, 1, stepCount(names, "gate:check#1"), "the recorded void gate replays and does not run again: %v", names)
	assert.NotContains(t, names, "DBOS.patch-void-gate", "a run that passed the call recorded no marker")

	prompts := reviewPrompts(h.agents)
	require.NotEmpty(t, prompts)
	assert.Contains(t, prompts[0], "`git diff "+rig.head+"..."+rig.head+"`", "a run that recorded no facts reads from the head of its plan step")
}

func TestPatched_AnOpenRunThatReviewedTheLastCommitReplaysAndItsNextReviewReadsTheWholeRange(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	h := rig.h
	h.agents.result = func(request AgentRequest) agent.Result {
		if path := verdictPath(request.Prompt); path != "" {
			verdict := `{"verdict":"approve"}`
			if strings.HasPrefix(request.Prompt, "Review the last commit ") {
				verdict = `{"verdict":"changes"}`
			}

			rig.put(path, verdict)
		}

		return costing(1)
	}
	h.gate.results = []GateResult{{Passed: true, Head: rig.head}}
	h.facts = func(string) model.Project { return model.Project{Name: testProject, BaseBranch: "main"} }
	committing := newCommittingRig(t, rig, "Fix each problem")
	h.agents.hangAt = 4 // the fix agent holds, so the run is open after it recorded the refused review
	file := localExampleFile(t, false)
	installLocalExample(t, file, filepath.Join("testdata", "local_before_review_range.star"), filepath.Join("testdata", "local_before_review_range.md"))

	stopCtx, stop := context.WithCancel(t.Context())
	first, err := NewEngine(stopCtx, h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	go func() { _, _ = first.RunFile(testItem, testProject, file, modeOff()) }() //nolint:errcheck // the stop of the engine ends the run, and the test reads the store

	waitOn(t, conditionOf(runOfEngine(t, first), func() bool { return len(h.agents.seen()) >= 4 }))
	stop()
	require.NoError(t, first.Shutdown(t.Context()))
	expireLease(h)

	before := h.client(t, testVersion)
	recorded, err := before.stepNames(testRun)
	require.NoError(t, err)

	adoptLocalExample(t, file)

	h.agents.hangAt = 0
	client := h.client(t, testVersion)
	require.NoError(t, client.ResumeOnThisFile(testItem))

	engine := h.engine(t)

	waitOn(t, conditionOf(runOfEngine(t, engine), func() bool {
		last, found, readErr := latestRun(engine.store(), testItem)

		return readErr == nil && found && last.terminal()
	}))

	last, found, err := latestRun(engine.store(), testItem)
	require.NoError(t, err)
	require.True(t, found)
	require.NoError(t, last.Status.Error, "the replay meets no unexpected step")

	names, err := client.stepNames(testRun)
	require.NoError(t, err)
	assert.Subset(t, names, recorded)
	assert.Equal(t, 1, stepCount(names, "facts#1"), "the review reads the base branch that the run already read: %v", names)
	assert.NotContains(t, names, "facts#2")

	prompts := reviewPrompts(h.agents)
	require.GreaterOrEqual(t, len(prompts), 2)
	assert.True(t, strings.HasPrefix(prompts[0], "Review the last commit "), "the recorded review ran with the old prompt: %s", prompts[0])
	assert.Contains(t, prompts[1], "`git diff origin/main..."+committing.heads[len(committing.heads)-1]+"`", "the next review reads the whole range")
}

// verdictPath is the file that a review prompt of the local example names for the verdict.
func verdictPath(prompt string) string {
	_, rest, found := strings.Cut(prompt, "Write the verdict to ")
	if !found {
		return ""
	}

	path, _, _ := strings.Cut(rest, " as JSON")

	return path
}

func TestPatched_AReviewWithNoHeadIsRefusedBeforeTheReviewAgentStarts(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.reply("", costing(1))
	h := rig.h // the gate of the harness gives no head

	_, err := h.engine(t).RunFile(testItem, testProject, localExampleFile(t, false), modeOff())

	require.ErrorContains(t, err, "REFUSE: the review has no range to read")
	assert.Empty(t, reviewPrompts(h.agents))
}

// stepCount counts the entries of names that equal want.
func stepCount(names []string, want string) int {
	return len(names) - len(slices.DeleteFunc(slices.Clone(names), func(name string) bool { return name == want }))
}

func TestPatched_ANameThatTheSignatureCannotSeeIsRefusedWhenTheRunReachesTheCall(t *testing.T) {
	t.Parallel()

	_, err := walkBody(t, newHarness(t), "name = \"a\" + \":b\"\npatched(name)")

	require.ErrorContains(t, err, `patched: name "a:b" holds a character other than`)
}

func TestPatched_ANameThatIsNoTextIsRefusedWhenTheRunReachesTheCall(t *testing.T) {
	t.Parallel()

	_, err := walkBody(t, newHarness(t), "name = 3 + 4\npatched(name)")

	require.ErrorContains(t, err, "patched")
}

func TestPatched_ANameUsedTwiceInOneWorkflowIsRefusedByName(t *testing.T) {
	t.Parallel()

	_, err := walkBody(t, newHarness(t), "patched(\"greeting\")\npatched(\"greeting\")")

	require.ErrorContains(t, err, `patched name "greeting" is used twice in this run`)
}

func TestPatched_ACallOutsideAWorkflowRunIsRefused(t *testing.T) {
	t.Parallel()

	engine := newHarness(t).engine(t)
	s := &script{e: engine, ctx: engine.ctx}

	require.ErrorIs(t, s.patchScope("greeting"), errNoScope)
}

func TestPatched_ANameWithACharacterOfAStepNameIsRefused(t *testing.T) {
	t.Parallel()

	_, err := walkBody(t, newHarness(t), "patched(\"a:b\")")

	require.ErrorContains(t, err, `patched: name "a:b" holds a character other than`)
}

// A run of the local example from before the engine push failed in its command push. A resume on the file of now starts again at the failed step, so the
// engine push runs in its place with no unexpected step, and the example needs no patched for it. The old file is the current one with the command push.
func TestPatched_ARunOfTheOldLocalExampleWhoseCommandPushFailedPushesThroughTheEngineAfterAdoption(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	h := rig.h
	// No agent commits, so the gate and the review see the head of the folder, and the engine pushes it.
	h.gate.results = []GateResult{{Passed: true, Head: rig.head, Steps: stepsPass}}
	h.agents.result = func(request AgentRequest) agent.Result {
		if request.OutputFile != "" {
			rig.put(request.OutputFile, `{"verdict":"approve"}`)
		}

		return costing(1)
	}
	h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if len(request.Run) > 1 && request.Run[0] == "git" && request.Run[1] == "push" {
			return CommandOutput{}, errFake
		}

		return CommandOutput{}, nil
	}

	file := localExampleFile(t, false)
	current, err := os.ReadFile(file) //nolint:gosec // the file lies in the temp folder of this test
	require.NoError(t, err)

	old := strings.Replace(string(current), `push(name = "push", branch = item.id, head = check.head, expect = "")`, `command(name = "push", run = ["git", "push", "origin", "HEAD:refs/heads/" + item.id])`, 1)
	require.NotEqual(t, string(current), old, "the example holds the engine push")
	require.NoError(t, os.WriteFile(file, []byte(old), 0o600)) //nolint:gosec // the file lies in the temp folder of this test

	first, err := NewEngine(t.Context(), h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	_, err = first.RunFile(testItem, testProject, file, modeOff())
	require.ErrorContains(t, err, errFake.Error(), "the command push of the old file failed")
	require.NoError(t, first.Shutdown(t.Context()))

	client := h.client(t, testVersion)
	before, err := client.stepNames(testRun)
	require.NoError(t, err)
	require.True(t, slices.ContainsFunc(before, func(name string) bool { return strings.HasPrefix(name, "command:push#") }), "the old run recorded the command push: %v", before)

	require.NoError(t, os.WriteFile(file, current, 0o600)) //nolint:gosec // the file lies in the temp folder of this test
	require.NoError(t, client.ResumeOnThisFile(testItem))

	engine := h.engine(t)

	waitOn(t, conditionOf(runOfEngine(t, engine), func() bool {
		last, found, readErr := latestRun(engine.store(), testItem)

		return readErr == nil && found && last.terminal()
	}))

	last, found, err := latestRun(engine.store(), testItem)
	require.NoError(t, err)
	require.True(t, found)
	require.NoError(t, last.Status.Error, "the replay meets no unexpected step and the engine push ends the run")

	names, err := client.stepNames(testRun)
	require.NoError(t, err)
	assert.False(t, slices.ContainsFunc(names, func(name string) bool { return strings.HasPrefix(name, "command:push#") }), "the failed command push is not in the resumed run: %v", names)

	h.forge.mu.Lock()
	pushed := slices.Clone(h.forge.pushed)
	h.forge.mu.Unlock()
	require.Len(t, pushed, 1, "the engine pushes the approved head once")
	assert.True(t, strings.HasPrefix(pushed[0], testProject+"|"+testItem+"|"+testItem+"|"+rig.head+"|"), "the engine pushes the gated head to the branch named by the id of the item: %s", pushed[0])
}
