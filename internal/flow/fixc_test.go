package flow

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/pprof"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testRun    = "item-12-r1"
	testSecret = "sk-ant-abcdefgh12345678"
	hungLimit  = 3 * time.Second
	tickLimit  = 2 * time.Second
)

// engineOn builds and launches an engine over the harness with the given deps. The cleanup shuts it down.
func engineOn(t *testing.T, harness *harness, deps Deps) *Engine {
	t.Helper()

	engine, err := NewEngine(t.Context(), harness.opts, deps)
	require.NoError(t, err)
	require.NoError(t, engine.Launch())
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })

	return engine
}

func TestResume_ARunThatFailedAtTheClaimStepTakesOneClaim(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.life.failing["claim"] = true
	engine := harness.engine(t)
	client := harness.client(t, testVersion)

	_, err := engine.Run(testItem, testProject)
	require.Error(t, err)

	harness.life.mu.Lock()
	harness.life.failing["claim"] = false
	harness.life.mu.Unlock()

	// The run is held at its claim step, so the count is read while the resumed run has not yet replayed the step.
	atClaim := make(chan struct{})
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)

	reached := sync.OnceFunc(func() { close(atClaim) })

	harness.life.onClaim = func() {
		reached()

		hang(release)
	}

	handle := resumeRun(t, engine, client)

	receive(t, atClaim)

	assert.Equal(t, 1, countOf(harness.life.seen(), "claim"), "the resume takes no claim: the claim step of the run runs again")
	unblock()

	_, err = resultOfHandle(t, engine.ctx, handle)
	require.NoError(t, err)

	assert.Equal(t, 2, countOf(harness.life.seen(), "claim"), "the claim step ran once on the resume")
	assert.Equal(t, []string{"owner-12#2"}, harness.life.releasedBy(), "the one claim is released")
}

func TestClient_DropClaimGivesNothingBackWhenResumeTookNoClaim(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	client := harness.client(t, testVersion)

	require.NoError(t, client.dropClaim(t.Context(), testProject, testItem, "run-12", ""))
	assert.Empty(t, harness.life.releasedBy())
}

func TestClient_DropClaimRemovesTheTokenResumeSavedSoNoPhaseWaitsForAReopenThatFailed(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	client := harness.client(t, testVersion)

	require.NoError(t, saveOwner(client.dir, "run-12", "owner-12"))
	require.NoError(t, client.dropClaim(t.Context(), testProject, testItem, "run-12", "owner-12"))

	saved, err := savedOwner(client.dir, "run-12")
	require.NoError(t, err)
	assert.Empty(t, saved)
	assert.Equal(t, []string{"owner-12"}, harness.life.releasedBy())
}

func TestSavedOwnerAge_ReportsAStateFolderItCannotRead(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ownersDir), []byte("not a folder"), ownerMode))

	_, found, err := savedOwnerAge(dir, "run-12")

	require.ErrorContains(t, err, "read the claim of run run-12")
	assert.False(t, found)
}

func TestClient_DropClaimStopsWaitingForATrackerThatHangs(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.life.hang = true

	client, err := OpenClient(t.Context(), harness.opts, ReleaseDeps{Lifecycle: harness.life, Trees: harness.trees, Clock: clock{Release: 50 * time.Millisecond}})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.Close()) })

	done := make(chan error, 1)

	go func() { done <- client.dropClaim(t.Context(), testProject, testItem, "run-12", "owner-12") }()

	require.ErrorContains(t, receive(t, done), "deadline exceeded")
}

func TestFinish_TheTokenFileEndsWithTheRun(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.agents.err = errFake
	engine := harness.engine(t)
	client := harness.client(t, testVersion)

	_, err := engine.Run(testItem, testProject)
	require.Error(t, err)

	harness.agents.mu.Lock()
	harness.agents.err = nil
	harness.agents.mu.Unlock()

	// The renewal of the fresh claim hangs, so the resumed run is held while the token file is read.
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	harness.beats.hook(func() { receive(t, release) })

	handle := resumeRun(t, engine, client)
	require.FileExists(t, ownerPath(harness.opts.StateDir, testRun), "the resume saves the token")
	unblock()

	_, err = resultOfHandle(t, engine.ctx, handle)
	require.NoError(t, err)

	assert.NoFileExists(t, ownerPath(harness.opts.StateDir, testRun), "the release ends the token file")
}

// finishedBeforeNow is the fact that the run finished before the clock of now, so a retention of one nanosecond finds it old.
func finishedBeforeNow(client *Client) waiting[struct{}] {
	return waiting[struct{}]{what: "the finished run to be older than the clock", read: func() (struct{}, bool, error) {
		rows, err := dbos.ListWorkflows(client.flow, dbos.WithFilterWorkflowIDs(testRun), dbos.WithFilterCompletedBefore(time.Now().Add(-time.Nanosecond)))

		return struct{}{}, len(rows) == 1, err
	}}
}

func TestLaunch_DeletesTheTokenFileOfAFinishedRunWithTheRun(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)

	first, err := NewEngine(t.Context(), harness.opts, harness.deps())
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	_, err = first.Run(testItem, testProject)
	require.NoError(t, err)
	require.NoError(t, first.Shutdown(t.Context()))
	require.NoError(t, saveOwner(harness.opts.StateDir, testRun, "owner-12#2"))
	waitOn(t, finishedBeforeNow(harness.client(t, testVersion)))

	deps := harness.deps()
	deps.Clock.Retain = time.Nanosecond
	engineOn(t, harness, deps)

	assert.NoFileExists(t, ownerPath(harness.opts.StateDir, testRun), "a new run with this id must not read the old token")
}

func TestLaunch_AReusedRunIdTakesItsOwnClaim(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.agents.err = errFake

	first, err := NewEngine(t.Context(), harness.opts, harness.deps())
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	client := harness.client(t, testVersion)
	_, err = first.Run(testItem, testProject)
	require.Error(t, err)

	harness.agents.mu.Lock()
	harness.agents.err = nil
	harness.agents.mu.Unlock()

	_, err = resumeAndJoin(t, first, client)
	require.NoError(t, err)
	require.NoError(t, first.Shutdown(t.Context()))
	waitOn(t, finishedBeforeNow(client))

	deps := harness.deps()
	deps.Clock.Retain = time.Nanosecond
	second := engineOn(t, harness, deps)

	_, err = second.Run(testItem, testProject)
	require.NoError(t, err)

	released := harness.life.releasedBy()
	assert.Equal(t, "owner-12#3", released[len(released)-1], "the new run releases its own claim")
}

// cancelAndStop runs an item, cancels it and stops the engine before its tick gives the item back. The cancel mark stays.
func cancelAndStop(t *testing.T, harness *harness, item string) {
	t.Helper()

	harness.agents.gate = make(chan struct{})

	engine, err := NewEngine(t.Context(), harness.opts, harness.deps())
	require.NoError(t, err)
	require.NoError(t, engine.Launch())

	client := harness.client(t, testVersion)
	_ = runInBackground(engine, item)
	waitOn(t, condition(func() bool { return harness.agents.running() == 1 }))

	require.NoError(t, client.Cancel(item))
	require.True(t, markedOn(t, client.flow, runID(item, 1)), "the cancel leaves a mark for the release")

	shutdownOpeningGate(t, engine, harness.agents.gate)
}

func TestLaunch_GivesBackARunThatWasCancelledWhileAnEngineStopped(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	cancelAndStop(t, harness, testItem)
	require.Empty(t, harness.life.releasedBy(), "the engine stopped before its tick")

	engine := harness.engine(t)

	waitOn(t, condition(func() bool { return len(harness.life.releasedBy()) == 1 }))
	waitOn(t, condition(func() bool { return !markedOn(t, engine.ctx, testRun) }))
	assert.Equal(t, []string{"owner-12"}, harness.life.releasedBy())
}

func TestSweepCancels_DropsTheMarkOfAnOpenRunThatIsNotCanceled(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine := harness.engine(t)

	harness.agents.gate = make(chan struct{})

	done := runInBackground(engine, testItem)
	t.Cleanup(func() {
		close(harness.agents.gate)
		receive(t, done)
	})

	waitOn(t, condition(func() bool { return harness.agents.running() == 1 }))

	require.NoError(t, markCancel(engine.ctx, testRun, itemMark()))

	engine.sweepCancels()

	assert.False(t, markedOn(t, engine.ctx, testRun))
	assert.Empty(t, harness.life.releasedBy(), "a run that is not canceled gives nothing back")
	assert.Equal(t, 1, harness.agents.running(), "the run stays open")
}

func TestSweepCancels_GoesOnWhenAMarkCannotBeRead(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine := harness.engine(t)

	harness.agents.gate = make(chan struct{})

	done := runInBackground(engine, testItem)
	t.Cleanup(func() {
		close(harness.agents.gate)
		receive(t, done)
	})

	waitOn(t, condition(func() bool { return harness.agents.running() == 1 }))

	require.NoError(t, dbos.SetWorkflowAttributes(engine.ctx, testRun, map[string]any{cancelAttribute: "not a mark"}, dbos.WithMergeAttributes()))

	engine.sweepCancels()

	assert.Empty(t, harness.life.releasedBy())

	_, _, err := readCancel(engine.store(), testRun)
	require.ErrorContains(t, err, "read the cancel mark of run "+testRun)
}

func TestPendingCancels_ReportsAStoreThatCannotBeRead(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine, err := NewEngine(t.Context(), harness.opts, harness.deps())
	require.NoError(t, err)
	require.NoError(t, engine.Shutdown(t.Context()))

	_, err = engine.pendingCancels(dbos.WorkflowStatusCancelled)

	require.ErrorContains(t, err, "read the cancel marks")
}

func TestLaunch_AnUnreadableMarkDoesNotStopTheSweepOfOtherRuns(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	cancelAndStop(t, harness, "13")

	client := harness.client(t, testVersion)
	require.NoError(t, dbos.SetWorkflowAttributes(client.flow, runID("13", 1), map[string]any{cancelAttribute: "not a mark"}, dbos.WithMergeAttributes()))

	cancelAndStop(t, harness, testItem)

	engine := harness.engine(t)

	waitOn(t, condition(func() bool { return len(harness.life.releasedBy()) == 1 }))
	waitOn(t, condition(func() bool { return !markedOn(t, engine.ctx, testRun) }))

	_, _, err := readCancel(engine.store(), runID("13", 1))
	require.Error(t, err, "the unreadable mark stays for the owner to see")
}

func TestMarksOf_LogsAndSkipsAMarkThatCannotBeRead(t *testing.T) {
	t.Parallel()

	rows := []dbos.WorkflowStatus{
		{ID: testRun, Attributes: map[string]any{cancelAttribute: itemMark()}},
		{ID: "aaa-corrupt", Attributes: map[string]any{cancelAttribute: "not a mark"}},
		{ID: "bbb-cleared", Attributes: map[string]any{cancelAttribute: nil}},
		{ID: "ccc-none"},
	}

	var out bytes.Buffer

	marks := marksOf(rows, newLogger(&out, runRedactor(nil)))

	assert.Equal(t, map[string]cancelMark{testRun: itemMark()}, marks, "a cleared mark and a run with no mark read as no mark")
	assert.Contains(t, out.String(), "aaa-corrupt")
}

func TestSweepCancels_DropsTheMarkOfARunWhenTheItemHasANewerRun(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	cancelAndStop(t, harness, testItem)

	engine := harness.engine(t)
	waitOn(t, condition(func() bool { return len(harness.life.releasedBy()) == 1 }))

	harness.agents.gate = make(chan struct{})

	done := runInBackground(engine, testItem)
	t.Cleanup(func() {
		close(harness.agents.gate)
		receive(t, done)
	})

	waitOn(t, condition(func() bool { return harness.agents.running() == 1 }))

	require.NoError(t, markCancel(engine.ctx, testRun, itemMark()))

	engine.sweepCancels()

	assert.False(t, markedOn(t, engine.ctx, testRun))
	assert.Equal(t, []string{"owner-12"}, harness.life.releasedBy(), "the sweep gives nothing back for the older run")
	assert.Equal(t, 1, harness.agents.running(), "the agents of the newer run keep running")
}

func TestSweepCancels_AllTheMarkersShareOneReleaseTimeout(t *testing.T) {
	t.Parallel()

	// The limit is the input of the sweep: the hung releases of the test end when it runs out.
	const limit = 2 * time.Second

	harness := newHarness(t)
	items := []string{"12", "13", "14"}

	// Each start sweeps the marker of the item before, and the sweep gives it back. The test writes all the markers again below.
	for _, item := range items {
		cancelAndStop(t, harness, item)
	}

	deps := harness.deps()
	deps.Clock.Release = limit
	engine := engineOn(t, harness, deps)

	waitOn(t, condition(func() bool { return len(harness.life.releasedBy()) == len(items) }))

	for _, item := range items {
		require.NoError(t, markCancel(engine.ctx, runID(item, 1), cancelMark{ItemInput: ItemInput{Item: item, Project: testProject}}))
	}

	harness.life.mu.Lock()
	harness.life.hang = true
	harness.life.mu.Unlock()

	before := len(harness.life.releaseDeadlines())

	engine.sweepCancels()

	sweep := harness.life.releaseDeadlines()[before:]

	require.Len(t, sweep, len(items), "the sweep gives each marker back")

	for _, deadline := range sweep {
		assert.True(t, deadline.Equal(sweep[0]), "one hung tracker delays the start once, not once for each marker: the releases share one deadline")
	}
}

func TestForgetDeleted_KeepsTheFilesOfRunsThatCouldNotBeDeleted(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	engine := &Engine{dir: dir, logger: newLogger(&bytes.Buffer{}, runRedactor(nil))}
	require.NoError(t, saveOwner(dir, testRun, "owner-12"))

	failure := errors.New("the store refused")

	require.ErrorIs(t, engine.forgetDeleted([]string{testRun}, failure), failure)
	assert.FileExists(t, ownerPath(dir, testRun), "the run is still in the store, so its token file stays")

	require.NoError(t, engine.forgetDeleted([]string{testRun}, nil))
	assert.NoFileExists(t, ownerPath(dir, testRun))
}

func TestMarkCancel_ReportsARunThatTheStoreDoesNotHold(t *testing.T) {
	t.Parallel()

	engine := newHarness(t).engine(t)

	require.ErrorContains(t, markCancel(engine.ctx, "item-99-r1", cancelMark{}), "mark the cancel of run item-99-r1")
	require.ErrorContains(t, clearCancel(engine.ctx, "item-99-r1"), "clear the cancel mark of run item-99-r1")

	_, set, err := readCancel(engine.store(), "item-99-r1")
	require.NoError(t, err)
	assert.False(t, set, "a run that the store does not hold has no mark")
}

func TestReadCancel_ReportsAStoreThatCannotBeRead(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine, err := NewEngine(t.Context(), harness.opts, harness.deps())
	require.NoError(t, err)
	require.NoError(t, engine.Shutdown(t.Context()))

	_, _, err = readCancel(engine.store(), testRun)

	require.ErrorContains(t, err, "read run "+testRun)
}

func TestMarkRunCancel_ATokenFileThatCannotBeReadStopsTheMarker(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine := harness.engine(t)
	startOpenRun(t, harness, engine, testItem, testProject)
	require.NoError(t, os.RemoveAll(ownerPath(engine.dir, testRun)))
	require.NoError(t, os.MkdirAll(ownerPath(engine.dir, testRun), ownersMode))

	_, err := markRunCancel(engine.ctx, engine.dir, testRun, ItemInput{Item: testItem, Project: testProject})

	require.ErrorContains(t, err, "read the claim of run "+testRun)
	assert.False(t, markedOn(t, engine.ctx, testRun), "no mark is set")
}

func TestSaveOwner_ReportsAStateFolderThatCannotHoldTheOwnersLock(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "missing")

	require.ErrorContains(t, saveOwner(dir, testRun, testOwner), "lock "+ownersLockName)
}

func TestCancel_RefusesToCancelWhenItCannotSetTheMark(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.agents.gate = make(chan struct{})
	engine := harness.engine(t)
	client := harness.client(t, testVersion)

	done := runInBackground(engine, testItem)
	waitOn(t, waiting[struct{}]{what: "the agents of the run to start", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) { return struct{}{}, harness.agents.running() == 1, nil }})
	refuseAttributes(t, harness, refuseSetting)

	require.ErrorContains(t, client.Cancel(testItem), "mark the cancel")

	rows, err := client.Status()
	require.NoError(t, err)
	assert.Equal(t, runRunning, rows[0].State, "a cancel that left no mark does not cancel")

	close(harness.agents.gate)
	receive(t, done)
}

func TestSweepCancels_LeavesTheMarkWhenTheStoreCannotBeRead(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	cancelAndStop(t, harness, testItem)

	engine, err := NewEngine(t.Context(), harness.opts, harness.deps())
	require.NoError(t, err)
	require.NoError(t, engine.Shutdown(t.Context()))

	engine.sweepCancels()

	assert.True(t, markedOn(t, harness.client(t, testVersion).flow, testRun))
	assert.Empty(t, harness.life.releasedBy())
}

func TestForget_LogsAFileThatCannotBeRemoved(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(ownerPath(dir, testRun), "inner"), ownersMode))

	var out bytes.Buffer

	engine := &Engine{dir: dir, logger: newLogger(&out, runRedactor(nil))}
	engine.forget(testRun)

	assert.Contains(t, out.String(), "cannot remove the files of a finished run")
}

func TestTick_AHungReleaseDelaysNeitherTheTickNorTheShutdown(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.agents.gate = make(chan struct{})
	harness.life.hang = true
	deps := harness.deps()
	deps.Clock.Release = hungLimit
	engine := engineOn(t, harness, deps)
	client := harness.client(t, testVersion)

	_ = runInBackground(engine, testItem)
	waitOn(t, waiting[struct{}]{what: "the agents of the run to start", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) { return struct{}{}, harness.agents.running() == 1, nil }})
	require.NoError(t, client.Cancel(testItem))

	ticked := make(chan struct{})

	go func() {
		harness.tick(t)
		close(ticked)
	}()

	receive(t, ticked)
	waitOn(t, condition(func() bool { return harness.life.expiries() == 1 }))
}

func TestRun_AReleaseThatHangsEndsTheRunWithAnError(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.life.hang = true
	deps := harness.deps()
	deps.Clock.Release = 100 * time.Millisecond
	engine := engineOn(t, harness, deps)

	done := runInBackground(engine, testItem)

	require.ErrorContains(t, receive(t, done).err, "deadline exceeded")
}

func TestShutdown_ASecondCallReturnsTheFirstResult(t *testing.T) {
	t.Parallel()

	engine := newHarness(t).engine(t)

	require.NoError(t, engine.Shutdown(t.Context()))
	require.NoError(t, engine.Shutdown(t.Context()))
}

func TestRegistered_AFailedRegistrationShutsTheEngineDown(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine, err := NewEngine(t.Context(), harness.opts, harness.deps())
	require.NoError(t, err)

	got, err := engine.registered(t.Context(), errFake)

	require.ErrorIs(t, err, errFake)
	assert.Nil(t, got)

	again, err := NewEngine(t.Context(), harness.opts, harness.deps())
	require.NoError(t, err, "the folder lock is free again")
	require.NoError(t, again.Shutdown(t.Context()))
}

func TestScrub_AStepErrorHoldsNoSecretInTheLogTheStoreOrTheRunError(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.life.failing["claim"] = true
	harness.life.failErr = errors.New("the tracker refused " + testSecret)
	engine := harness.engine(t)

	_, err := engine.Run(testItem, testProject)
	require.ErrorContains(t, err, "[redacted]")
	assert.NotContains(t, err.Error(), testSecret)

	steps, err := dbos.GetWorkflowSteps(engine.ctx, testRun)
	require.NoError(t, err)

	var texts []string

	for _, step := range steps {
		if step.Error != nil {
			texts = append(texts, step.Error.Error())
		}
	}

	stored := strings.Join(texts, "\n")

	assert.Contains(t, stored, "[redacted]")
	assert.NotContains(t, stored, testSecret, "DBOS stores the text of the step error")

	rows, err := dbos.ListWorkflows(engine.ctx, dbos.WithFilterWorkflowIDs(testRun))
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.NotContains(t, fmt.Sprint(rows[0].Error), testSecret)

	log, err := os.ReadFile(filepath.Join(harness.opts.StateDir, logFileName))
	require.NoError(t, err)
	assert.NotContains(t, string(log), testSecret)
}

func TestScrub_KeepsTheCauseOfAChangedError(t *testing.T) {
	t.Parallel()

	engine := newHarness(t).engine(t)

	changed := engine.scrub(fmt.Errorf("refused %s: %w", testSecret, errFake))

	require.ErrorIs(t, changed, errFake)
	assert.NotContains(t, changed.Error(), testSecret)
	require.NoError(t, engine.scrub(nil))
	require.ErrorIs(t, engine.scrub(errFake), errFake)
}

func TestMarkRunCancel_TheMarkWaitsForAProcessThatHoldsTheOwnersLock(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine := harness.engine(t)
	startOpenRun(t, harness, engine, testItem, testProject)
	require.NoError(t, saveOwner(engine.dir, testRun, "owner-2"))

	// The test plays an earlier give-back: it holds the owners lock between its compare and its clear of the mark.
	held := lockFile(engine.dir, ownersLockName)
	require.NoError(t, held.Lock())

	done := make(chan error, 1)

	go func() {
		_, err := markRunCancel(engine.ctx, engine.dir, testRun, ItemInput{Item: testItem, Project: testProject})
		done <- err
	}()

	soon(t, func() bool { return isClosedErr(done) || waitsForOwnersLock(t.Name(), "markRunCancel") }, "the cancel waits for the owners lock or sets its mark")
	require.False(t, isClosedErr(done), "the cancel set its mark while an earlier give-back held the owners lock")

	require.NoError(t, clearCancel(engine.ctx, testRun), "the earlier give-back clears the mark it compared")
	require.NoError(t, held.Unlock())
	require.NoError(t, receive(t, done))

	mark, set := markOn(t, engine.ctx, testRun)
	require.True(t, set, "the earlier give-back cleared the mark that the cancel of the resumed run set")
	assert.Equal(t, "owner-2", mark.Owner)
}

// isClosedErr reports whether done holds a result. It keeps the result for the next receive.
func isClosedErr(done chan error) bool {
	select {
	case err := <-done:
		done <- err

		return true
	default:
		return false
	}
}

// waitsForOwnersLock reports whether a goroutine that the function creator started waits in the lock of a file inside the function caller.
func waitsForOwnersLock(creator, caller string) bool {
	for _, stack := range strings.Split(string(goroutineStacks()), "\n\n") {
		if strings.Contains(stack, "/internal/flow."+creator+" in goroutine") && strings.Contains(stack, caller) && strings.Contains(stack, "(*Flock).Lock") {
			return true
		}
	}

	return false
}

// goroutineStacks returns the stack of every goroutine of the process, in the format of runtime.Stack, with no size limit.
func goroutineStacks() []byte {
	var dump bytes.Buffer

	_ = pprof.Lookup("goroutine").WriteTo(&dump, 2) //nolint:errcheck // a write to a bytes.Buffer cannot fail

	return dump.Bytes()
}

// parkedForStackDump holds a goroutine in a stack of depth+1 frames that the dump of goroutineStacks must show. It calls parked when it holds.
func parkedForStackDump(depth int, parked func(), release <-chan struct{}) {
	if depth > 0 {
		parkedForStackDump(depth-1, parked, release)

		return
	}

	parked()
	<-release
}

func TestGoroutineStacks_ADumpOfManyGoroutinesIsWhole(t *testing.T) {
	t.Parallel()

	const (
		goroutines = 150
		depth      = 60
	)

	release := make(chan struct{})

	var holding sync.WaitGroup

	for range goroutines {
		holding.Add(1)

		go parkedForStackDump(depth, holding.Done, release)
	}

	holding.Wait()

	defer close(release)

	dump := goroutineStacks()

	assert.Greater(t, len(dump), 1<<20, "the dump is larger than the 1 MiB buffer that a fixed-size dump cut")
	assert.Equal(t, goroutines*(depth+1), bytes.Count(dump, []byte("flow.parkedForStackDump(")), "a cut dump misses the stacks past its end")
}
