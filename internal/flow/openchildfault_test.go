package flow

import (
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/require"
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
	opened, err := r.opener.open(t.Context(), childOne)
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

		for list, want := range []string{"read workflow " + childOne, "list the runs of item 21", "read workflow " + testRun, "read workflow " + childOne, "list the runs of item 21"} {
			require.ErrorContains(t, rig.open(t, &forkFault{failList: list + 1}), want, "list %d", list+1)
		}

		require.ErrorContains(t, rig.open(t, &forkFault{set: errors.New("no stamp")}), "stamp the run "+childOne+": no stamp")

		rig.client.flow = (&forkFault{failList: 1}).over(rig.store)
		err := rig.opener.openEnded(t.Context(), []look{{ref: spawnedRun{Item: "21", Run: childOne}}})
		rig.client.flow = rig.store
		require.ErrorContains(t, err, "open the run of item 21 again: read workflow "+childOne)

		armed := &atomic.Bool{}
		armed.Store(true)

		rig.engine.ctx = &listFailsWhenArmed{Context: rig.engine.ctx, armed: armed}
		_, err = rig.engine.readAndOpen(t.Context(), rig.opener, []spawnedRun{{Item: "21", Run: childOne}})
		require.ErrorContains(t, err, "the store failed")
		_, err = rig.engine.owns(testRun, dbos.WorkflowStatus{ID: childOne})
		require.ErrorContains(t, err, "read the run "+testRun)
		armed.Store(false)
	})
}

// TestOpenChild_AChildThatIsOpenUnderTheLockIsLeft has the child start again between the look without the lock and the look under it.
func TestOpenChild_AChildThatIsOpenUnderTheLockIsLeft(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newFaultRig(t, base)
		require.NoError(t, rig.open(t, &forkFault{list: showsOpen(childOne, 4)}))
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
		require.ErrorContains(t, rig.opener.dropDead(child), childOne)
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
			"read workflow " + childOne:                       {failList: 2},
			"note the resume of run " + testRun + ": no note": {set: errors.New("no note")},
		} {
			rig.client.flow = fault.over(rig.store)
			require.ErrorContains(t, rig.client.noteResume(testRun, nil, map[string]string{"21": childOne}, true), want)
		}

		rig.client.flow = rig.store
	})
}
