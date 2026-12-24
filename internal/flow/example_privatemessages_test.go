package flow

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/proc"
)

// The check of the commit messages before each push of the remediation example. The program of the check runs for real, on the repository of the rig.

// privateMessage holds the name of privateNames in another case, on two lines.
const privateMessage = "Fix the retry\n\nThe file of the ACME\nbank fails."

// privateNames is a list whose second entry is in privateMessage.
func privateNames() []any { return []any{"Other Name", privateName} }

// readsMessages runs each check of the commit messages as a program in the folder that dir gives, and returns the requests of the checks.
func readsMessages(t *testing.T, commands *fakeCommands, dir func(item string) string) *[]CommandRequest {
	t.Helper()

	var asked []CommandRequest

	inner := commands.git
	commands.git = func(request CommandRequest) (CommandOutput, bool) {
		if len(request.Run) < 4 || request.Run[3] != "messages" {
			if inner == nil {
				return CommandOutput{}, false
			}

			return inner(request)
		}

		asked = append(asked, request)

		var stdout, stderr bytes.Buffer

		cmd := proc.GroupCommand(t.Context(), request.Run[0], request.Run[1:], dir(request.Item))
		cmd.Stdin = strings.NewReader(request.Stdin)
		cmd.Stdout, cmd.Stderr = &stdout, &stderr

		if err := cmd.Run(); cmd.ProcessState == nil {
			require.NoError(t, err, "the check starts")
		}

		return CommandOutput{Stdout: stdout.String(), Stderr: stderr.String(), RC: cmd.ProcessState.ExitCode()}, true
	}

	return &asked
}

// commitsAName makes the first agent call that matches commit once with privateMessage, and returns the place of the commit.
func commitsAName(t *testing.T, h *harness, dir func(item string) string, matches func(AgentRequest) bool) *string {
	t.Helper()

	var head string

	inner := h.agents.result
	h.agents.result = func(request AgentRequest) agent.Result {
		if head == "" && matches(request) {
			tree := dir(request.Item)
			commitIn(t, tree, "private.txt")
			commitKept(t, tree, "commit", "-q", "--amend", "-m", privateMessage)
			head = gitIn(t, tree, "rev-parse", "HEAD")
		}

		return inner(request)
	}

	return &head
}

// refusesTheMessage asserts that the run ended with the refusal of the commit, that no push holds the commit, and that neither the refusal nor a recorded check holds the name or the message.
func refusesTheMessage(t *testing.T, engine *Engine, run string, err error, head string, pushed []string) {
	t.Helper()

	require.NotEmpty(t, head, "the agent committed")
	require.ErrorContains(t, err, "REFUSE: the message of the commit "+head+" holds the entry 2 of vars.private_names, so nothing was pushed.")
	assert.NotContains(t, strings.ToLower(err.Error()), "acme")
	assert.NotContains(t, err.Error(), "retry")
	assert.NotContains(t, strings.Join(pushed, "\n"), head, "the commit is not pushed")

	steps, err := dbos.GetWorkflowSteps(engine.ctx, run)
	require.NoError(t, err)

	checks := 0

	for _, step := range steps {
		if !strings.HasPrefix(step.StepName, "command:messages-") {
			continue
		}

		checks++

		record := strings.ToLower(fmt.Sprint(step.Output))
		assert.Contains(t, record, "stdout", "the record is the output of the command")
		assert.NotContains(t, record, "acme", "the record of the check holds no name")
		assert.NotContains(t, record, "retry", "the record of the check holds no message")
	}

	assert.Positive(t, checks, "the run recorded a check")
}

func promptHolds(marker string) func(AgentRequest) bool {
	return func(request AgentRequest) bool { return strings.Contains(request.Prompt, marker) }
}

func TestExamplePrivateNames_ACommitMessageThatHoldsANameStopsTheRunBeforeEachPush(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		verdict, marker, answer string
	}{
		"the implement step": {"approve", implementMarker, ""},
		"the sweep":          {"approve", sweepMarker, ""},
		"a fix":              {"changes", fixMarker, ""},
		"the settle step":    {"changes", settleMarker, "fix all"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, file := exampleRig(t, func(int) string { return tc.verdict })
			rig.setRound("fix_rounds", oneFixRound)
			rig.project.Vars["private_names"] = privateNames()

			folder := func(string) string { return rig.dir }
			readsMessages(t, rig.h.commands, folder)
			head := commitsAName(t, rig.h, folder, promptHolds(tc.marker))

			engine := rig.h.engine(t)
			done := pipelineInBackground(engine, file)

			if tc.answer != "" {
				waitOn(t, ownerAsks(t, rig.h))
				require.NoError(t, rig.h.client(t, testVersion).Reply(testItem, Reply{Text: tc.answer}))
			}

			refusesTheMessage(t, engine, testRun, receive(t, done).err, *head, rig.h.forge.pushed)
		})
	}

	t.Run("a fix that the owner answered", func(t *testing.T) {
		t.Parallel()

		rig, _, file := holdingRigAnswered(t, "fix", holdNote, changesThrough(1), designReviewLimit, "[]", false)
		rig.project.Vars["private_names"] = privateNames()

		folder := func(string) string { return rig.dir }
		readsMessages(t, rig.h.commands, folder)
		head := commitsAName(t, rig.h, folder, promptHolds(answerMarker))
		engine := rig.h.engine(t)

		_, err := answerHoldsWhileRunning(t, rig.h, holdAnswer, func() (ItemResult, error) { return runPipeline(engine, file) })

		refusesTheMessage(t, engine, testRun, err, *head, rig.h.forge.pushed)
	})
}

func TestExamplePrivateNames_AResolvedSyncWhoseMessageHoldsANameIsNotPushed(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "")
	rig.project.Vars["private_names"] = privateNames()
	withSync(t, rig, &syncScript{idle: true, lines: []string{"state=conflict branch=" + syncBranch + " source=main base_tip=abc", "synced", "state=current"}})

	for _, branch := range []string{syncBranch, "main"} {
		rig.repo.must(t, "update-ref", "refs/remotes/origin/"+branch, rig.kids.base)
	}

	folder := func(item string) string {
		dir, err := rig.h.trees.per(t.Context(), item)
		require.NoError(t, err)

		return dir
	}
	readsMessages(t, rig.h.commands, folder)
	head := commitsAName(t, rig.h, folder, promptHolds(syncResolveMarker))

	_, _, err := runSync(t, rig, false)

	refusesTheMessage(t, rig.last, passID(rig.roundBaseOf(t), 1, 1), err, *head, rig.h.forge.pushed)
	require.ErrorContains(t, err, "A new run makes this merge commit again.")
}

// The text of the refusal tells a person to reword the commit in the folder and to start the item again. This test does that, on a commit that follows a pushed one.
func TestExamplePrivateNames_ARewordedCommitPassesInTheNextRunAndIsPushedOnTopOfThePushedHead(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(review int) string {
		if review == 1 {
			return "changes"
		}

		return "approve"
	})
	rig.project.Vars["private_names"] = privateNames()

	folder := func(string) string { return rig.dir }
	readsMessages(t, rig.h.commands, folder)
	head := commitsAName(t, rig.h, folder, promptHolds(fixMarker))
	engine := rig.h.engine(t)

	_, err := runPipeline(engine, file)

	refusesTheMessage(t, engine, testRun, err, *head, rig.h.forge.pushed)
	assert.Contains(t, err.Error(), "git commit --amend")
	require.Equal(t, []string{pushOf(rig.head, "")}, rig.h.forge.pushed, "the head of the implement step is public")

	commitKept(t, rig.dir, "commit", "-q", "--amend", "-m", "Fix the retry")
	reworded := gitIn(t, rig.dir, "rev-parse", "HEAD")
	rig.h.gate.results = []GateResult{{Passed: true, Head: reworded, Tree: exampleTree}}

	require.NoError(t, rig.h.client(t, testVersion).Cancel(testItem), "a run that failed ends before the item starts again")
	require.Equal(t, reworded, gitIn(t, rig.dir, "rev-parse", "HEAD"), "the cancel keeps the folder and its commit")

	second, err := engine.runEntry(testItem, testProject, file, "pipeline", modeOff())

	require.NoError(t, err, "the reworded commit is no rewrite: the check of the history compares the start and the end of one agent call")
	assert.True(t, childOf(t, second).Approved)
	assert.Equal(t, []string{pushOf(rig.head, ""), pushOf(reworded, "")}, rig.h.forge.pushed, "the second run pushes with no lease, which git takes only as a fast forward")
	assert.Equal(t, rig.head, gitIn(t, rig.dir, "merge-base", rig.head, reworded), "the pushed head is an ancestor of the reworded commit")
}

func TestExamplePrivateNames_AGitErrorInTheMessageCheckStopsTheRunBeforeThePush(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	rig.project.Vars["private_names"] = privateNames()
	gitIn(t, rig.dir, "update-ref", "-d", "refs/remotes/origin/integration")
	readsMessages(t, rig.h.commands, func(string) string { return rig.dir })

	_, err := runPipeline(rig.h.engine(t), file)

	require.ErrorContains(t, err, "REFUSE: the step messages-implement could not read the messages of the commits that origin/integration does not hold, so nothing was pushed.")
	assert.Empty(t, rig.h.forge.pushed)
}

func TestExamplePrivateNames_TheMessageCheckRunsOnlyWithAListAndNoArgumentHoldsAName(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		names []any
		want  int
	}{
		"no list":       {nil, 0},
		"an empty list": {[]any{}, 0},
		"a list":        {privateNames(), 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, file := exampleRig(t, func(int) string { return "approve" })
			if tc.names != nil {
				rig.project.Vars["private_names"] = tc.names
			}

			asked := readsMessages(t, rig.h.commands, func(string) string { return rig.dir })

			_, err := runPipeline(rig.h.engine(t), file)

			require.NoError(t, err)
			require.Len(t, *asked, tc.want, "one push, so at most one check")
			assert.Len(t, rig.h.forge.pushed, 1)

			for _, request := range *asked {
				assert.NotContains(t, strings.ToLower(strings.Join(request.Run, " ")), "acme", "a process list shows the arguments")
				assert.Contains(t, request.Stdin, "2 "+privateName+"\n")
			}
		})
	}
}

// The base moves to a commit of another author whose message holds a name, and the agent merges it. The commit is public already, so the push of the lane goes on.
func TestExamplePrivateNames_ABaseCommitThatHoldsANameDoesNotStopTheLaneThatMergesTheBase(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		verdicts       func(int) string
		marker, answer string
	}{
		"a fix":           {changesThrough(1), fixMarker, ""},
		"the settle step": {func(int) string { return "changes" }, settleMarker, "fix all"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, file := exampleRig(t, tc.verdicts)
			rig.setRound("fix_rounds", oneFixRound)
			rig.project.Vars["private_names"] = privateNames()
			readsMessages(t, rig.h.commands, func(string) string { return rig.dir })

			merged := ""
			inner := rig.h.agents.result
			rig.h.agents.result = func(request AgentRequest) agent.Result {
				if merged == "" && strings.Contains(request.Prompt, tc.marker) {
					merged = mergesTheBase(t, rig)
				}

				return inner(request)
			}

			done := pipelineInBackground(rig.h.engine(t), file)

			if tc.answer != "" {
				waitOn(t, ownerAsks(t, rig.h))
				require.NoError(t, rig.h.client(t, testVersion).Reply(testItem, Reply{Text: tc.answer}))
			}

			require.NoError(t, receive(t, done).err)
			require.NotEmpty(t, merged, "the agent merged the base")
			assert.Contains(t, strings.Join(rig.h.forge.pushed, "\n"), "|"+merged+"|", "the merge is pushed")
		})
	}
}

// mergesTheBase moves the remote base to a new commit with privateMessage, merges it into the lane, and returns the head of the merge, which the next gate judges.
func mergesTheBase(t *testing.T, rig *agentRig) string {
	t.Helper()

	tree := gitIn(t, rig.dir, "rev-parse", rig.head+"^{tree}")
	moved := gitIn(t, rig.dir, "commit-tree", tree, "-p", rig.head, "-m", privateMessage)
	gitIn(t, rig.dir, "update-ref", "refs/remotes/origin/integration", moved)
	commitKept(t, rig.dir, "merge", "-q", "--no-ff", "-m", "Merge the base", moved)
	head := gitIn(t, rig.dir, "rev-parse", "HEAD")

	rig.h.gate.mu.Lock()
	defer rig.h.gate.mu.Unlock()

	for i := range rig.h.gate.results {
		rig.h.gate.results[i].Head = head
	}

	return head
}
