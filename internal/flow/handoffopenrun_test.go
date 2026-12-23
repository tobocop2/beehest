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
)

// These tests move an open run of the example from the library files before the change onto the files as they are now. alpha.11 and the batch base before the change hold the same two files.
// The library is part of the binary, so the example loads copies of the two files from its own folder, and the test swaps the copies.

// lastLaneResume is the line of review_fix.star that resumes the session of the last lane, and startResume is the line that it replaced.
const (
	lastLaneResume = `resume = lane.session if goes_on else "",`
	startResume    = `resume = loop.impl.session if goes_on else "",`
)

// installHandoffLibrary writes handoff.star and review_fix.star into the folder of the workflow file: the texts before the change, or the texts as they are now.
func installHandoffLibrary(t *testing.T, folder string, before bool) {
	t.Helper()

	library := filepath.Join("..", "workflow", "lib")
	handoff, loop := filepath.Join(library, "handoff.star"), string(mustRead(t, filepath.Join(library, "review_fix.star")))

	if before {
		handoff = filepath.Join("testdata", "handoff_before_resumed.star")

		require.Equal(t, 1, strings.Count(loop, lastLaneResume))
		loop = strings.Replace(loop, lastLaneResume, startResume, 1)
	}

	require.NoError(t, os.WriteFile(filepath.Join(folder, "handoff.star"), mustRead(t, handoff), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(folder, "review_fix.star"), []byte(loop), 0o600))
}

// loadHandoffLibrary makes the workflow file load the two library files from its own folder.
func loadHandoffLibrary(t *testing.T, file string) {
	t.Helper()

	text := string(mustRead(t, file))

	for _, name := range []string{"handoff.star", "review_fix.star"} {
		require.Contains(t, text, `"@beehest//`+name+`"`)
		text = strings.ReplaceAll(text, `"@beehest//`+name+`"`, `"//`+name+`"`)
	}

	require.NoError(t, os.WriteFile(file, []byte(text), 0o600))
}

// openHandoffRun runs the example with the library files before the change and stops the engine while the agent call hold runs, or while the item is on hold when hold is empty.
// It returns the rig, the sessions and the writer of the open run.
func openHandoffRun(t *testing.T, hold string, grow func(call string) int) (*agentRig, *growingSessions, *fakeWriter) {
	t.Helper()

	rig, file := exampleRig(t, changesThrough(fourFixReviews))
	writer := newFakeWriter()
	rig.h.writer = writer
	sessions := growSessions(rig, grow)

	loadHandoffLibrary(t, file)
	installHandoffLibrary(t, filepath.Dir(file), true)

	stopCtx, stop := context.WithCancel(t.Context())
	defer stop()

	inner, reached := rig.h.agents.result, make(chan struct{})
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		if withoutStepNumber(request.Call) == hold {
			close(reached)
			<-stopCtx.Done()

			return agent.Result{Outcome: agent.OutcomeCancelled}
		}

		return inner(request)
	}

	first, err := NewEngine(stopCtx, rig.h.opts, rig.h.deps())
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	go func() { _, _ = runPipeline(first, file) }() //nolint:errcheck // the stop of the engine ends the run, and the test reads the store

	if hold == "" {
		waitOn(t, conditionOf(runOfEngine(t, first), func() bool { return writer.statusOf(testItem) == "hold" }))
	} else {
		receive(t, reached)
	}

	stop()
	require.NoError(t, first.Shutdown(t.Context()))
	expireLease(rig.h)

	rig.h.agents.result = inner
	installHandoffLibrary(t, filepath.Dir(file), false)

	return rig, sessions, writer
}

// endOpenRun adopts the files as they are now, answers a hold if there is one, and returns the ended run and the names of its steps.
func endOpenRun(t *testing.T, rig *agentRig) (run, []string) {
	t.Helper()

	client := rig.h.client(t, testVersion)
	require.NoError(t, client.ResumeOnThisFile(testItem))

	engine := rig.h.engine(t)

	waitOn(t, conditionOf(runOfEngine(t, engine), func() bool {
		_ = client.Reply(testItem, Reply{Text: handoffFinish}) //nolint:errcheck // a run that holds nothing takes no answer

		last, found, err := latestRun(engine.store(), testItem)

		return err == nil && found && last.terminal()
	}))

	last, found, err := latestRun(engine.store(), testItem)
	require.NoError(t, err)
	require.True(t, found)

	names, err := client.stepNames(testRun)
	require.NoError(t, err)

	return last, names
}

// The open run is in its second fix, after the first fix was handed off. The call that ran at the stop starts again as it was recorded, in the full session, and that stop takes the new count.
// Each fix after it goes on in the session of its replacement, and the item ends with no hold.
func TestHandoffOpenRun_ARunAfterAHandOffGoesOnInTheSessionOfTheReplacement(t *testing.T) {
	t.Parallel()

	rig, sessions, writer := openHandoffRun(t, "agent:fix-scoped-3", growth(150, 30))

	last, names := endOpenRun(t, rig)

	require.NoError(t, last.Status.Error)
	assert.Empty(t, writer.notes, "no hold")
	assert.NotContains(t, names, "DBOS.patch-handoff-resumed-1", "the run is past the first stop, so it keeps the count that it had")

	assert.Contains(t, names, "DBOS.patch-handoff-resumed-2")

	fixes := sessions.fixes()
	require.Len(t, fixes, 6, "the first fix and the second fix with a replacement each, and two more fixes")
	assert.True(t, fixes[0].capped)
	assert.True(t, fixes[2].capped, "the call in flight is recorded with the full session")

	for _, fix := range fixes[4:] {
		assert.Equal(t, fixes[3].session, fix.session, "%s goes on in the session of the replacement", fix.call)
	}
}

// The open run has not reached a stop yet, so it takes the new count: four stops of resumed sessions hold nothing.
func TestHandoffOpenRun_ARunBeforeItsFirstStopTakesTheNewCount(t *testing.T) {
	t.Parallel()

	rig, _, writer := openHandoffRun(t, "agent:fix-scoped-2", growth(150, 90))

	last, names := endOpenRun(t, rig)

	require.NoError(t, last.Status.Error)
	assert.Empty(t, writer.notes, "no hold")
	assert.Contains(t, names, "DBOS.patch-handoff-resumed-4", "each of the four stops took the new count")
}

// The open run is in the note step of its first stop, so what follows the stop is on record. The replay meets no other step, and the stops after it take the new count.
func TestHandoffOpenRun_ARunInsideAHandOffReplaysWithNoUnexpectedStep(t *testing.T) {
	t.Parallel()

	rig, _, writer := openHandoffRun(t, "agent:fix-scoped-2-1", growth(150, 90))

	last, names := endOpenRun(t, rig)

	require.NoError(t, last.Status.Error)
	assert.Empty(t, writer.notes, "no hold")
	assert.NotContains(t, names, "DBOS.patch-handoff-resumed-1")
	assert.Contains(t, names, "DBOS.patch-handoff-resumed-2")
	assert.Contains(t, names, "DBOS.patch-handoff-resumed-4")
}

// The open run waits at a hold of the old count. The hold is on record, so the run keeps its question, and the answer ends the item as before.
func TestHandoffOpenRun_ARunThatWaitsAtAHoldKeepsItsQuestion(t *testing.T) {
	t.Parallel()

	rig, _, writer := openHandoffRun(t, "", growth(150, 90))

	last, names := endOpenRun(t, rig)

	require.ErrorContains(t, last.Status.Error, "REFUSE: the fix step stopped at the context cap")
	assert.Len(t, writer.notes, 1, "the question is asked once")
	assert.NotContains(t, strings.Join(names, " "), "DBOS.patch-handoff-resumed", "each stop is on record")
}
