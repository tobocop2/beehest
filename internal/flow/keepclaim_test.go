package flow

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestResumeClaim_AMoveThatCannotReopenAJobGivesTheClaimBack refuses the read of the jobs of a failed run. A move that went on would open the run again with a job that is still canceled.
func TestResumeClaim_AMoveThatCannotReopenAJobGivesTheClaimBack(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.agents.err = errFake
	engine, client := h.engine(t), h.client(t, testVersion)

	_, err := engine.Run(testItem, testProject)
	require.ErrorContains(t, err, errFake.Error())

	last := run{Status: storedRun(t, client, testRun)}
	client.flow = &refusedReads{Client: client.flow, in: "reopenCanceledPhases"}

	require.ErrorIs(t, client.reopenHeld(testItem, last), errSpy)
	assert.Equal(t, dbos.WorkflowStatusError, storedRun(t, client, testRun).Status, "the run stays as it ended")
	assert.Equal(t, []string{"owner-12", "owner-12#2"}, h.life.releasedBy())
}

// TestResumeClaim_AResumeOfAnOldReadTakesNoClaimAndLeavesTheSavedToken resumes a run that ended again since the resume read it. The saved token belongs to the later resume.
func TestResumeClaim_AResumeOfAnOldReadTakesNoClaimAndLeavesTheSavedToken(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.agents.err = errFake
	engine, client := h.engine(t), h.client(t, testVersion)

	_, err := engine.Run(testItem, testProject)
	require.ErrorContains(t, err, errFake.Error())
	require.NoError(t, saveOwner(client.dir, testRun, "later"))

	old, calls := storedRun(t, client, testRun), h.life.seen()
	old.CompletedAt = old.CompletedAt.Add(-time.Second)

	require.ErrorIs(t, client.reopenHeld(testItem, run{Status: old}), ErrWrongState)
	assert.Equal(t, calls, h.life.seen(), "no take and no release")

	saved, err := savedOwner(client.dir, testRun)
	require.NoError(t, err)
	assert.Equal(t, "later", saved)
}

func TestResumeKey_ACancelIDThatCannotBeReadIsAnError(t *testing.T) {
	t.Parallel()

	row := dbos.WorkflowStatus{ID: testRun, Attributes: map[string]any{cancelIDAttribute: 1}}
	_, err := ItemInput{ClaimKey: "key"}.resumeKey(row, t.TempDir())
	require.ErrorContains(t, err, "read the id of the last cancel of run "+testRun)
}

// TestResumeKey_EachPartOfTheRunMakesAnotherKey changes one part at a time. Two resumes with one key get one token, and the late give-back of the first one then frees the claim of the second.
func TestResumeKey_EachPartOfTheRunMakesAnotherKey(t *testing.T) {
	t.Parallel()

	dir, end := t.TempDir(), time.UnixMilli(1_700_000_000_000)
	in, row := ItemInput{ClaimKey: "key"}, dbos.WorkflowStatus{ID: testRun, CompletedAt: end}

	keyOf := func(in ItemInput, row dbos.WorkflowStatus, dir string) string {
		key, err := in.resumeKey(row, dir)
		require.NoError(t, err)

		return key
	}

	same := keyOf(in, row, dir)
	assert.Equal(t, same, keyOf(in, row, dir), "a resume that is run again finds its own claim")
	assert.NotEqual(t, same, keyOf(ItemInput{ClaimKey: "other"}, row, dir), "another claim key")
	assert.NotEqual(t, same, keyOf(in, dbos.WorkflowStatus{ID: testRun, CompletedAt: end.Add(time.Millisecond)}, dir), "a run that ended again")
	assert.NotEqual(t, same, keyOf(in, dbos.WorkflowStatus{ID: "item-12-r2", CompletedAt: end}, dir), "another run")
	assert.NotEqual(t, same, keyOf(in, row, t.TempDir()), "another state folder")
	assert.NotEqual(t, same, keyOf(in, dbos.WorkflowStatus{ID: testRun, CompletedAt: end, Attributes: map[string]any{cancelIDAttribute: "one"}}, dir), "a run that was canceled since")
}

func TestKeepClaim_ARenewalThatFailsIsSaidInTheLogAndTriedAgain(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	client, said := h.client(t, testVersion), &lineLog{}
	client.logger = slog.New(slog.NewTextHandler(said, nil))
	client.give.Clock.Poll = time.Millisecond
	h.beats.failFor, h.beats.err = "owner", errFake

	stop := client.keepClaim(t.Context(), testProject, testRun, "owner")
	waitOn(t, condition(func() bool {
		return strings.Count(said.String(), "cannot renew the claim of a run that is being resumed") > 1
	}))
	stop()
}

// TestKeepClaim_AClientWithNoBeatsRenewsNothing ends with a crash of the process when a renewal starts, because the client has nothing to renew with.
func TestKeepClaim_AClientWithNoBeatsRenewsNothing(t *testing.T) {
	t.Parallel()

	client := newHarness(t).client(t, testVersion)
	client.give.Clock.Poll = time.Millisecond
	client.give.Beats = nil

	stop := client.keepClaim(t.Context(), testProject, testRun, "owner")

	time.Sleep(20 * time.Millisecond) // a renewal that started would come in this time
	stop()
}
