package flow

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
)

// cutFlow is a workflow file with one command that works and one that fails while the rig is broken.
const cutFlow = "def main(item):\n    command(name = \"build\", run = [\"build\"])\n    command(name = \"check\", run = [\"check\"])\n"

// scriptFailFlow is a workflow file with one command that works and a fail of the script after it, so the run fails outside a step.
const scriptFailFlow = "def main(item):\n    command(name = \"build\", run = [\"build\"])\n    fail(\"not today\")\n"

// cutRig is one engine, and one client that resumes the run of the test item on it.
type cutRig struct {
	h      *harness
	file   string
	engine *Engine
	client *Client
	broken atomic.Bool
}

// newCutRig writes text as the workflow file and launches the engine. The check command fails until the test clears broken.
func newCutRig(t *testing.T, text string) *cutRig {
	t.Helper()

	return cutRigOn(t, newHarness(t), text)
}

// cutRigOn is newCutRig over a harness that the test prepared.
func cutRigOn(t *testing.T, h *harness, text string) *cutRig {
	t.Helper()

	rig := &cutRig{h: h, file: writeFlow(t, text)}
	rig.broken.Store(true)
	rig.h.commands.before = func(_ context.Context, request CommandRequest) error {
		if rig.broken.Load() && request.Run[0] == "check" {
			return errFake
		}

		return nil
	}
	rig.engine = rig.h.engine(t)
	rig.client = rig.h.client(t, testVersion)

	return rig
}

// fails runs the file for the first time and requires that the run fails.
func (r *cutRig) fails(t *testing.T) {
	t.Helper()

	_, err := runFileWithin(t, r.engine, r.file)
	require.Error(t, err)
}

// after resumes the run with resume and returns it once it ended.
func (r *cutRig) after(t *testing.T, resume func(item string) error) run {
	t.Helper()
	require.NoError(t, resume(testItem))

	return acc933Last(t, r.engine, func(r run) bool { return r.terminal() })
}

func TestReplayCut_ARunStoppedAtAStepFinishesOnTheChangedFileInBothOrdersOfTheCommands(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		plainFirst bool
		released   []string
	}{
		"on this file at once":        {false, []string{"owner-12", "owner-12#2"}},
		"after a plain resume failed": {true, []string{"owner-12", "owner-12#2", "owner-12#3"}},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newCutRig(t, cutFlow)
			rig.fails(t)
			acc933Write(t, rig.file, cutFlow+"    now()\n")

			if tt.plainFirst {
				refused := rig.after(t, rig.client.Resume)
				require.Equal(t, runFailed, stateOf(refused.Status.Status))
				require.ErrorContains(t, refused.Status.Error, "changed since the run started")
				require.ErrorContains(t, refused.Status.Error, "beehest resume "+testItem+" --on-this-file")
				assert.NotContains(t, acc933Err(refused), "does not fit the finished steps", "the error shows the cause and the command, and no internal step")
				require.Equal(t, []string{"owner-12", "owner-12#2"}, rig.h.life.releasedBy(), "the refused run gave the claim of its resume back")
			}

			rig.broken.Store(false)

			last := rig.after(t, rig.client.ResumeOnThisFile)
			require.Equal(t, runDone, stateOf(last.Status.Status), acc933Err(last))
			assert.Equal(t, testRun, last.Status.ID, "the same run finished")
			assert.Equal(t, []string{"build", "check"}, rig.h.commands.ran(), "the step that finished before the change did not run again")
			assert.Equal(t, tt.released, rig.h.life.releasedBy(), "each claim went back once")
		})
	}
}

func TestReplayCut_ARunRefusedBeforeItsFirstScriptStepFinishesOnTheChangedFile(t *testing.T) {
	t.Parallel()

	folders := newRepos(t)
	h := newHarness(t)
	h.trees = presentTrees(folders.tree)
	rig := cutRigOn(t, h, cutFlow)
	rig.broken.Store(false)
	rig.h.life.onClaim = sync.OnceFunc(func() { acc933Write(t, rig.file, cutFlow+"    now()\n") })

	rig.fails(t)
	require.Equal(t, []string{"owner-12"}, rig.h.life.releasedBy())
	assert.DirExists(t, folders.tree, "the next resume of the run goes on in its worktree")

	steps, err := dbos.GetWorkflowSteps(rig.engine.ctx, testRun)
	require.NoError(t, err)
	assert.Negative(t, releaseIndex(steps), "the refused run recorded no release")

	last := rig.after(t, rig.client.ResumeOnThisFile)
	require.Equal(t, runDone, stateOf(last.Status.Status), acc933Err(last))
	assert.Equal(t, []string{"build", "check"}, rig.h.commands.ran())
	assert.Equal(t, []string{"owner-12", "owner-12#2"}, rig.h.life.releasedBy())
}

func TestReplayCut_AnAdoptedFileThatEndsBeforeTheRecordedStepsGivesTheClaimBackAndCanBeRestored(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		file, want string
		names      []string
	}{
		"the file ends with no error": {"def main(item):\n    pass\n", "the workflow file ends before the step", []string{"resume " + testItem}},
		"the file ends with an error": {"def main(item):\n    fail(\"not today\")\n", "not today", []string{}},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newCutRig(t, cutFlow)
			rig.fails(t)
			acc933Write(t, rig.file, tt.file)

			short := rig.after(t, rig.client.ResumeOnThisFile)
			require.Equal(t, runFailed, stateOf(short.Status.Status))
			require.ErrorContains(t, short.Status.Error, tt.want)
			assert.NotContains(t, acc933Err(short), "does not fit the finished steps")
			assert.Equal(t, tt.names, namedCommands(short.Status.Error))
			assert.Equal(t, len(tt.names) > 0, strings.Contains(acc933Err(short), "beehest resume 12 --on-this-file"), "%v", short.Status.Error)
			require.Equal(t, []string{"owner-12", "owner-12#2"}, rig.h.life.releasedBy())

			acc933Write(t, rig.file, cutFlow)
			rig.broken.Store(false)

			last := rig.after(t, rig.client.ResumeOnThisFile)
			require.Equal(t, runDone, stateOf(last.Status.Status), acc933Err(last))
			assert.Equal(t, []string{"build", "check"}, rig.h.commands.ran())
		})
	}
}

func TestReplayCut_AResumeThatEndsInTheNormalWayGivesItsClaimBackOnce(t *testing.T) {
	t.Parallel()

	rig := newCutRig(t, cutFlow)
	rig.fails(t)
	rig.broken.Store(false)

	last := rig.after(t, rig.client.Resume)
	require.Equal(t, runDone, stateOf(last.Status.Status), acc933Err(last))
	assert.Equal(t, []string{"owner-12", "owner-12#2"}, rig.h.life.releasedBy())
}

func TestReplayCut_ARunThatFailedOutsideAStepGivesEachClaimBackAndFinishesOnTheChangedFile(t *testing.T) {
	t.Parallel()

	rig := newCutRig(t, scriptFailFlow)
	rig.broken.Store(false)
	rig.fails(t)

	last := rig.after(t, rig.client.Resume)
	require.Equal(t, runFailed, stateOf(last.Status.Status))
	require.ErrorContains(t, last.Status.Error, "not today")
	require.Equal(t, []string{"owner-12", "owner-12#2"}, rig.h.life.releasedBy(), "the resume gave its own claim back")

	acc933Write(t, rig.file, cutFlow)

	last = rig.after(t, rig.client.ResumeOnThisFile)
	require.Equal(t, runDone, stateOf(last.Status.Status), acc933Err(last))
	assert.Equal(t, []string{"build", "check"}, rig.h.commands.ran(), "the finished step did not run again")
	assert.Equal(t, []string{"owner-12", "owner-12#2", "owner-12#3"}, rig.h.life.releasedBy())
}

func TestReplayCut_ARunThatFailedOutsideAStepRunsNoAgentAgain(t *testing.T) {
	t.Parallel()

	agents := newAgentRig(t)
	agents.reply("", exited)

	rig := cutRigOn(t, agents.h, scriptFailFlow)
	rig.file = flowFile(t, bodyFlow(agentCallText("")+"fail(\"not today\")\n"), "Work.\n")
	rig.fails(t)
	require.Len(t, agents.h.agents.seen(), 1)

	last := rig.after(t, rig.client.Resume)
	require.ErrorContains(t, last.Status.Error, "not today")

	acc933Write(t, rig.file, bodyFlow(agentCallText("")+"now()\n"))

	last = rig.after(t, rig.client.ResumeOnThisFile)
	require.Equal(t, runDone, stateOf(last.Status.Status), acc933Err(last))
	assert.Len(t, agents.h.agents.seen(), 1, "the agent step before the failure did not run again")
	assert.Equal(t, []string{"owner-12", "owner-12#2", "owner-12#3"}, rig.h.life.releasedBy())
}

// presentTrees is the trees of one item folder that a release can remove. A folder that is gone reads as no folder, as the real trees report it.
func presentTrees(dir string) *fakeTrees {
	return &fakeTrees{per: func(context.Context, string) (string, error) {
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			return "", nil
		}

		return dir, nil
	}, dir: dir}
}

func TestReplayCut_ASecondReleaseKeepsUncommittedEditsAndAcceptsAFolderThatIsGone(t *testing.T) {
	t.Parallel()

	for name, edited := range map[string]bool{"edits that no commit holds": true, "a folder that the first release removed": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			folders := newRepos(t)
			stray := filepath.Join(folders.tree, strayFile)

			if edited {
				require.NoError(t, os.WriteFile(stray, []byte("not committed"), 0o600))
			}

			h := newHarness(t)
			h.trees = presentTrees(folders.tree)
			rig := cutRigOn(t, h, scriptFailFlow)
			rig.fails(t)

			first := acc933Last(t, rig.engine, func(r run) bool { return r.terminal() })
			last := rig.after(t, rig.client.Resume)

			assert.Equal(t, acc933Err(first), acc933Err(last), "the second release adds no error")
			assert.Equal(t, []string{"owner-12", "owner-12#2"}, rig.h.life.releasedBy())

			if !edited {
				assert.NoDirExists(t, folders.tree)

				return
			}

			kept, err := os.ReadFile(stray) //nolint:gosec // a file of the test
			require.NoError(t, err)
			assert.Equal(t, "not committed", string(kept))
		})
	}
}

func TestReplayCut_ARunWhoseReleaseAnOlderBuildKeptFinishesOnTheChangedFile(t *testing.T) {
	t.Parallel()

	rig := newCutRig(t, scriptFailFlow)
	rig.broken.Store(false)
	rig.fails(t)

	// An older build rewound such a run to the end of its history, so its recorded release replayed and freed no claim.
	steps, err := dbos.GetWorkflowSteps(rig.engine.ctx, testRun)
	require.NoError(t, err)

	old := rig.after(t, func(string) error { return rig.client.rewind(testRun, len(steps)) })
	require.ErrorContains(t, old.Status.Error, "not today")
	require.Equal(t, []string{"owner-12"}, rig.h.life.releasedBy(), "the replay of the recorded release frees nothing")

	acc933Write(t, rig.file, cutFlow)

	last := rig.after(t, rig.client.ResumeOnThisFile)
	require.Equal(t, runDone, stateOf(last.Status.Status), acc933Err(last))
	assert.Equal(t, []string{"build", "check"}, rig.h.commands.ran())
	assert.Equal(t, []string{"owner-12", "owner-12#2"}, rig.h.life.releasedBy())
}

func TestReplayCut_AParentReopensAChildThatFailedOutsideAStepOnce(t *testing.T) {
	t.Parallel()

	const parent = "\ndef main(item):\n    gather(spawn(items = [\"22\"], entry = \"worker\", name = \"fan\"), failure = \"raise\", name = \"fan\")\n"

	const worker = "def worker(item):\n    command(name = \"w\", run = [\"w\"])\n"

	rig := newCutRig(t, worker+"    fail(\"not today\")\n"+parent)
	rig.fails(t)

	takes := func() int {
		rig.h.life.mu.Lock()
		defer rig.h.life.mu.Unlock()

		return rig.h.life.takes["22"]
	}
	require.Equal(t, 1, takes())

	last := rig.after(t, rig.client.Resume)
	require.ErrorContains(t, last.Status.Error, "item 22 did not finish")
	require.Equal(t, 2, takes(), "the resume reopened the child once")
	require.ElementsMatch(t, []string{"owner-22", "owner-12", "owner-22#2", "owner-12#2"}, rig.h.life.releasedBy(), "each claim of the child and of the parent went back once")

	acc933Write(t, rig.file, worker+"    now()\n"+parent)

	last = rig.after(t, rig.client.ResumeOnThisFile)
	require.Equal(t, runDone, stateOf(last.Status.Status), acc933Err(last))
	assert.Equal(t, 3, takes())
	assert.Equal(t, []string{"w"}, rig.h.commands.ranBy("22"), "the finished step of the child did not run again")
}

func TestReplayCut_ARunThatFailedAndWasCanceledGivesTheClaimOfItsResumeBack(t *testing.T) {
	t.Parallel()

	rig := newCutRig(t, scriptFailFlow)
	rig.broken.Store(false)
	rig.fails(t)
	require.NoError(t, rig.client.Cancel(testItem))

	last := rig.after(t, rig.client.Resume)
	require.ErrorContains(t, last.Status.Error, "not today")
	require.Equal(t, []string{"owner-12", "owner-12#2"}, rig.h.life.releasedBy())

	acc933Write(t, rig.file, cutFlow)

	last = rig.after(t, rig.client.ResumeOnThisFile)
	require.Equal(t, runDone, stateOf(last.Status.Status), acc933Err(last))
	assert.Equal(t, []string{"build", "check"}, rig.h.commands.ran(), "the finished step did not run again")
	assert.Equal(t, []string{"owner-12", "owner-12#2", "owner-12#3"}, rig.h.life.releasedBy())
}

func TestReplayCut_ACutReplayGivesItsClaimBackAndKeepsAWorktreeThatIsSafeToRemove(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		file   string
		resume func(c *Client, item string) error
		want   string
	}{
		"the file was refused":                     {defaultFlow + "    now()\n", (*Client).Resume, "changed since the run started"},
		"the file ends before the recorded steps":  {"def main(item):\n    pass\n", (*Client).ResumeOnThisFile, "the workflow file ends before the step"},
		"the file fails before the recorded steps": {"def main(item):\n    fail(\"not today\")\n", (*Client).ResumeOnThisFile, "not today"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newFailedRig(t, config.Database{})
			r.h.flowIs(t, tt.file)

			require.NoError(t, tt.resume(r.client, testItem))
			last := acc933Last(t, r.engine, func(r run) bool { return r.terminal() })

			require.ErrorContains(t, last.Status.Error, tt.want)
			assert.Equal(t, []string{"owner-12", "owner-12#2"}, r.h.life.releasedBy())
			assert.DirExists(t, r.tree, "the next resume of the run goes on in its worktree")
		})
	}
}

func TestReplayCut_ARefusedRunWhoseClaimCannotGoBackSaysBoth(t *testing.T) {
	t.Parallel()

	rig := newCutRig(t, cutFlow)
	rig.fails(t)
	acc933Write(t, rig.file, cutFlow+"    now()\n")

	rig.h.life.mu.Lock()
	rig.h.life.failing = map[string]bool{"release": true}
	rig.h.life.mu.Unlock()

	last := rig.after(t, rig.client.Resume)
	require.ErrorContains(t, last.Status.Error, "changed since the run started")
	assert.ErrorContains(t, last.Status.Error, "release of item 12: "+errFake.Error())
}

func TestReplayCut_AFailedReadOfTheRecordedStepsCutsNoRun(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := h.engine(t)
	a := &attempt{id: testRun, in: ItemInput{Item: testItem, Project: testProject}}
	replay := claimTake{owner: testOwner + testItem}

	// The context of the engine is in no workflow, so the read of the reached step fails.
	_, err := engine.nextRecorded(engine.ctx, a, replay)
	require.ErrorContains(t, err, "read the steps of "+testRun)

	require.NoError(t, engine.replayCut(engine.ctx, a, replay, nil), "a finished run stays finished and releases its item in the normal way")
	require.NoError(t, engine.replayCut(engine.ctx, a, replay, errFake), "a failed run releases its item in the normal way too")
}
