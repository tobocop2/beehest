package flow

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// failingRunsRead fails each read of runs that the function with the suffix from makes while armed is set. No count of reads picks it.
type failingRunsRead struct {
	dbos.Context
	from  string
	armed *atomic.Bool
}

func (f failingRunsRead) ListWorkflows(_ dbos.Client, opts ...dbos.ListWorkflowsOption) ([]dbos.WorkflowStatus, error) {
	if f.armed.Load() && calledFrom(f.from) {
		return nil, errors.New("the store failed")
	}

	return dbos.ListWorkflows(f.Context, opts...) //nolint:wrapcheck // the fake passes the store through
}

// storeCase is a harness on one of the two stores.
type storeCase struct {
	*harness

	database config.Database
	postgres bool
}

func onNoticeStores(t *testing.T, test func(t *testing.T, c *storeCase)) {
	t.Helper()
	onStoreCases(t, noticeHarness, test)
}

// onStoreCases runs test on each store, with a harness of build.
func onStoreCases(t *testing.T, build func(t *testing.T) *harness, test func(t *testing.T, c *storeCase)) {
	t.Helper()

	storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
		t.Helper()

		c := &storeCase{harness: build(t), database: database, postgres: strings.HasSuffix(t.Name(), "/"+storetest.Postgres)}
		if c.postgres {
			c.opts.Database = database
			c.fresh(t)
		}

		test(t, c)
	})
}

// next readies the store for the next engine or client. A Postgres database takes it once the server freed the lock of the engine before it.
func (c *storeCase) next(t *testing.T) {
	t.Helper()

	if c.postgres {
		soon(t, func() bool { return lockSession(t, c.database) == 0 }, "the server frees the lock")
		c.opts.Database = sameDatabase(t, c.database)
	}
}

// start starts the next engine.
func (c *storeCase) start(t *testing.T) *Engine {
	t.Helper()
	c.next(t)

	engine := started(t, c.harness)
	t.Cleanup(func() { assert.NoError(t, engine.Shutdown(context.WithoutCancel(t.Context()))) })

	return engine
}

func (c *storeCase) status(t *testing.T, id string) dbos.WorkflowStatusType {
	t.Helper()

	if !c.postgres {
		return statusIn(t, c.harness, id)
	}

	conn, err := pgx.Connect(t.Context(), c.database.URL())
	require.NoError(t, err)

	defer func() { _ = conn.Close(t.Context()) }()

	var status string

	require.NoError(t, conn.QueryRow(t.Context(), "SELECT status FROM dbos.workflow_status WHERE workflow_uuid = $1", id).Scan(&status))

	return dbos.WorkflowStatusType(status)
}

// exec runs a statement on the store. %s in the statement names the schema of the library.
func (c *storeCase) exec(t *testing.T, statement string) {
	t.Helper()

	if c.postgres {
		storetest.Exec(t, c.database, fmt.Sprintf(statement, "dbos."))

		return
	}

	storeExec(t, c.harness, fmt.Sprintf(statement, ""))
}

// count reads one number from the store. %s in the query names the schema of the library.
func (c *storeCase) count(t *testing.T, query string) (count int) {
	t.Helper()

	if !c.postgres {
		require.NoError(t, sqlOf(t, c.harness).QueryRowContext(t.Context(), fmt.Sprintf(query, "")).Scan(&count))

		return count
	}

	conn, err := pgx.Connect(t.Context(), c.database.URL())
	require.NoError(t, err)

	defer func() { _ = conn.Close(t.Context()) }()

	require.NoError(t, conn.QueryRow(t.Context(), fmt.Sprintf(query, "dbos.")).Scan(&count))

	return count
}

// beside readies the store for a client beside an engine that runs.
func (c *storeCase) beside(t *testing.T) {
	t.Helper()

	if c.postgres {
		c.opts.Database = sameDatabase(t, c.database)
	}
}

// dropNotices removes the notice rows, as a killed engine writes none.
func (c *storeCase) dropNotices(t *testing.T) {
	t.Helper()

	if !c.postgres {
		killed(t, c.harness)

		return
	}

	storetest.Exec(t, c.database, "DO $$ DECLARE s text; BEGIN SELECT table_schema INTO s FROM information_schema.tables WHERE table_name = 'notices'; EXECUTE 'DELETE FROM ' || quote_ident(s) || '.notices'; END $$")
}

// open leaves the run of item open at its first agent, with no notice row, as after a killed engine.
func (c *storeCase) open(t *testing.T, item string) {
	t.Helper()

	c.agents.hangAt = 1
	engine := c.start(t)
	ended := inBackground(func() {
		_, err := engine.Run(item, testProject)
		t.Log("the call that started the run ended:", err)
	})

	soon(t, func() bool { return len(c.agents.seen()) >= 1 }, "the agent holds")
	require.NoError(t, engine.Shutdown(t.Context()))
	<-ended
	c.dropNotices(t)
}

// outOfAttempts sets the count of each open run past the limit.
func (c *storeCase) outOfAttempts(t *testing.T, ids ...string) {
	t.Helper()

	for _, id := range ids {
		if c.postgres {
			storetest.Exec(t, c.database, "UPDATE dbos.workflow_status SET recovery_attempts = $1 WHERE workflow_uuid = $2", pastTheLimit, id)
		} else {
			outOfAttempts(t, c.harness, id)
		}
	}
}

// agentJob is the job of the first agent of the run, and its status.
func (c *storeCase) agentJob(t *testing.T) (id string, status dbos.WorkflowStatusType) {
	t.Helper()

	const query = "SELECT workflow_uuid, status FROM %sworkflow_status WHERE name = '" + phaseName + "' ORDER BY created_at LIMIT 1"

	if !c.postgres {
		require.NoError(t, sqlOf(t, c.harness).QueryRowContext(t.Context(), fmt.Sprintf(query, "")).Scan(&id, &status))

		return id, status
	}

	conn, err := pgx.Connect(t.Context(), c.database.URL())
	require.NoError(t, err)

	defer func() { _ = conn.Close(t.Context()) }()

	require.NoError(t, conn.QueryRow(t.Context(), fmt.Sprintf(query, "dbos.")).Scan(&id, &status))

	return id, status
}

// resumeFinishes resumes the given-up run once, as the notice says, and waits for its end.
func (c *storeCase) resumeFinishes(t *testing.T) {
	t.Helper()

	c.agents.hangAt = 0
	require.NoError(t, c.client(t, testVersion).Resume(testItem))
	soon(t, func() bool {
		now := c.status(t, testRun)

		return now == dbos.WorkflowStatusSuccess || now == dbos.WorkflowStatusError
	}, "the resumed run ends")
	assert.Equal(t, dbos.WorkflowStatusSuccess, c.status(t, testRun), "the first resume finishes the run")
}

func TestGivenUp_TheResumeAfterTheAgentJobEndedFinishesTheRun(t *testing.T) {
	t.Parallel()

	onNoticeStores(t, func(t *testing.T, c *storeCase) {
		t.Helper()

		c.open(t, testItem)
		c.outOfAttempts(t, testRun)

		engine := c.start(t)
		soon(t, c.givenUp(t, testRun), "the library gives the run up")
		soon(t, func() bool {
			_, status := c.agentJob(t)

			return status == dbos.WorkflowStatusError
		}, "the job ends by itself, its claim lost")

		c.resumeFinishes(t)
		require.NoError(t, engine.Shutdown(t.Context()))
	})
}

func TestGivenUp_TheResumeOfARunAndAJobThatWereGivenUpTogetherFinishesTheRun(t *testing.T) {
	t.Parallel()

	onNoticeStores(t, func(t *testing.T, c *storeCase) {
		t.Helper()

		c.open(t, testItem)
		job, _ := c.agentJob(t)
		c.outOfAttempts(t, testRun, job)

		engine := c.start(t)
		soon(t, c.givenUp(t, testRun), "the library gives the run up")
		soon(t, c.givenUp(t, job), "the library gives the job up")

		c.resumeFinishes(t)
		require.NoError(t, engine.Shutdown(t.Context()))
	})
}

func (c *storeCase) givenUp(t *testing.T, id string) func() bool {
	t.Helper()

	return func() bool { return c.status(t, id) == dbos.WorkflowStatusMaxRecoveryAttemptsExceeded }
}

const givenUpRoundFlow = `def main(item):
    if round_pass().number == 0:
        next_pass()
        return None
    agent(name = "work", prompt = "prompts/work.md", model = "m")
`

func TestGivenUp_ALaterPassOfARoundGivesANoticeAndGetsItsClaimReleased(t *testing.T) {
	t.Parallel()

	onNoticeStores(t, func(t *testing.T, c *storeCase) {
		t.Helper()

		pass := passID(testRoundBase, 1, 1)
		c.flowIs(t, givenUpRoundFlow)
		c.open(t, testRound)
		c.outOfAttempts(t, pass)

		engine := c.start(t)
		soon(t, c.givenUp(t, pass), "the library gives the pass up")
		require.NoError(t, engine.Shutdown(t.Context()))

		texts := strings.Join(noticeTexts(c.harness), "\n")
		assert.Len(t, noticeTexts(c.harness), 1)
		assert.Contains(t, texts, "beehest cancel --run "+pass)
		assert.Contains(t, texts, "beehest run "+testRound)
		assert.Contains(t, c.life.releasedBy(), testOwner+testRound+"#2")

		// The two commands that the notice names work on such a pass.
		c.agents.hangAt = 0
		c.next(t)
		engine = c.engineWith(t, func(e *Engine) { e.deps.Clock.Release = time.Second })
		require.NoError(t, c.client(t, testVersion).CancelRun(pass))
		_, err := engine.Run(testRound, testProject)
		assert.NoError(t, err)
		require.NoError(t, engine.Shutdown(t.Context()))
	})
}

func TestGivenUp_AParentAndItsChildThatAreGivenUpTogetherAreBothNamedAndTheResumeFinishesBoth(t *testing.T) {
	t.Parallel()

	onNoticeStores(t, func(t *testing.T, c *storeCase) {
		t.Helper()

		c.flowIs(t, fmt.Sprintf(givenUpChildFlow, `failure = "return", `))
		c.open(t, testItem)
		c.outOfAttempts(t, testRun, "item-21-r1")

		engine := c.start(t)
		soon(t, c.givenUp(t, testRun), "the library gives the parent up")
		soon(t, c.givenUp(t, "item-21-r1"), "the library gives the child up")
		require.NoError(t, engine.Shutdown(t.Context()))

		texts := strings.Join(noticeTexts(c.harness), "\n")
		assert.Contains(t, texts, "Item "+testItem+" ")
		assert.Contains(t, texts, "1 more stopped for good", "the two runs share one notice")

		c.agents.hangAt = 0
		c.next(t)
		require.NoError(t, c.client(t, testVersion).Resume(testItem))
		c.next(t)
		require.NoError(t, c.client(t, testVersion).Resume("21"))

		engine = c.start(t)
		for _, id := range []string{testRun, "item-21-r1"} {
			soon(t, func() bool { return c.status(t, id) == dbos.WorkflowStatusSuccess }, id+" finishes")
		}

		require.NoError(t, engine.Shutdown(t.Context()))
	})
}

func TestGivenUp_AChildWhoseParentFailsForAnotherCauseGivesItsOwnNotice(t *testing.T) {
	t.Parallel()

	onNoticeStores(t, func(t *testing.T, c *storeCase) {
		t.Helper()

		c.flowIs(t, fmt.Sprintf(givenUpChildFlow, `failure = "return", `)+"    fail(\"the disk is full\")\n")
		c.open(t, testItem)
		c.outOfAttempts(t, "item-21-r1")

		engine := c.start(t)
		soon(t, c.givenUp(t, "item-21-r1"), "the library gives the child up")
		soon(t, func() bool { return c.status(t, testRun) == dbos.WorkflowStatusError }, "the parent fails")
		require.NoError(t, engine.Shutdown(t.Context()))

		assert.Contains(t, strings.Join(noticeTexts(c.harness), "\n"), strings.ReplaceAll(givenUpText, " "+testItem+" ", " 21 "))
	})
}

// A resume holds probe.lock while it takes the item. The lease of the given-up run can be over, so the resume can come before the first look.
func TestGivenUp_ALookAtTheMomentOfAResumeLeavesTheClaimOfTheResume(t *testing.T) {
	t.Parallel()

	var logged bytes.Buffer

	h := noticeHarness(t)
	engine := unrecorded(t, h, &logged)
	h.agents.hangAt = 2
	client := h.client(t, testVersion)
	last, err := client.latest(testItem)
	require.NoError(t, err)

	var looked <-chan struct{}

	require.NoError(t, client.underProbe(func() error {
		looked = inBackground(engine.recordGivenUp)
		// A look that does not wait for the lock ends well inside this time.
		select {
		case <-looked:
		case <-time.After(time.Second):
		}

		assert.Empty(t, h.life.releasedBy(), "the look releases nothing while a resume holds the lock")

		return client.claimAndReopen(testItem, last)
	}))
	<-looked
	soon(t, func() bool { return len(h.agents.seen()) >= 2 }, "the resumed run works")

	assert.Empty(t, h.life.releasedBy(), "the claim of the resumed run stays")

	resumed, err := engine.workflowRow(testRun)
	require.NoError(t, err)
	assert.NotContains(t, resumed.Attributes, givenUpAttribute, "the look writes nothing on the resumed run")
	assert.Empty(t, pendingRuns(t, engine.ledger))
	require.NoError(t, engine.Shutdown(t.Context()))
}

func TestGivenUp_ALookLeavesARunThatWasGivenUpAgainForTheNextLook(t *testing.T) {
	t.Parallel()

	var logged bytes.Buffer

	h := noticeHarness(t)
	engine := unrecorded(t, h, &logged)
	client := h.client(t, testVersion)

	var looked <-chan struct{}

	require.NoError(t, client.underProbe(func() error {
		looked = inBackground(engine.recordGivenUp)
		// The look lists the run and waits for the lock well inside this time.
		select {
		case <-looked:
		case <-time.After(time.Second):
		}

		storeExec(t, h, "UPDATE workflow_status SET completed_at = completed_at + 1 WHERE workflow_uuid = '"+testRun+"'")

		return nil
	}))
	<-looked

	assert.Empty(t, h.life.releasedBy(), "the look releases nothing for a give-up that it did not list")
	assert.Empty(t, pendingRuns(t, engine.ledger))
	require.NoError(t, engine.Shutdown(t.Context()))
}

func TestGivenUp_ALookWritesNothingOnARunThatWasNotGivenUp(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	engine := started(t, h)
	require.Error(t, runFlowText(t, engine, testItem, noticeFailFlow))
	// A later run of the item replaced the failed one.
	execStore(t, engine, fmt.Sprintf("INSERT INTO workflow_status (workflow_uuid, status, name) VALUES ('%s', '%s', '%s')", runID(testItem, 2), dbos.WorkflowStatusSuccess, itemName))

	before := h.life.releasedBy()
	engine.recordGivenUp()

	row, err := engine.workflowRow(testRun)
	require.NoError(t, err)
	assert.Equal(t, dbos.WorkflowStatusError, row.Status)
	assert.NotContains(t, row.Attributes, givenUpAttribute)
	assert.Equal(t, before, h.life.releasedBy())
	require.NoError(t, engine.Shutdown(t.Context()))
}

func TestGivenUp_OneTimeLimitHoldsAllReleasesOfALook(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	h.flowIs(t, fmt.Sprintf(givenUpChildFlow, `failure = "return", `))
	leftOpen(t, h, testItem, 1)
	killed(t, h)

	for _, id := range []string{testRun, "item-21-r1"} {
		storeExec(t, h, fmt.Sprintf("UPDATE workflow_status SET status = '%s', completed_at = %d WHERE workflow_uuid = '%s'", dbos.WorkflowStatusMaxRecoveryAttemptsExceeded, time.Now().UnixMilli(), id))
	}

	h.life.hang = true
	engine := h.engineWith(t, func(e *Engine) { e.deps.Clock.Release = 200 * time.Millisecond })

	engine.recordGivenUp()

	assert.Len(t, h.life.releasedBy(), 1, "the second run waits for the next look")
	assert.Len(t, pendingRuns(t, engine.ledger), 1)

	h.life.mu.Lock()
	h.life.hang = false
	h.life.mu.Unlock()

	engine.recordGivenUp()

	assert.Len(t, h.life.releasedBy(), 2)
	assert.Len(t, pendingRuns(t, engine.ledger), 2)
	require.NoError(t, engine.Shutdown(t.Context()))
}

func TestGivenUp_AllReleasesOfALookShareOneDeadline(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	h.flowIs(t, fmt.Sprintf(givenUpChildFlow, `failure = "return", `))
	leftOpen(t, h, testItem, 1)
	killed(t, h)

	for _, id := range []string{testRun, "item-21-r1"} {
		storeExec(t, h, fmt.Sprintf("UPDATE workflow_status SET status = '%s', completed_at = %d WHERE workflow_uuid = '%s'", dbos.WorkflowStatusMaxRecoveryAttemptsExceeded, time.Now().UnixMilli(), id))
	}

	engine := h.engineWith(t, func(*Engine) {})

	engine.recordGivenUp()

	require.Len(t, h.life.deadlines, 2)
	assert.Equal(t, h.life.deadlines[0], h.life.deadlines[1])
	require.NoError(t, engine.Shutdown(t.Context()))
}

func TestGivenUp_AStopDoesNotCutTheReleaseOfAGivenUpRun(t *testing.T) {
	t.Parallel()

	var logged bytes.Buffer

	h := noticeHarness(t)
	leftOpen(t, h, testItem, 1)
	killed(t, h)
	storeExec(t, h, fmt.Sprintf("UPDATE workflow_status SET status = '%s', completed_at = %d WHERE workflow_uuid = '%s'", dbos.WorkflowStatusMaxRecoveryAttemptsExceeded, time.Now().UnixMilli(), testRun))

	engine := h.engineWith(t, func(e *Engine) {
		e.logger = newLogger(&logged, runRedactor(nil))
		e.deps.Clock.Release = 200 * time.Millisecond
	})

	// A stop cancels the context of the engine. The test cancels it while the release runs.
	whole := engine.ctx
	cut, stop := context.WithCancel(t.Context())
	defer stop()

	engine.ctx = dbos.From(whole, cut)
	h.life.hang = true
	h.life.onRelease = stop

	engine.recordGivenUp()

	engine.ctx = whole

	_, warning, found := strings.Cut(logged.String(), "cannot release the item of a run that was given up")
	require.True(t, found, logged.String())

	line, _, _ := strings.Cut(warning, "\n")
	assert.Contains(t, line, context.DeadlineExceeded.Error(), "the release ends by its own limit")
	require.NoError(t, engine.Shutdown(t.Context()))
}
