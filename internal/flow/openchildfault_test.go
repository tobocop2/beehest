package flow

import (
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/workflow"
)

// faultRig is a run whose child 21 failed, and an opener for the first resume of that run. The store shows the run as open, as it is while it opens a child.
type faultRig struct {
	*staleRig

	store  dbos.Client
	opener *childOpener
}

// newFaultRig runs the flow to its failure. The opener has the files of the run, so the child needs no new pin.
func newFaultRig(t *testing.T, base *agentRig) *faultRig {
	t.Helper()

	rig := newStaleRig(t, base, openCrashFlow(), map[string]int{"21": 1, "22": 1})
	row, err := rig.client.row(testRun)
	require.NoError(t, err)

	in, err := run{Status: row}.input()
	require.NoError(t, err)

	opener := &childOpener{client: rig.client, note: resumeNote{Run: testRun, Number: 1}, files: in.Files, started: map[string]bool{childOne: true}}

	return &faultRig{staleRig: rig, store: rig.client.flow, opener: opener}
}

// showsOpen shows the run with the id as open from the list with the number from on, counted from 1.
func showsOpen(id string, from int32) func([]dbos.WorkflowStatus, error) ([]dbos.WorkflowStatus, error) {
	var lists atomic.Int32

	return func(rows []dbos.WorkflowStatus, err error) ([]dbos.WorkflowStatus, error) {
		n := lists.Add(1)
		for i := range rows {
			if rows[i].ID == testRun || (rows[i].ID == id && n >= from) {
				rows[i].Status = dbos.WorkflowStatusPending
			}
		}

		return rows, err
	}
}

// open opens the child 21 over the fault, and requires that the child stays as it ended.
func (r *faultRig) open(t *testing.T, fault *forkFault) error {
	t.Helper()

	if fault.list == nil {
		fault.list = showsOpen(testRun, 1)
	}

	r.client.flow = fault.over(r.store)
	opened, err := r.opener.open(t.Context(), childOne, time.Time{})
	r.client.flow = r.store

	require.False(t, opened)
	require.Equal(t, dbos.WorkflowStatusError, r.status(t, childOne))

	return err
}

// set writes one attribute on a run. A nil value removes it.
func (r *faultRig) set(t *testing.T, id, name string, value any) {
	t.Helper()
	require.NoError(t, dbos.SetWorkflowAttributes(r.store, id, map[string]any{name: value}, dbos.WithMergeAttributes()))
}

// TestOpenChild_AStoreThatFailsLeavesTheChildAsItEnded fails one read or write of the open at a time.
func TestOpenChild_AStoreThatFailsLeavesTheChildAsItEnded(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newFaultRig(t, base)

		for list, want := range []string{"read workflow " + childOne, "list the runs of item 21", "read the run " + testRun, "read workflow " + testRun, "read workflow " + childOne, "list the runs of item 21", "read the run " + testRun} {
			require.ErrorContains(t, rig.open(t, &forkFault{failList: list + 1}), want, "list %d", list+1)
		}

		require.ErrorContains(t, rig.open(t, &forkFault{set: errors.New("no stamp")}), "stamp the run "+childOne+": no stamp")

		rig.client.flow = (&forkFault{failList: 1}).over(rig.store)
		err := rig.opener.openEnded(t.Context(), []look{{ref: spawnedRun{Item: "21", Run: childOne}}}, time.Time{})
		rig.client.flow = rig.store
		require.ErrorContains(t, err, "open the run of item 21 again: read workflow "+childOne)

		_, err = (&Engine{ctx: &failingRead{Context: rig.engine.ctx, at: 1}, dir: rig.engine.dir}).owns(testRun, dbos.WorkflowStatus{ID: childOne})
		require.ErrorContains(t, err, "read the run "+testRun)

		for read, want := range map[int]string{1: "read the run " + testRun, 2: "read the children of " + testRun, 3: "list the runs of item 21"} {
			failing := &Engine{ctx: &failingRead{Context: rig.engine.ctx, at: read}, dir: rig.engine.dir}
			_, err := failing.planSpawn(t.Context(), ItemInput{Item: testItem, Project: testProject}, []string{"9"}, workflow.OnOpenJoin, false, spawner{run: testRun, children: rig.opener})
			require.ErrorContains(t, err, want, "read %d", read)
		}
	})
}

// TestOpenChild_AChildThatIsOpenUnderTheLockIsLeft has the child start again between the look without the lock and the look under it.
func TestOpenChild_AChildThatIsOpenUnderTheLockIsLeft(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newFaultRig(t, base)
		require.NoError(t, rig.open(t, &forkFault{list: showsOpen(childOne, 5)}))
	})
}

// TestOpenChild_ARecordThatCannotBeReadNamesTheRun has a note, a stamp, a pin, an input and a claim file that beehest did not write.
func TestOpenChild_ARecordThatCannotBeReadNamesTheRun(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newFaultRig(t, base)

		rig.set(t, testRun, resumeAttribute, "text")
		require.ErrorContains(t, rig.client.reopen(testRun), "read the note of the last resume of run "+testRun)
		rig.set(t, testRun, resumeAttribute, nil)

		rig.set(t, childOne, openedAttribute, "text")
		require.ErrorContains(t, rig.open(t, &forkFault{}), "read the stamp of run "+childOne)
		rig.set(t, childOne, openedAttribute, nil)

		rig.set(t, childOne, pinAttribute, "text")
		require.ErrorContains(t, rig.open(t, &forkFault{}), "read the pin of run "+childOne)
		rig.set(t, childOne, pinAttribute, nil)

		child, err := rig.client.row(childOne)
		require.NoError(t, err)
		_, err = rig.opener.write(child)
		require.NoError(t, err, "the stamp of an open that stopped before its rewind")

		dir := rig.client.dir
		rig.client.dir = t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(rig.client.dir, ownersDir), []byte("not a folder"), ownerMode))
		require.ErrorContains(t, rig.open(t, &forkFault{}), "read the claim of run "+childOne)
		rig.client.dir = dir

		child, err = rig.client.row(childOne)
		require.NoError(t, err)

		child.Input = "not json"
		_, err = rig.opener.write(child)
		require.ErrorContains(t, err, childOne)
	})
}

// TestNoteResume_AStoreThatFailsNamesTheRun fails one read or write of the note at a time.
func TestNoteResume_AStoreThatFailsNamesTheRun(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newFaultRig(t, base)

		for want, fault := range map[string]*forkFault{
			"read workflow " + testRun:                        {failList: 1},
			"read the run " + testRun:                         {failList: 2},
			"read the children of " + testRun:                 {failList: 3},
			"read workflow " + childOne:                       {failList: 4},
			"note the resume of run " + testRun + ": no note": {set: errors.New("no note")},
		} {
			rig.client.flow = fault.over(rig.store)
			require.ErrorContains(t, rig.client.noteResume(testRun, nil, map[string]string{"21": childOne}, true), want)
		}

		rig.client.flow = rig.store
	})
}

// TestClaimWait_OnlyAStampOfThisResumeCounts has the stamp of each resume on a child that ended, and then on a child that the store shows as open.
func TestClaimWait_OnlyAStampOfThisResumeCounts(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newFaultRig(t, base)
		child, err := rig.client.row(childOne)
		require.NoError(t, err)

		rig.set(t, testRun, resumeAttribute, resumeNote{Run: testRun, Number: 2})

		for number, want := range []string{"", "", "21"} {
			rig.set(t, childOne, openedAttribute, openedStamp{Run: testRun, Number: number, Ended: child.CompletedAt.UnixMilli()})
			require.Equal(t, want, rig.claimWait(t, dbos.WorkflowStatusPending, &forkFault{}), "the stamp of the resume %d", number)
		}

		require.Empty(t, rig.claimWait(t, dbos.WorkflowStatusError, &forkFault{}), "a run that ended")
		require.Empty(t, rig.claimWait(t, dbos.WorkflowStatusPending, &forkFault{list: showsOpen(childOne, 1)}), "a child that runs again")
	})
}

// TestClaimWait_AResumedForkNamesTheItemOfAChildOfItsSourceRun has the stamp of the resume of a fork on a child that the source run started.
func TestClaimWait_AResumedForkNamesTheItemOfAChildOfItsSourceRun(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newFaultRig(t, base)
		fork := runID(testItem, 2)

		// No engine runs this version, so the fork stays in its queue.
		_, err := dbos.ForkWorkflow[ItemResult](rig.store, dbos.ForkWorkflowInput{OriginalWorkflowID: testRun, ForkedWorkflowID: fork, ApplicationVersion: "no-build", QueueName: rootsQueueName})
		require.NoError(t, err)

		child, err := rig.client.row(childOne)
		require.NoError(t, err)
		require.Equal(t, testRun, child.ParentWorkflowID)

		rig.set(t, fork, resumeAttribute, resumeNote{Run: fork, Number: 1})
		rig.set(t, childOne, openedAttribute, openedStamp{Run: fork, Number: 1, Ended: child.CompletedAt.UnixMilli()})

		view, err := rig.client.Steps(fork)
		require.NoError(t, err)
		require.Equal(t, "21", view.ClaimWait)
	})
}

// claimWait reads the wait of the test run over the fault, with the run in the state.
func (r *faultRig) claimWait(t *testing.T, state dbos.WorkflowStatusType, fault *forkFault) string {
	t.Helper()

	var progress RunProgress

	require.NoError(t, r.addWait(t, state, fault, &progress))

	return progress.ClaimWait
}

func (r *faultRig) addWait(t *testing.T, state dbos.WorkflowStatusType, fault *forkFault, progress *RunProgress) error {
	t.Helper()

	row, err := r.client.row(testRun)
	require.NoError(t, err)

	row.Status = state

	r.client.flow = fault.over(r.store)
	err = r.client.addClaimWait(row, progress)
	r.client.flow = r.store

	return err
}

// TestClaimWait_AReadThatFailsNamesTheRun fails one read at a time, and has a note and a stamp that beehest did not write.
func TestClaimWait_AReadThatFailsNamesTheRun(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newFaultRig(t, base)
		rig.set(t, testRun, resumeAttribute, resumeNote{Run: testRun, Number: 1})

		for list, want := range []string{"read the run " + testRun, "read the children of " + testRun} {
			require.ErrorContains(t, rig.addWait(t, dbos.WorkflowStatusPending, &forkFault{failList: list + 1}, &RunProgress{}), want)
		}

		rig.set(t, childOne, openedAttribute, "text")
		require.ErrorContains(t, rig.addWait(t, dbos.WorkflowStatusPending, &forkFault{}, &RunProgress{}), "read the stamp of run "+childOne)

		rig.set(t, testRun, resumeAttribute, "text")
		require.ErrorContains(t, rig.addWait(t, dbos.WorkflowStatusPending, &forkFault{}, &RunProgress{}), "read the note of the last resume of run "+testRun)
	})
}
