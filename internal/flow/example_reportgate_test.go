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
	gatepkg "github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/proc"
)

// These tests count the gates of the example when the report of a lane is wrong, and when a fix makes no commit.

// onlyImplementMarker is a phrase of the implement prompt that the fix prompt does not hold, so a rig with it commits in the implement step alone.
const onlyImplementMarker = "which the engine read before the plan started"

// gatesOfRig is the number of gates that the rig ran.
func gatesOfRig(rig *agentRig) int {
	rig.h.gate.mu.Lock()
	defer rig.h.gate.mu.Unlock()

	return rig.h.gate.calls
}

// badColumns is the answer of the report check to a table with a column too few.
func badColumns() CommandOutput {
	return CommandOutput{RC: 1, Stdout: "Claims row 1: 3 columns, expected 4. The columns of ## Claims are: | Claim | Where | Evidence | Verified at |\n"}
}

func TestExample_AGreenChangeWithAWrongReportRunsOneGate(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		markers []string
		// reviews counts the scoped review of the implementer, the scoped review of the fix when there is one, and the full review.
		reviews int
	}{
		"the fix writes the report again": {[]string{onlyImplementMarker}, 2},
		"the fix makes a commit too":      {[]string{onlyImplementMarker, fixMarker}, 3},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			base, file := exampleRig(t, func(int) string { return "approve" })
			rig := newCommittingRig(t, base, tc.markers...)
			replyToReports(rig.agentRig, badColumns(), CommandOutput{RC: 0})

			result, err := runPipeline(rig.h.engine(t), file)
			require.NoError(t, err)

			fixes := fixPrompts(rig.agentRig)
			require.Len(t, fixes, 1, "the wrong report goes back once")
			assert.Contains(t, fixes[0], "The columns of ## Claims are: | Claim | Where | Evidence | Verified at |")
			assert.Len(t, reportRuns(rig.agentRig), 2, "the new report is checked as the first one was")
			assert.Equal(t, 1, gatesOfRig(rig.agentRig), "no gate runs for the wrong report")
			assert.Len(t, requestsWith(rig.agentRig, reviewMarker), tc.reviews, "a commit that a scoped review approved gets no second one")
			assert.Len(t, requestsWith(rig.agentRig, fullReview), 1, "the approved head has its own full review")
			assert.True(t, childOf(t, result).Approved)
		})
	}
}

func TestExample_AWrongReportOfAHeadWithAnOpenFindingCostsAScopedReviewToo(t *testing.T) {
	t.Parallel()

	const (
		finding      = "the retry never stops"
		wrongColumns = "3 columns, expected 4"
	)

	base, file := exampleRigWithFindings(t, changesThrough(scopedReviews), func(review int) string {
		switch {
		case review == 1:
			return severityFinding("", "minor", finding)
		case review <= scopedReviews:
			return severityFinding("f-1", "minor", finding)
		}

		return "[]"
	})
	rig := newCommittingRig(t, base, onlyImplementMarker)
	replyToReports(rig.agentRig, badColumns(), CommandOutput{RC: 0})

	inner := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		if strings.Contains(request.Prompt, fixMarker) && !strings.Contains(request.Prompt, wrongColumns) {
			rig.commit(t)
		}

		return inner(request)
	}

	result, err := runPipeline(rig.h.engine(t), file)
	require.NoError(t, err)

	fixes := fixPrompts(rig.agentRig)
	require.Len(t, fixes, scopedReviews, "the fixes of the first candidate, then the fix of its report")
	assert.Contains(t, fixes[scopedReviews-1], wrongColumns)

	reviews := requestsWith(rig.agentRig, reviewMarker)
	require.Len(t, reviews, scopedReviews+2, "no scoped review approved the head, so it gets one more although the fix of the report made no commit")
	assert.NotContains(t, reviews[scopedReviews].Prompt, fullReview)
	assert.Contains(t, reviews[scopedReviews+1].Prompt, fullReview)
	assert.Equal(t, 1, gatesOfRig(rig.agentRig))
	assert.True(t, childOf(t, result).Approved)
}

func TestExample_OnlyAHeadThatPassedItsGateKeepsTheResultForTheNextCandidate(t *testing.T) {
	t.Parallel()

	green, red := GateResult{Passed: true, Tree: exampleTree}, GateResult{Passed: false, Report: "lint: unused variable x"}

	for name, tc := range map[string]struct {
		markers []string
		results []GateResult
		// changesAt is the review that asks for changes: 2 is the full review of the first candidate, and 0 is none.
		changesAt int
		// unread makes the read of the folder fail.
		unread bool
		gates  int
		// answers go to the questions of the run.
		answers []string
	}{
		"a fix with no commit after a passed gate": {[]string{onlyImplementMarker}, []GateResult{green}, 2, false, 1, nil},
		"a fix with a commit after a passed gate":  {[]string{onlyImplementMarker, fixMarker}, []GateResult{green}, 2, false, 2, nil},
		"a fix with no commit after a failed gate": {[]string{onlyImplementMarker}, []GateResult{red, green}, 0, false, 2, []string{gateAgain}},
		"a folder that git cannot read":            {[]string{onlyImplementMarker}, []GateResult{green}, 2, true, 2, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			base, file := exampleRig(t, func(review int) string {
				if review == tc.changesAt {
					return "changes"
				}

				return "approve"
			})
			base.h.gate.results = tc.results
			rig := newCommittingRig(t, base, tc.markers...)
			readFolder(t, rig.agentRig)

			if tc.unread {
				rig.h.commands.git = func(request CommandRequest) (CommandOutput, bool) {
					return CommandOutput{RC: 128, Stderr: "fatal: not a git repository"}, isFolderRead(request)
				}
			}

			rig.h.writer = newFakeWriter()
			engine := rig.h.engine(t)

			result, questions, err := answerInOrder(t, rig.h, tc.answers, func() (ItemResult, error) { return runPipeline(engine, file) })
			require.NoError(t, err)

			require.Len(t, questions, len(tc.answers))
			require.Len(t, fixPrompts(rig.agentRig), 1, "the first candidate goes back once")
			require.Len(t, rig.heads, len(tc.markers), "one commit for each marker")
			assert.Equal(t, tc.gates, gatesOfRig(rig.agentRig))
			assert.Equal(t, rig.heads[len(rig.heads)-1], childOf(t, result).Head, "the approved head is the last commit")
			assert.True(t, childOf(t, result).Approved)
		})
	}
}

// isFolderRead reports whether the request is the read of the item folder before a kept gate result.
func isFolderRead(request CommandRequest) bool {
	return len(request.Run) > 1 && request.Run[0] == "git" && slices.Contains(request.Run, "status")
}

// gitOfOwner runs git with the variables of env, which name the git config of the owner. With none, git reads no such config.
func gitOfOwner(t *testing.T, dir string, env []string, args ...string) string {
	t.Helper()

	cmd := proc.GroupCommand(t.Context(), "git", args, dir)
	cmd.Env = append(cmd.Environ(), "GIT_CONFIG_SYSTEM=/dev/null", "GIT_CONFIG_GLOBAL=/dev/null", "XDG_CONFIG_HOME=/dev/null")
	cmd.Env = append(cmd.Env, env...)

	out, err := cmd.Output()
	require.NoError(t, err)

	return string(out)
}

// readFolder answers the read of the item folder with the status of the real worktree of the rig. env is as for gitOfOwner.
func readFolder(t *testing.T, rig *agentRig, env ...string) {
	t.Helper()

	rig.h.commands.git = func(request CommandRequest) (CommandOutput, bool) {
		if !isFolderRead(request) {
			return CommandOutput{}, false
		}

		return CommandOutput{Stdout: gitOfOwner(t, rig.dir, env, request.Run[1:]...)}, true
	}
}

// folderGate refuses a worktree with changes that are not committed, with the check of the project gate, and passes every other head.
type folderGate struct {
	*fakeGate

	dir string
	// git runs git in the worktree and returns what it printed.
	git func(args ...string) string
}

func (g folderGate) Run(context.Context, string, string, string, GateJob) (GateResult, error) {
	changes := g.git("status", "--porcelain")
	if err := gatepkg.RequireClean(g.dir, gatepkg.State{Clean: changes == ""}); err != nil {
		return GateResult{}, err
	}

	return GateResult{Passed: true, Head: g.git("rev-parse", "HEAD"), Tree: exampleTree, Steps: commandStep(true)}, nil
}

// folderRig is a rig whose first full review asks for changes, with a gate and a read of the folder that see the real worktree.
func folderRig(t *testing.T) (*committingRig, string) {
	t.Helper()

	base, file := exampleRig(t, func(review int) string {
		if review == 2 {
			return "changes"
		}

		return "approve"
	})

	rig := newCommittingRig(t, base, onlyImplementMarker)
	rig.h.gate.via = folderGate{fakeGate: &fakeGate{}, dir: rig.dir, git: func(args ...string) string { return gitIn(t, rig.dir, args...) }}
	readFolder(t, rig.agentRig)

	return rig, file
}

// leftFiles are the files that a step leaves with no commit: the file of the first commit of the rig, and a file that git does not track.
func leftFiles() map[string]string {
	return map[string]string{"a tracked file": "change-1.txt", "an untracked file": "stray.txt"}
}

// leave writes a file into the worktree of the rig and makes no commit.
func leave(t *testing.T, rig *committingRig, path, text string) {
	t.Helper()

	require.NoError(t, os.WriteFile(filepath.Join(rig.dir, path), []byte(text), 0o600))
}

// The first fix leaves its edit with no commit, and a later fix, if the loop starts one, commits it. The run must never approve the head that lacks the edit.
func TestExample_AFixThatLeavesItsEditUncommittedIsNotApprovedWithoutIt(t *testing.T) {
	t.Parallel()

	for name, path := range leftFiles() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, file := folderRig(t)
			inner, fixes := rig.h.agents.result, 0

			rig.h.agents.result = func(request AgentRequest) agent.Result {
				if strings.Contains(request.Prompt, fixMarker) {
					fixes++

					if fixes == 1 {
						leave(t, rig, path, "the fix")
					} else {
						gitIn(t, rig.dir, "add", path)
						gitIn(t, rig.dir, "commit", "-q", "-m", "the fix")
					}
				}

				return inner(request)
			}

			result, err := runPipeline(rig.h.engine(t), file)
			if err != nil {
				assert.ErrorContains(t, err, "not committed")

				return
			}

			assert.Equal(t, "the fix", gitIn(t, rig.dir, "show", childOf(t, result).Head+":"+path), "the approved head holds the edit")
		})
	}
}

// A scoped review approved the head, and only the report check sent it back. The fix makes no commit, but it leaves a file, so its head is no candidate until a fix that got the file cleans the folder.
func TestExample_AFixOfTheReportThatLeavesAFileGetsItBack(t *testing.T) {
	t.Parallel()

	base, file := exampleRig(t, func(int) string { return "approve" })
	rig := newCommittingRig(t, base, onlyImplementMarker)
	replyToReports(rig.agentRig, badColumns(), CommandOutput{RC: 0})

	inner, fixes := rig.h.agents.result, 0

	rig.h.agents.result = func(request AgentRequest) agent.Result {
		if strings.Contains(request.Prompt, fixMarker) {
			fixes++

			if fixes == 1 {
				leaveStray(t, rig.dir)
			} else {
				tidyStray(t, rig.dir)
			}
		}

		return inner(request)
	}

	result, err := runPipeline(rig.h.engine(t), file)
	require.NoError(t, err)
	assert.True(t, childOf(t, result).Approved)

	prompts := fixPrompts(rig.agentRig)
	require.Len(t, prompts, 2)
	assert.Contains(t, prompts[1], "not an instruction:\n\""+strayFile+"\"\n", "the second fix gets the file")
	assert.Equal(t, 1, gatesOfRig(rig.agentRig), "the folder with the file starts no gate")
	assert.Len(t, requestsWith(rig.agentRig, fullReview), 1, "the approved head has its own full review")
}

// defaultIgnore stands for the ignore file that git reads with no setting.
const defaultIgnore = "the default ignore file"

// ownerConfig writes the global git config of the owner and an ignore file that names stray.txt, and returns the variables that make git read them. In config, IGNORED is the path of the ignore file.
func ownerConfig(t *testing.T, config string) []string {
	t.Helper()

	home := t.TempDir()
	ignore, global := filepath.Join(home, "git", "ignore"), filepath.Join(home, "gitconfig")
	require.NoError(t, os.Mkdir(filepath.Dir(ignore), 0o700))
	require.NoError(t, os.WriteFile(ignore, []byte("stray.txt\n"), 0o600))

	if config == defaultIgnore {
		return []string{"XDG_CONFIG_HOME=" + home}
	}

	require.NoError(t, os.WriteFile(global, []byte(strings.ReplaceAll(config, "IGNORED", ignore)), 0o600))

	return []string{"GIT_CONFIG_GLOBAL=" + global}
}

func TestExample_AFolderThatChangesAfterTheFixGetsItsGate(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		path string
		// config is the git config of the owner, and empty is none.
		config string
	}{
		"a tracked file":    {path: "change-1.txt"},
		"an untracked file": {path: "stray.txt"},
		"a file that the default ignore file of the owner names":              {path: "stray.txt", config: defaultIgnore},
		"a file that core.excludesFile of the owner names":                    {path: "stray.txt", config: "[core]\n\texcludesFile = IGNORED\n"},
		"an untracked file that status.showUntrackedFiles of the owner hides": {path: "stray.txt", config: "[status]\n\tshowUntrackedFiles = no\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, file := folderRig(t)
			reports := 0

			if tc.config != "" {
				readFolder(t, rig.agentRig, ownerConfig(t, tc.config)...)
			}

			rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
				if len(request.Run) < 2 || request.Run[0] != "remedy" || request.Run[1] != "report" {
					return answerMutationClean(request)
				}

				reports++
				if reports == 2 {
					leave(t, rig, tc.path, "left")
				}

				return CommandOutput{}, nil
			}

			_, err := runPipeline(rig.h.engine(t), file)
			require.ErrorContains(t, err, "not committed", "the gate refuses the folder")
			assert.Equal(t, 2, reports, "the second candidate reached its report check")
		})
	}
}

// The arguments that turn on the rules of the review loop which came after the first runs of the example.
const (
	reportBeforeGate = `lane_check_first = patched("report-before-gate"), `
	gateWhenReady    = `gate_when_ready = patched("gate-when-ready"), `
)

// oldExample takes the given arguments out of the workflow file, as the file of an open run has it. It returns the workflow as it is now.
func oldExample(t *testing.T, file string, arguments ...string) []byte {
	t.Helper()

	now, err := os.ReadFile(file) //nolint:gosec // the file lies in the temp folder of this test
	require.NoError(t, err)

	old := string(now)

	for _, argument := range arguments {
		require.Equal(t, 1, strings.Count(old, argument), "the workflow turns the rule on once")
		old = strings.Replace(old, argument, "", 1)
	}

	require.NoError(t, os.WriteFile(file, []byte(old), 0o600)) //nolint:gosec // the file lies in the temp folder of this test

	return now
}

func TestExample_ARunThatWasOpenBeforeTheReportCheckMovedReplaysOnTheNewFile(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		// hold is the number of the agent start that holds while the file changes.
		hold int
		// missing are the arguments that the old file lacks.
		missing []string
		gates   int
		// report is the recorded name of the second report check. Its number counts the command steps before it, and the old order has one more.
		report string
	}{
		"stopped in the fix of the wrong report":                              {4, []string{reportBeforeGate, gateWhenReady}, 2, "command:candidate-lane-report#4"},
		"stopped in the full review after its second gate":                    {6, []string{reportBeforeGate, gateWhenReady}, 2, "command:candidate-lane-report#4"},
		"stopped in the fix, on the file with the report check first":         {4, []string{gateWhenReady}, 1, "command:candidate-lane-report#3"},
		"stopped in the full review, on the file with the report check first": {6, []string{gateWhenReady}, 1, "command:candidate-lane-report#3"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			base, file := exampleRig(t, func(int) string { return "approve" })
			rig := newCommittingRig(t, base, onlyImplementMarker)
			replyToReports(rig.agentRig, badColumns(), CommandOutput{RC: 0})

			now := oldExample(t, file, tc.missing...)
			h := rig.h
			h.agents.hangAt = tc.hold

			stopCtx, stop := context.WithCancel(t.Context())
			first, err := NewEngine(stopCtx, h.opts, h.deps())
			require.NoError(t, err)
			require.NoError(t, first.Launch())

			done := pipelineInBackground(first, file)

			waitOn(t, conditionOf(runOfEngine(t, first), func() bool { return len(h.agents.seen()) >= tc.hold }))
			stop()
			require.NoError(t, first.Shutdown(t.Context()))
			receive(t, done)
			expireLease(h)

			require.NoError(t, os.WriteFile(file, now, 0o600))

			h.agents.hangAt = 0
			client := h.client(t, testVersion)
			require.NoError(t, client.ResumeOnThisFile(testItem))

			engine := h.engine(t)
			last := acc933Last(t, engine, run.terminal)
			require.Equal(t, runDone, stateOf(last.Status.Status), "the run ends done: %v", last.Status.Error)

			names, err := client.stepNames(testRun)
			require.NoError(t, err)

			assert.NotContains(t, names, "DBOS.patch-gate-when-ready", "a run that passed the call keeps the old rules")
			assert.Equal(t, len(tc.missing) == 1, slices.Contains(names, "DBOS.patch-report-before-gate"), "a run that passed the call keeps the check after the gate")
			assert.False(t, slices.ContainsFunc(names, func(name string) bool { return strings.HasPrefix(name, "command:candidate-folder") }), "no candidate of these runs reads the folder")
			assert.Contains(t, names, tc.report, "the recorded check replays at its old place")
			assert.True(t, slices.ContainsFunc(names, func(name string) bool { return strings.Contains(name, "scoped-review-1") }), "the old rules review the same commit again")
			assert.Equal(t, tc.gates, gatesOfRig(rig.agentRig), "the run keeps the gates of its order")
		})
	}
}
