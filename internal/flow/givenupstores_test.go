package flow

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// failingRunsRead fails each read that asks whether a later run took the place of a given-up one. No count of reads picks it.
type failingRunsRead struct{ dbos.Context }

func (f failingRunsRead) ListWorkflows(_ dbos.Client, opts ...dbos.ListWorkflowsOption) ([]dbos.WorkflowStatus, error) {
	if calledFrom("flow.replaced") {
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

	storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
		t.Helper()

		c := &storeCase{harness: noticeHarness(t), database: database, postgres: strings.HasSuffix(t.Name(), "/"+storetest.Postgres)}
		if c.postgres {
			c.opts.Database = database
			c.fresh(t)
		}

		test(t, c)
	})
}

// start starts the next engine. A Postgres database takes it once the server freed the lock of the engine before it.
func (c *storeCase) start(t *testing.T) *Engine {
	t.Helper()

	if c.postgres {
		soon(t, func() bool { return lockSession(t, c.database) == 0 }, "the server frees the lock")
		c.opts.Database = sameDatabase(t, c.database)
	}

	return started(t, c.harness)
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

	if !c.postgres {
		killed(t, c.harness)

		return
	}

	storetest.Exec(t, c.database, "DO $$ DECLARE s text; BEGIN SELECT table_schema INTO s FROM information_schema.tables WHERE table_name = 'notices'; EXECUTE 'DELETE FROM ' || quote_ident(s) || '.notices'; END $$")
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
		engine = c.start(t)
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

		c.flowIs(t, fmt.Sprintf(givenUpChildFlow, ""))
		c.open(t, testItem)
		c.outOfAttempts(t, testRun, "item-21-r1")

		engine := c.start(t)
		soon(t, c.givenUp(t, testRun), "the library gives the parent up")
		soon(t, c.givenUp(t, "item-21-r1"), "the library gives the child up")
		require.NoError(t, engine.Shutdown(t.Context()))

		texts := strings.Join(noticeTexts(c.harness), "\n")
		assert.Contains(t, texts, "Item "+testItem+" ")
		assert.Contains(t, texts, "1 more stopped for good", "the two runs share one notice")
	})
}

func TestGivenUp_AChildWhoseParentFailsForAnotherCauseGivesItsOwnNotice(t *testing.T) {
	t.Parallel()

	onNoticeStores(t, func(t *testing.T, c *storeCase) {
		t.Helper()

		c.flowIs(t, fmt.Sprintf(givenUpChildFlow, "")+"    fail(\"the disk is full\")\n")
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

func TestGivenUp_OneTimeLimitHoldsAllReleasesOfALook(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	h.flowIs(t, fmt.Sprintf(givenUpChildFlow, ""))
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
	h.flowIs(t, fmt.Sprintf(givenUpChildFlow, ""))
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

	var once sync.Once

	stopped := make(chan struct{})
	h.life.hang = true
	// The stop of the engine cancels its context while the release runs.
	h.life.onRelease = func() {
		once.Do(func() {
			go func() {
				defer close(stopped)

				assert.NoError(t, engine.Shutdown(context.WithoutCancel(t.Context())))
			}()
		})
		<-engine.ctx.Done()
	}

	engine.recordGivenUp()
	<-stopped

	_, warning, found := strings.Cut(logged.String(), "cannot release the item of a run that was given up")
	require.True(t, found, logged.String())

	line, _, _ := strings.Cut(warning, "\n")
	assert.Contains(t, line, context.DeadlineExceeded.Error(), "the release ends by its own limit")
}
