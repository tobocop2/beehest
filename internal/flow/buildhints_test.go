package flow

import (
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/workflow"
)

// spawnOneByOne fails at the gather of item 21 while the run of item 22 is open.
const spawnOneByOne = spawnWorker + `def main(item):
    a = spawn(items = ["21"], entry = "worker", name = "a")
    b = spawn(items = ["22"], entry = "worker", name = "b")
    command(name = "hold", run = ["hold"])
    gather(a.runs, failure = "raise", name = "first")
    gather(b.runs, failure = "raise", name = "second")
`

func TestHints_ASpawnThatMeetsAnOpenRunOfAnotherBuildNamesCommandsThatWork(t *testing.T) {
	t.Parallel()

	for way, wantAttempts := range map[string]int{"move": 1, "cancel": 2} {
		t.Run(way, func(t *testing.T) {
			t.Parallel()

			h, _ := newWorkRuns(t, 3)
			engine := h.engine(t)

			_, err := engine.RunFile(testItem, testProject, writeFlow(t, spawnOneByOne), modeOff())
			require.ErrorContains(t, err, "did not finish")
			require.NoError(t, engine.Shutdown(t.Context()))

			client := h.client(t, otherBuild)
			require.NoError(t, client.ResumeOnThisBuild(testItem))

			h.opts.Version = otherBuild
			here := h.engine(t)
			refused := acc933Last(t, here, run.terminal).Status.Error
			require.ErrorContains(t, refused, "item 22 has an open run, item-22-r1, of another build")
			require.ErrorContains(t, refused, "Run beehest resume 22 --on-this-build to move it to this build, or end it with beehest cancel 22 on the build that started it")
			require.Equal(t, []string{"resume 22", "cancel 22"}, namedCommands(refused), "%v", refused)
			require.ErrorIs(t, client.Cancel("22"), errStranded, "this build does not cancel the run")

			if way == "move" {
				expireLease(h)
				require.NoError(t, client.ResumeOnThisBuild("22"))
				h.beats.setRenewed(time.Now())
			} else {
				require.NoError(t, h.client(t, testVersion).Cancel("22"))
				h.tick(t)
			}

			require.NoError(t, client.Resume(testItem))

			last := acc933Last(t, here, run.terminal)
			require.Equal(t, runDone, stateOf(last.Status.Status), "error: %v", last.Status.Error)
			assert.Equal(t, dbos.WorkflowStatusSuccess, childStatus(t, here, "22"))
			assert.Equal(t, wantAttempts, attempts(t, here, "22"))
		})
	}
}

func TestHints_AStartUnderAnotherProjectEndsTheOpenRunOnItsBuild(t *testing.T) {
	t.Parallel()

	h, engine, client := strandedHarness(t)
	require.NoError(t, engine.Shutdown(t.Context()))

	h.opts.Version = otherBuild
	here, file := h.engine(t), writeFlow(t, "def main(item):\n    pass\n")

	_, started := here.RunFile(testItem, "other", file, modeOff())
	_, replaced := here.RunFile(testItem, "other", file, modeOff(), RunOnOpen(workflow.OnOpenReplace))
	_, spawned := here.planOne(t.Context(), ItemInput{Item: "9", Project: "other"}, testItem, nil, false)
	delayed := run{Status: dbos.WorkflowStatus{ID: testRun, ApplicationVersion: testVersion, Input: `{"item":"12","project":"p"}`}}
	_, bounced := bouncePlan(delayed, ItemInput{Item: testItem, Project: "other"}, otherBuild)

	for name, err := range map[string]error{
		"start":         started,
		"replace":       replaced,
		"check":         client.CheckStart(t.Context(), testItem, "other", file, modeOff(), RunOnOpen(workflow.OnOpenReplace)),
		"spawn":         spawned,
		"delayed start": bounced,
	} {
		require.ErrorIs(t, err, errProjectConflict, name)
		require.ErrorContains(t, err, "End it with beehest cancel 12 on the build that started it, then run beehest run 12 other", name)
	}

	require.ErrorIs(t, client.Cancel(testItem), errStranded, "this build does not cancel the run")

	require.NoError(t, h.client(t, testVersion).Cancel(testItem))

	_, err := here.RunFile(testItem, "other", file, modeOff())
	require.NoError(t, err)
	assert.Equal(t, runDone, stateOfRun(t, client, runID(testItem, 2)))
}

func TestHints_AForkBesideAnOpenRunOfAnotherBuildEndsThatRunOnItsBuild(t *testing.T) {
	t.Parallel()

	w := forkSeed(t)
	request := ForkRequest{Run: testRun, Step: "command:two#2"}

	waiting, err := w.client.Fork(ForkRequest{Run: testRun, Step: request.Step, Vars: map[string]any{"mode": "wait"}})
	require.NoError(t, err)
	w.recorded(t, waiting, request.Step)

	there := w.h.client(t, otherBuild)
	_, err = sqlOf(t, w.h).ExecContext(t.Context(), "UPDATE workflow_status SET application_version = ? WHERE workflow_uuid = ?", there.version, waiting)
	require.NoError(t, err)

	_, err = w.client.Fork(request)
	require.ErrorContains(t, err, "End it with beehest cancel 12 on the build that started it, then fork again")
	require.ErrorIs(t, w.client.Cancel(testItem), errStranded, "this build does not cancel the run")

	require.NoError(t, there.Cancel(testItem))

	_, err = w.client.Fork(request)
	require.NoError(t, err)
}

func TestHints_AStartAfterAFailedRunOfAnotherBuildNamesCommandsThatWork(t *testing.T) {
	t.Parallel()

	for way, follow := range map[string]func(*Client) error{
		"resume": func(client *Client) error { return client.ResumeOnThisBuild(testItem) },
		"cancel": func(client *Client) error { return client.Cancel(testItem) },
	} {
		t.Run(way, func(t *testing.T) {
			t.Parallel()

			s, h := hintItem(t, bodyFlow(`fail("boom")`), 0)
			require.NoError(t, s.engine.Shutdown(t.Context()))

			client := h.client(t, otherBuild)
			h.opts.Version = otherBuild
			_, spawned := h.engine(t).planOne(t.Context(), ItemInput{Item: "9", Project: testProject}, testItem, nil, false)
			started := client.CheckStart(t.Context(), testItem, testProject, writeFlow(t, "def main(item):\n    pass\n"), modeOff())

			for _, err := range []error{spawned, started} {
				require.ErrorIs(t, err, errRunFailed)
				require.ErrorContains(t, err, "Run beehest resume 12 --on-this-build to continue it")
				require.Equal(t, []string{"resume 12", "cancel 12"}, namedCommands(err), "%v", err)
			}

			require.ErrorIs(t, client.Resume(testItem), errStranded, "a resume with no flag is refused")
			require.NoError(t, follow(client))
		})
	}
}

func TestHints_AFailedRunThatCannotMoveIsEndedOnItsBuildBeforeTheStartOnThisOne(t *testing.T) {
	t.Parallel()

	const stored = testVersion + "+core1.agent1"

	s, h := hintItem(t, bodyFlow(`fail("boom")`), 0)
	setVersion(t, h, stored)
	require.NoError(t, s.engine.Shutdown(t.Context()))

	client := h.client(t, otherBuild)
	err := client.ResumeOnThisBuild(testItem)
	require.ErrorIs(t, err, errStranded)
	require.ErrorContains(t, err, "Finish the run on the build that started it, or end it there with beehest cancel "+testItem+" and start the item again on this one")
	require.Equal(t, []string{"cancel " + testItem, "run " + testItem}, namedCommands(err), "%v", err)

	h.opts.Version = otherBuild
	file := writeFlow(t, "def main(item):\n    pass\n")
	here := h.engine(t)

	_, err = here.RunFile(testItem, testProject, file, modeOff())
	require.ErrorIs(t, err, errRunFailed, "a start after the failed run is refused, so the cancel comes first")

	there := h.client(t, testVersion)
	there.version = stored
	require.NoError(t, there.Cancel(testItem), "the first command works on the build that started the run")
	h.tick(t)

	_, err = here.RunFile(testItem, testProject, file, modeOff())
	require.NoError(t, err, "the second command works on this build")
	assert.Equal(t, runDone, stateOfRun(t, client, runID(testItem, 2)))
}

func TestHints_AnOpenPassOfAnotherBuildNamesTheRestartOfItsRound(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	file := writeFlow(t, updateFlow)
	require.NoError(t, openPassOne(t, h, file).Shutdown(t.Context()))

	h.opts.Version = otherBuild
	client := h.client(t, otherBuild)
	pass := passID(testRoundBase, 1, 1)

	for name, refusal := range map[string]error{
		"cancel of the item": client.Cancel(testRound),
		"cancel of the pass": client.CancelRun(pass),
		"resume":             client.Resume(testRound),
	} {
		require.ErrorContains(t, refusal, "un beehest round restart "+testRoundBase+" to end it", name)
		require.NotContains(t, namedCommands(refusal), "cancel --run "+pass, name)
		require.NotContains(t, namedCommands(refusal), "resume "+testRound, name)
	}

	require.NoError(t, client.RestartRound(t.Context(), testRoundBase))

	_, err := h.engine(t).RunFile(testRound, testProject, file, modeOff())
	require.NoError(t, err)
	pollRunState(t, client, passID(testRoundBase, 1, 2), runDone)
}
