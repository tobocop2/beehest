package flow

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/ledger"
)

// pastTheLimit is a count of recovery attempts above the 100 that the workflow library allows.
const pastTheLimit = 101

const givenUpText = "Item " + testItem + " stopped for good: \"the engine started its run too many times and gave it up\". " +
	"Run beehest resume " + testItem + " to continue it from its last finished step."

// leftOpen starts an engine, runs the item until the agent start with the number hang holds, and stops the engine, so the run stays open.
func leftOpen(t *testing.T, h *harness, item string, hang int) {
	t.Helper()

	h.agents.hangAt = hang
	engine := started(t, h)
	// The stop of the engine ends the run with an error that says so, which no test reads.
	var stopped error

	ended := inBackground(func() { _, stopped = engine.Run(item, testProject) })

	soon(t, func() bool { return len(h.agents.seen()) >= hang }, "the agent holds")
	require.NoError(t, engine.Shutdown(t.Context()))
	<-ended
	require.Error(t, stopped)
}

// killed removes the rows that a clean stop of the engine wrote, so the store reads as after a killed engine, which records none.
func killed(t *testing.T, h *harness) {
	t.Helper()

	_, err := sqlFile(t, filepath.Join(h.opts.StateDir, ledger.FileName)).ExecContext(t.Context(), "DELETE FROM notices")
	require.NoError(t, err)
}

// outOfAttempts sets the count of the open run past the limit, so the next engine that takes it from its queue gives it up.
func outOfAttempts(t *testing.T, h *harness, id string) {
	t.Helper()

	storeExec(t, h, fmt.Sprintf("UPDATE workflow_status SET recovery_attempts = %d WHERE workflow_uuid = '%s'", pastTheLimit, id))
}

// givesUp starts the next engine, waits until the library gave the run up, and stops the engine.
func givesUp(t *testing.T, h *harness, id string) {
	t.Helper()

	engine := started(t, h)
	soon(t, func() bool { return statusIn(t, h, id) == dbos.WorkflowStatusMaxRecoveryAttemptsExceeded }, "the library gives the run up")
	require.NoError(t, engine.Shutdown(t.Context()))
}

func TestGivenUp_ARunThatTheLibraryGaveUpGivesOneNoticeThatNamesTheResume(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	leftOpen(t, h, testItem, 1)
	killed(t, h)
	outOfAttempts(t, h, testRun)
	givesUp(t, h, testRun)

	assert.Equal(t, []string{givenUpText}, noticeTexts(h))
}

func TestGivenUp_AnEngineThatStartsAgainSendsNoSecondNotice(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	leftOpen(t, h, testItem, 1)
	killed(t, h)
	outOfAttempts(t, h, testRun)
	givesUp(t, h, testRun)

	require.NoError(t, started(t, h).Shutdown(t.Context()))

	assert.Len(t, noticeTexts(h), 1)
}

func TestGivenUp_AResumedRunThatIsGivenUpAgainGivesASecondNotice(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	leftOpen(t, h, testItem, 1)
	killed(t, h)
	outOfAttempts(t, h, testRun)
	givesUp(t, h, testRun)

	require.NoError(t, h.client(t, testVersion).Resume(testItem))
	leftOpen(t, h, testItem, 2)
	killed(t, h)
	outOfAttempts(t, h, testRun)
	givesUp(t, h, testRun)

	assert.Equal(t, []string{givenUpText, givenUpText}, noticeTexts(h))
	assert.Equal(t, []string{testOwner + testItem, testOwner + testItem + "#2"}, h.life.releasedBy(), "the second release is the one of the claim of the resume")
}

func TestGivenUp_TheTickOfARunningEngineSendsTheNotice(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	leftOpen(t, h, testItem, 1)
	killed(t, h)
	outOfAttempts(t, h, testRun)

	engine := started(t, h)
	soon(t, func() bool { return statusIn(t, h, testRun) == dbos.WorkflowStatusMaxRecoveryAttemptsExceeded }, "the library gives the run up")
	engine.sendNotices(0)

	assert.Equal(t, []string{givenUpText}, noticeTexts(h))
	require.NoError(t, engine.Shutdown(t.Context()))
	assert.Len(t, noticeTexts(h), 1, "the stop sends it no second time")
}

func TestGivenUp_TheClaimOfTheRunIsGivenBackBeforeTheNotice(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	leftOpen(t, h, testItem, 1)
	killed(t, h)
	require.Empty(t, h.life.released)
	outOfAttempts(t, h, testRun)
	givesUp(t, h, testRun)

	assert.Equal(t, []string{testOwner + testItem}, h.life.released)
}

const givenUpChildFlow = `def worker(item):
    agent(name = "work", prompt = "prompts/work.md", model = "m")

def main(item):
    gather(spawn(items = ["21"], entry = "worker", name = "fan"), %sname = "fan")
`

// givenUpChild runs a flow whose parent spawns one child, gives the child up, and waits until the parent has the wanted state.
func givenUpChild(t *testing.T, gatherArgs string, parent dbos.WorkflowStatusType) *harness {
	t.Helper()

	h := noticeHarness(t)
	h.flowIs(t, fmt.Sprintf(givenUpChildFlow, gatherArgs))
	leftOpen(t, h, testItem, 1)
	killed(t, h)
	outOfAttempts(t, h, "item-21-r1")

	engine := started(t, h)
	soon(t, func() bool {
		return statusIn(t, h, "item-21-r1") == dbos.WorkflowStatusMaxRecoveryAttemptsExceeded
	}, "the library gives the child up")
	soon(t, func() bool { return statusIn(t, h, testRun) == parent }, "the parent reads the end of the child")
	require.NoError(t, engine.Shutdown(t.Context()))

	return h
}

func TestGivenUp_AChildOfAParentThatFailsSendsItsOwnNoticeBesideThatOfTheParentAndTheResumeOfTheParentGoesOn(t *testing.T) {
	t.Parallel()

	h := givenUpChild(t, `failure = "raise", `, dbos.WorkflowStatusError)

	texts := strings.Join(noticeTexts(h), "\n")
	assert.Len(t, noticeTexts(h), 2)
	assert.Contains(t, texts, "Item "+testItem+" failed: ")
	assert.Contains(t, texts, "item 21 did not finish")
	assert.Contains(t, texts, strings.ReplaceAll(givenUpText, " "+testItem+" ", " 21 "))

	require.NoError(t, h.client(t, testVersion).Resume(testItem))
	engine := started(t, h)
	soon(t, func() bool { return statusIn(t, h, testRun) == dbos.WorkflowStatusSuccess }, "the parent and the child finish")
	require.NoError(t, engine.Shutdown(t.Context()))
}

func TestGivenUp_AChildOfAParentThatGoesOnSendsItsOwnNotice(t *testing.T) {
	t.Parallel()

	h := givenUpChild(t, `failure = "return", `, dbos.WorkflowStatusSuccess)

	assert.Equal(t, []string{strings.ReplaceAll(givenUpText, " "+testItem+" ", " 21 ")}, noticeTexts(h))
}

func TestGivenUp_ACleanStopBeforeTheGiveUpGivesOneNoticeThatNamesTheResume(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	leftOpen(t, h, testItem, 1)
	outOfAttempts(t, h, testRun)
	givesUp(t, h, testRun)

	assert.Equal(t, []string{givenUpText}, noticeTexts(h))
}

func TestGivenUp_ARowStaysUntilTheGiveUpOfItsRunIsRecorded(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	leftOpen(t, h, testItem, 1)
	storeExec(t, h, fmt.Sprintf("UPDATE workflow_status SET status = '%s' WHERE workflow_uuid = '%s'", dbos.WorkflowStatusMaxRecoveryAttemptsExceeded, testRun))
	engine := started(t, h)

	rows, err := engine.ledger.Notices(t.Context())
	require.NoError(t, err)
	require.Len(t, rows, 1)

	groups, err := engine.noticeGroups(rows)
	require.NoError(t, err)
	assert.Empty(t, groups)
	assert.Equal(t, []string{testRun}, pendingRuns(t, engine.ledger))
	require.NoError(t, engine.Shutdown(t.Context()))
}

func TestGivenUp_ARoundThatIsGivenUpNamesAResumeThatStartsIt(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	leftOpen(t, h, testRound, 1)
	killed(t, h)
	outOfAttempts(t, h, testRoundRun)
	givesUp(t, h, testRoundRun)

	texts := noticeTexts(h)
	require.Len(t, texts, 1)
	assert.Contains(t, texts[0], "Round "+testRound+" stopped for good: ")
	assert.Contains(t, texts[0], "Run beehest resume "+testRound+" to continue it from its last finished step.")

	require.NoError(t, h.client(t, testVersion).Resume(testRound))
	engine := started(t, h)
	soon(t, func() bool { return statusIn(t, h, testRoundRun) == dbos.WorkflowStatusSuccess }, "the resumed round finishes")
	require.NoError(t, engine.Shutdown(t.Context()))
}

// unrecorded leaves one run of testItem open, gives it the status of a given-up run, and starts an engine that records nothing until the test asks.
func unrecorded(t *testing.T, h *harness, logged *bytes.Buffer, changes ...func(*Engine)) *Engine {
	t.Helper()

	leftOpen(t, h, testItem, 1)
	killed(t, h)
	// The library stamps the completion time with the status, and the mark of a give-up is that time.
	storeExec(t, h, fmt.Sprintf("UPDATE workflow_status SET status = '%s', completed_at = %d WHERE workflow_uuid = '%s'", dbos.WorkflowStatusMaxRecoveryAttemptsExceeded, time.Now().UnixMilli(), testRun))

	return h.engineWith(t, func(e *Engine) {
		e.logger = newLogger(logged, runRedactor(nil))

		for _, change := range changes {
			change(e)
		}
	})
}

// recordedRows records the given-up runs and returns the runs that have a notice row.
func recordedRows(t *testing.T, engine *Engine) []string {
	t.Helper()

	engine.recordGivenUp()

	return pendingRuns(t, engine.ledger)
}

func TestGivenUp_TheEngineOfADryRunRecordsNothing(t *testing.T) {
	t.Parallel()

	var logged bytes.Buffer

	h := noticeHarness(t)
	engine := unrecorded(t, h, &logged)
	engine.walksOneRun = true

	assert.Empty(t, recordedRows(t, engine))
	assert.Empty(t, h.life.released)

	engine.walksOneRun = false
	require.NoError(t, engine.Shutdown(t.Context()))
}

func TestGivenUp_AnEngineWhoseDatabaseAnotherEngineTookRecordsNothing(t *testing.T) {
	t.Parallel()

	h := postgresNotices(t)
	engine := started(t, h)

	require.Error(t, runFlowText(t, engine, testItem, noticeFailFlow))
	pool, err := sameDatabase(t, h.opts.Database).Pool(t.Context())
	require.NoError(t, err)

	_, err = pool.Exec(t.Context(), `UPDATE dbos.workflow_status SET status = $1 WHERE workflow_uuid = $2`, string(dbos.WorkflowStatusMaxRecoveryAttemptsExceeded), testRun)
	require.NoError(t, err)

	released := len(h.life.released)

	loseEngineLock(t, engine, h.opts.Database)
	engine.recordGivenUp()

	assert.Len(t, h.life.released, released, "the engine that took the database records the run")
	require.ErrorContains(t, engine.Shutdown(t.Context()), "another engine took this database")
}

func TestGivenUp_AProjectWithNoNotifyGetsTheReleaseOnce(t *testing.T) {
	t.Parallel()

	var logged bytes.Buffer

	h := noticeHarness(t)
	h.facts = notifyFacts(nil)
	engine := unrecorded(t, h, &logged)

	assert.Empty(t, recordedRows(t, engine))
	assert.Empty(t, recordedRows(t, engine))
	assert.Equal(t, []string{testOwner + testItem}, h.life.released)
	require.NoError(t, engine.Shutdown(t.Context()))
}

func TestGivenUp_AReleaseThatFailsIsLoggedAndTheNoticeStays(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		// changes break the store of the engine before it starts, and spoil breaks a file or the claim store after it.
		changes []func(*Engine)
		spoil   func(t *testing.T, h *harness)
		logged  string
		// tried is the token of each release that reached the claim store.
		tried []string
	}{
		"the claim store": {
			spoil:  func(_ *testing.T, h *harness) { h.life.failing["release"] = true },
			logged: errFake.Error(),
			tried:  []string{testOwner + testItem},
		},
		"the saved token": {
			spoil: func(t *testing.T, h *harness) {
				t.Helper()
				require.NoError(t, os.MkdirAll(ownerPath(h.opts.StateDir, testRun), 0o700))
			},
			logged: "read the claim of run " + testRun,
		},
		"the recorded token": {
			changes: []func(*Engine){func(e *Engine) { e.ctx = &stepsOfOneFail{Context: e.ctx, id: testRun} }},
			spoil:   func(*testing.T, *harness) {},
			logged:  "read the steps of " + testRun,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var logged bytes.Buffer

			h := noticeHarness(t)
			engine := unrecorded(t, h, &logged, test.changes...)
			test.spoil(t, h)

			assert.Equal(t, []string{testRun}, recordedRows(t, engine))
			assert.Contains(t, logged.String(), "cannot release the item of a run that was given up")
			assert.Contains(t, logged.String(), test.logged)
			assert.Equal(t, test.tried, h.life.releasedBy(), "a run whose token cannot be read releases no claim")
			require.NoError(t, engine.Shutdown(t.Context()))
		})
	}
}

func TestGivenUp_ARunThatNeverClaimedLogsNoFailedRelease(t *testing.T) {
	t.Parallel()

	var logged bytes.Buffer

	h := noticeHarness(t)
	engine := unrecorded(t, h, &logged)
	execStore(t, engine, "DELETE FROM operation_outputs WHERE workflow_uuid = '"+testRun+"'")

	assert.Equal(t, []string{testRun}, recordedRows(t, engine))
	assert.Equal(t, []string{testOwner + testItem}, h.life.releasedBy(), "the run can have taken a claim that it did not record")
	assert.NotContains(t, logged.String(), "cannot release")
	require.NoError(t, engine.Shutdown(t.Context()))
}

func TestGivenUp_AStoreOrALedgerThatFailsIsLoggedAndTheNextLookRecords(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ harm, heal, logged string }{
		"the list":  {`ALTER TABLE workflow_status RENAME COLUMN queue_name TO queue_away`, `ALTER TABLE workflow_status RENAME COLUMN queue_away TO queue_name`, "queue_name"},
		"the input": {`UPDATE workflow_input SET inputs = 'x' || inputs`, `UPDATE workflow_input SET inputs = substr(inputs, 2)`, "input"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var logged bytes.Buffer

			h := noticeHarness(t)
			engine := unrecorded(t, h, &logged)
			execStore(t, engine, test.harm)

			assert.Empty(t, recordedRows(t, engine))
			assert.Contains(t, logged.String(), test.logged)

			execStore(t, engine, test.heal)
			assert.Equal(t, []string{testRun}, recordedRows(t, engine))
			require.NoError(t, engine.Shutdown(t.Context()))
		})
	}

	t.Run("the run under the lock", func(t *testing.T) {
		t.Parallel()

		var logged bytes.Buffer

		var failing atomic.Bool

		h := noticeHarness(t)
		engine := unrecorded(t, h, &logged, func(e *Engine) {
			e.ctx = failingRunsRead{Context: e.ctx, from: "flow.(*Engine).workflowRow", armed: &failing}
		})
		failing.Store(true)

		assert.Empty(t, recordedRows(t, engine))
		assert.Contains(t, logged.String(), "read the workflow "+testRun)
		assert.Empty(t, h.life.releasedBy(), "a run that cannot be read again keeps its claim")

		failing.Store(false)

		assert.Equal(t, []string{testRun}, recordedRows(t, engine))
		assert.NotEmpty(t, h.life.releasedBy())
		require.NoError(t, engine.Shutdown(t.Context()))
	})
}

func TestGivenUp_ALedgerThatFailsLeavesTheGiveUpForTheNextLook(t *testing.T) {
	t.Parallel()

	var logged bytes.Buffer

	h := noticeHarness(t)
	engine := unrecorded(t, h, &logged)
	_, err := engine.ledger.DB().ExecContext(t.Context(), `ALTER TABLE notices RENAME TO notices_away`)
	require.NoError(t, err)

	engine.recordGivenUp()
	assert.Contains(t, logged.String(), "cannot send the notices of the runs that ended")

	_, err = engine.ledger.DB().ExecContext(t.Context(), `ALTER TABLE notices_away RENAME TO notices`)
	require.NoError(t, err)
	assert.Equal(t, []string{testRun}, recordedRows(t, engine))
	require.NoError(t, engine.Shutdown(t.Context()))
}

func TestGivenUp_ARunThatALaterRunReplacedGetsNoReleaseAndNoNotice(t *testing.T) {
	t.Parallel()

	var logged bytes.Buffer

	h := noticeHarness(t)
	engine := unrecorded(t, h, &logged)
	execStore(t, engine, fmt.Sprintf("INSERT INTO workflow_status (workflow_uuid, status, name) VALUES ('%s', '%s', '%s')", runID(testItem, 2), dbos.WorkflowStatusSuccess, itemName))

	assert.Empty(t, recordedRows(t, engine))
	assert.Empty(t, h.life.released)
	require.NoError(t, engine.Shutdown(t.Context()))
}

func TestGivenUp_ARunWhoseItemCannotBeListedIsLeftForTheNextLook(t *testing.T) {
	t.Parallel()

	var logged bytes.Buffer

	var failing atomic.Bool

	h := noticeHarness(t)
	engine := unrecorded(t, h, &logged, func(e *Engine) {
		e.ctx = failingRunsRead{Context: e.ctx, from: "flow.replaced", armed: &failing}
	})
	failing.Store(true)

	assert.Empty(t, recordedRows(t, engine))

	failing.Store(false)

	assert.Contains(t, logged.String(), "list the runs of item "+testItem)
	assert.Equal(t, []string{testRun}, recordedRows(t, engine))
	require.NoError(t, engine.Shutdown(t.Context()))
}

const givenUpNoteText = "stopped for good: the engine started its run too many times and gave it up"

const givenUpResume = ". Run beehest resume " + testItem + " to continue it from its last finished step"

// gaveUp runs the item until the library gave its run up.
func gaveUp(t *testing.T) *harness {
	t.Helper()

	h := noticeHarness(t)
	leftOpen(t, h, testItem, 1)
	killed(t, h)
	outOfAttempts(t, h, testRun)
	givesUp(t, h, testRun)

	return h
}

func TestGivenUp_TheRefusalOfRunSaysThatTheEngineGaveTheRunUp(t *testing.T) {
	t.Parallel()

	h := gaveUp(t)
	engine := started(t, h)

	_, err := engine.Run(testItem, testProject)

	require.Error(t, err)
	assert.Contains(t, err.Error(), testRun+" "+givenUpNoteText+". Run beehest resume "+testItem+" to continue it")
	assert.NotContains(t, err.Error(), "<nil>")
	require.NoError(t, engine.Shutdown(t.Context()))
}

func TestGivenUp_TheListOfRunsSaysWhyTheRunStopped(t *testing.T) {
	t.Parallel()

	infos, err := gaveUp(t).client(t, testVersion).Status()

	require.NoError(t, err)
	require.Len(t, infos, 1)
	assert.Equal(t, givenUpNoteText+givenUpResume, infos[0].GivenUp)
}

func TestGivenUp_TheStepsOfTheRunSayWhyTheRunStopped(t *testing.T) {
	t.Parallel()

	view, err := gaveUp(t).client(t, testVersion).Steps(testRun)

	require.NoError(t, err)
	assert.Equal(t, givenUpNoteText+givenUpResume, view.Error)
}

func TestGivenUp_ARunThatALaterRunReplacedNamesNoResume(t *testing.T) {
	t.Parallel()

	h := gaveUp(t)
	storeExec(t, h, fmt.Sprintf("INSERT INTO workflow_status (workflow_uuid, status, name) VALUES ('%s', '%s', '%s')", runID(testItem, 2), dbos.WorkflowStatusSuccess, itemName))

	view, err := h.client(t, testVersion).Steps(testRun)

	require.NoError(t, err)
	assert.Equal(t, givenUpNoteText, view.Error)
}

func TestGivenUp_ARunWhoseInputCannotBeReadNamesNoResume(t *testing.T) {
	t.Parallel()

	h := gaveUp(t)
	storeExec(t, h, fmt.Sprintf("UPDATE workflow_input SET inputs = 'x' || inputs WHERE workflow_uuid = '%s'", testRun))

	view, err := h.client(t, testVersion).Steps(testRun)

	require.NoError(t, err)
	assert.Equal(t, givenUpNoteText, view.Error)
}

func TestGivenUp_ARunThatFailedKeepsItsOwnError(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	engine := started(t, h)
	require.Error(t, runFlowText(t, engine, testItem, noticeFailFlow))
	require.NoError(t, engine.Shutdown(t.Context()))

	view, err := h.client(t, testVersion).Steps(testRun)

	require.NoError(t, err)
	assert.Contains(t, view.Error, "the disk is full")
	assert.NotContains(t, view.Error, givenUpNoteText)
}

// canceledAfterGiveUp leaves a run that the library gave up, whose agent job then failed, and that a person canceled.
func canceledAfterGiveUp(t *testing.T, c *storeCase) *Client {
	t.Helper()

	c.open(t, testItem)
	c.outOfAttempts(t, testRun)
	c.agents.hangAt = 0
	c.agents.err = errFake

	engine := c.start(t)
	soon(t, func() bool {
		return c.status(t, testRun) == dbos.WorkflowStatusMaxRecoveryAttemptsExceeded &&
			c.count(t, "SELECT COUNT(*) FROM %sworkflow_status WHERE parent_workflow_id = '"+testRun+"' AND status = 'ERROR'") > 0
	}, "the run is given up and its agent job failed")
	require.NoError(t, engine.Shutdown(t.Context()))

	c.next(t)
	client := c.client(t, testVersion)
	require.NoError(t, client.Cancel(testItem))

	c.agents.err = nil

	return client
}

// endsAfterRestart starts an engine and waits for the run to end with success.
func endsAfterRestart(t *testing.T, c *storeCase) {
	t.Helper()

	engine := c.start(t)
	soon(t, func() bool { return c.status(t, testRun) == dbos.WorkflowStatusSuccess }, "the resumed run ends")
	require.NoError(t, engine.Shutdown(t.Context()))
}

// reopenAsParent reopens the run as the parent that started it does.
func reopenAsParent(t *testing.T, client *Client, opts ...dbos.RewindWorkflowOption) {
	t.Helper()

	rows, err := client.store().Exact(dbos.WithFilterWorkflowIDs(testRun), dbos.WithFilterLoadInput(true))
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NoError(t, client.reopenClaimed(t.Context(), rows[0], opts...))
}

func TestGivenUp_ACanceledRunWhoseAgentJobFailedResumesAndEnds(t *testing.T) {
	t.Parallel()

	onNoticeStores(t, func(t *testing.T, c *storeCase) {
		t.Helper()
		require.NoError(t, canceledAfterGiveUp(t, c).Resume(testItem))
		endsAfterRestart(t, c)
	})
}

func TestGivenUp_ACanceledChildRunThatAParentReopensRunsItsFailedAgentJobAgain(t *testing.T) {
	t.Parallel()

	onNoticeStores(t, func(t *testing.T, c *storeCase) {
		t.Helper()
		reopenAsParent(t, canceledAfterGiveUp(t, c))
		endsAfterRestart(t, c)
	})
}
