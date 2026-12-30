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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/ledger"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

const (
	noticeFailFlow = "def main(item):\n    fail(\"the disk is full\")\n"
	noticeDoneFlow = "def main(item):\n    pass\n"
)

// noticeHarness is a harness of a project with a notify command and no repository.
func noticeHarness(t *testing.T) *harness {
	t.Helper()

	h := roundOfNoRepository(t)
	h.facts = notifyFacts(notifyProgram)

	return h
}

// started launches an engine that the test shuts down itself.
func started(t *testing.T, h *harness) *Engine {
	t.Helper()

	engine, err := NewEngine(t.Context(), h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, engine.Launch())

	return engine
}

// runFlowText runs the item over the text of a workflow file and returns the error of the run.
func runFlowText(t *testing.T, engine *Engine, item, text string) error {
	t.Helper()

	_, err := engine.RunFile(item, testProject, writeFlow(t, text), modeOff())

	return err
}

// noticeTexts is the last argument of each run of the notify command.
func noticeTexts(h *harness) []string {
	var texts []string
	for _, request := range notifyRequests(h) {
		texts = append(texts, request.Run[len(request.Run)-1])
	}

	return texts
}

// pendingRuns is the run id of each notice that the ledger still holds.
func pendingRuns(t *testing.T, held *ledger.Ledger) []string {
	t.Helper()

	rows, err := held.Notices(t.Context())
	require.NoError(t, err)

	var ids []string
	for _, row := range rows {
		ids = append(ids, row.Run)
	}

	return ids
}

func TestEndNotice_AFailedItemRunGivesOneNoticeWithTheItemTheCauseAndACommandThatWorks(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	engine := started(t, h)

	require.Error(t, runFlowText(t, engine, testItem, noticeFailFlow))
	require.NoError(t, engine.Shutdown(t.Context()))

	got := notifyRequests(h)
	require.Len(t, got, 1)
	require.Len(t, got[0].Run, len(notifyProgram)+2, "the list, the item and the text")
	assert.Equal(t, testItem, got[0].Run[len(notifyProgram)])
	assert.True(t, got[0].EmptyFolder)

	text := noticeTexts(h)[0]
	assert.True(t, strings.HasPrefix(text, "Item "+testItem+` failed: "`), text)
	assert.Contains(t, text, "the disk is full")
	assert.True(t, strings.HasSuffix(text, "Run beehest resume "+testItem+" to continue it from its last finished step."), text)

	next := started(t, h)
	require.NoError(t, h.client(t, testVersion).Resume(testItem), "the command of the notice works")
	waitOn(t, condition(func() bool { return len(pendingRuns(t, next.ledger)) == 1 }))
	pollRunState(t, h.client(t, testVersion), testRun, runFailed)
	require.NoError(t, next.Shutdown(t.Context()))
	assert.Len(t, notifyRequests(h), 2, "the second failure is a new one")

	last := started(t, h)
	require.NoError(t, last.Shutdown(t.Context()))
	assert.Len(t, notifyRequests(h), 2, "an engine that starts later sends nothing again")
}

func TestEndNotice_ARunThatIsDoneOrAProjectWithNoNotifyLeavesNoRowAndSendsNothing(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		notify []string
		flow   string
	}{
		"done":                 {notifyProgram, noticeDoneFlow},
		"failed and no notify": {nil, noticeFailFlow},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := noticeHarness(t)
			h.facts = notifyFacts(test.notify)
			engine := started(t, h)

			_ = runFlowText(t, engine, testItem, test.flow) //nolint:errcheck // the test reads what the run leaves behind
			assert.Empty(t, pendingRuns(t, engine.ledger))
			require.NoError(t, engine.Shutdown(t.Context()))
			assert.Empty(t, notifyRequests(h))
		})
	}
}

func TestEndNotice_AStoppedRunNamesTheStepAndTheCommandThatStartsAgain(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if request.Run[0] == "check" {
			return CommandOutput{Stdout: "not today\n", RC: 3}, nil
		}

		return CommandOutput{}, nil
	}
	engine := started(t, h)

	require.NoError(t, runFlowText(t, engine, testItem, "def main(item):\n    command(name = \"look\", run = [\"check\"], stop_on_rc = [3])\n"))
	require.NoError(t, engine.Shutdown(t.Context()))
	assert.Equal(t, []string{"Item " + testItem + ` stopped before it was done: "the step command:look#1 ended with 3: not today". Run beehest run ` + testItem + " to start again."}, noticeTexts(h))
}

func TestEndNotice_FailuresWithOneCauseGiveOneNoticeAndAnotherCauseGetsItsOwn(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	engine := started(t, h)

	for _, item := range []string{"21", "22", "23"} {
		require.Error(t, runFlowText(t, engine, item, noticeFailFlow))
	}

	require.Error(t, runFlowText(t, engine, "24", "def main(item):\n    fail(\"the key is old\")\n"))
	require.NoError(t, engine.Shutdown(t.Context()))

	texts := noticeTexts(h)
	require.Len(t, texts, 2)
	assert.Contains(t, texts[0], "Item 21 and 2 more failed with the same cause: ")
	assert.Contains(t, texts[0], "Run beehest status to see the others.")
	assert.Contains(t, texts[1], "Item 24 failed: ")
	assert.Contains(t, texts[1], "the key is old")
}

func TestEndNotice_TheTickHoldsAFailureForOneMinuteAndThenSendsItOnce(t *testing.T) {
	t.Parallel()

	var later atomic.Int64

	began := time.Now()
	h := noticeHarness(t)
	h.wall = func() time.Time { return began.Add(time.Duration(later.Load())) }
	engine := h.engine(t)

	require.Error(t, runFlowText(t, engine, testItem, noticeFailFlow))

	engine.sendNotices(noticeWindow)
	assert.Empty(t, notifyRequests(h), "a failure with the same cause can still follow")

	later.Store(int64(noticeWindow))
	h.tick(t)
	waitOn(t, condition(func() bool { return len(notifyRequests(h)) == 1 && len(pendingRuns(t, engine.ledger)) == 0 }))

	h.tick(t)
	require.NoError(t, engine.Shutdown(t.Context()))
	assert.Len(t, notifyRequests(h), 1)
}

func TestEndNotice_AnEngineThatDiedBeforeTheNoticeLeavesItToTheNextEngine(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	first := started(t, h)

	require.Error(t, runFlowText(t, first, testItem, noticeFailFlow))
	first.endNotices() // the stop of this engine sends nothing, as a crash
	require.NoError(t, first.Shutdown(t.Context()))
	require.Empty(t, notifyRequests(h))

	next := started(t, h)
	require.NoError(t, next.Shutdown(t.Context()))
	assert.Len(t, notifyRequests(h), 1)
}

// postgresNotices is a noticeHarness whose runs live in a Postgres database.
func postgresNotices(t *testing.T) *harness {
	t.Helper()

	h := noticeHarness(t)
	h.opts.Database = storetest.NewPostgres(t)
	h.fresh(t)

	return h
}

// requireNextSends starts the next engine on the database and stops it, and wants one notice from it.
func requireNextSends(t *testing.T, h *harness, database config.Database) {
	t.Helper()

	soon(t, func() bool { return lockSession(t, database) == 0 }, "the server frees the lock")

	h.opts.Database = sameDatabase(t, database)
	require.NoError(t, started(t, h).Shutdown(t.Context()))
	assert.Len(t, notifyRequests(h), 1, "the next engine sends the notice")
}

func TestEndNotice_AnEngineWhoseDatabaseAnotherEngineTookSendsNothing(t *testing.T) {
	t.Parallel()

	h := postgresNotices(t)
	engine := started(t, h)

	require.Error(t, runFlowText(t, engine, testItem, noticeFailFlow))
	loseEngineLock(t, engine, h.opts.Database)

	engine.sendNotices(0)
	require.ErrorContains(t, engine.Shutdown(t.Context()), "another engine took this database")
	require.Empty(t, notifyRequests(h), "two engines would send the notice twice")

	requireNextSends(t, h, h.opts.Database)
}

// turnThatHangs launches an engine whose run failed and starts a turn of notices. The notify command of that turn runs until its context ends, and the returned channel closes then.
// limit is the notify_timeout of the project, which sets the time that the stop gives to the notices.
func turnThatHangs(t *testing.T, h *harness, limit time.Duration) (*Engine, <-chan struct{}) {
	t.Helper()

	var (
		later atomic.Int64
		once  atomic.Bool
	)

	began := time.Now()
	h.wall = func() time.Time { return began.Add(time.Duration(later.Load())) }
	h.facts = func(project string) model.Project {
		return model.Project{Name: project, Notify: notifyProgram, NotifyTimeout: limit}
	}

	runs, ended := make(chan struct{}), make(chan struct{})
	h.commands.before = func(ctx context.Context, request CommandRequest) error {
		if request.Run[0] != notifyProgram[0] || !once.CompareAndSwap(false, true) {
			return nil
		}

		close(runs)
		<-ctx.Done()
		close(ended)

		return ctx.Err()
	}

	engine := started(t, h)
	require.Error(t, runFlowText(t, engine, testItem, noticeFailFlow))
	later.Store(int64(noticeWindow))
	engine.startNotices()
	receive(t, runs)

	return engine, ended
}

// stopWithin stops the engine and returns the error of the stop. A stop that waits for the turn without a limit fails the test.
func stopWithin(t *testing.T, engine *Engine) error {
	t.Helper()

	stopped := make(chan error, 1)

	go func() { stopped <- engine.Shutdown(context.WithoutCancel(t.Context())) }()

	return receive(t, stopped)
}

func TestEndNotice_AStopLimitsTheTurnThatAlreadyRunsAndKeepsItsRow(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	engine, ended := turnThatHangs(t, h, time.Millisecond)

	require.NoError(t, stopWithin(t, engine))
	assert.True(t, isClosed(ended), "the stop leaves no notify command behind")

	require.NoError(t, started(t, h).Shutdown(t.Context()))
	assert.Len(t, notifyRequests(h), 1, "the next engine sends the notice")
}

// The time limit of the command is one day here, so only the stop can end it.
func TestEndNotice_AStopOfServeCutsTheTurnThatAlreadyRuns(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	h.opts.Mode = ModeServe
	engine, ended := turnThatHangs(t, h, 24*time.Hour)

	require.NoError(t, stopWithin(t, engine))
	assert.True(t, isClosed(ended), "the stop leaves no notify command behind")
}

func TestEndNotice_AStopEndsTheTurnThatRunsWhenTheEngineLostItsDatabase(t *testing.T) {
	t.Parallel()

	for name, loseAndStop := range map[string]func(t *testing.T, engine *Engine, wire *cable, database config.Database){
		"the database is away": func(t *testing.T, engine *Engine, wire *cable, _ config.Database) {
			t.Helper()
			wire.end()
			require.NoError(t, stopWithin(t, engine))
		},
		"another engine took it": func(t *testing.T, engine *Engine, _ *cable, database config.Database) {
			t.Helper()
			loseEngineLock(t, engine, database)
			require.ErrorContains(t, stopWithin(t, engine), "another engine took this database")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := postgresNotices(t)
			database := h.opts.Database
			wire, behind := through(t, database)
			h.opts.Database = behind

			engine, ended := turnThatHangs(t, h, time.Hour)

			loseAndStop(t, engine, wire, database)
			assert.True(t, isClosed(ended), "the stop leaves no notify command behind")

			requireNextSends(t, h, database)
		})
	}
}

func TestEndNotice_ARunThatIsCanceledOpenDoneSinceOrGoneSendsNothing(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	engine := h.engine(t)

	require.Error(t, runFlowText(t, engine, "21", noticeFailFlow))
	require.NoError(t, h.client(t, testVersion).Cancel("21"))

	open, done, file := "item-22-r1", make(chan error, 1), writeFlow(t, notifyPlainWait)

	go func() {
		_, err := engine.RunFile("22", testProject, file, modeOff())
		done <- err
	}()

	waitOn(t, condition(func() bool { return len(notifyRequests(h)) == 1 }))

	require.NoError(t, runFlowText(t, engine, "24", noticeDoneFlow))

	for _, id := range []string{open, "item-24-r1", "item-99-r1"} {
		require.NoError(t, engine.ledger.AddNotice(t.Context(), ledger.Notice{Run: id, Project: testProject, Item: "22", At: time.Now()}))
	}

	engine.sendNotices(0)
	assert.Len(t, notifyRequests(h), 1, "only the notice of the question")
	assert.Equal(t, []string{open}, pendingRuns(t, engine.ledger), "the row of the open run waits for its end")

	require.NoError(t, h.client(t, testVersion).Reply("22", Reply{Text: "go"}))
	require.NoError(t, receive(t, done))
}

func TestEndNotice_ANotifyCommandThatFailsIsLoggedOnceAndIsNotRunAgain(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		out CommandOutput
		err error
		log string
	}{
		"exits non-zero": {CommandOutput{RC: 3, Stderr: "boom"}, nil, "the notify command failed; the result of the run stays"},
		"cannot start":   {CommandOutput{}, errors.New("no such program"), "the notify command did not run; the result of the run stays"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var logged bytes.Buffer

			h := noticeHarness(t)
			h.commands.reply = func(CommandRequest) (CommandOutput, error) { return test.out, test.err }
			engine := h.engineWith(t, func(e *Engine) { e.logger = newLogger(&logged, runRedactor(nil)) })

			require.ErrorContains(t, runFlowText(t, engine, testItem, noticeFailFlow), "the disk is full")
			engine.sendNotices(0)
			engine.sendNotices(0)
			assert.Len(t, notifyRequests(h), 1)
			assert.Empty(t, pendingRuns(t, engine.ledger))
			require.NoError(t, engine.Shutdown(t.Context()))
			assert.Equal(t, 1, strings.Count(logged.String(), test.log), logged.String())
		})
	}
}

func TestEndNotice_AStopOfServeCutsACommandThatHangsStartsNoOtherAndKeepsTheNotices(t *testing.T) {
	t.Parallel()

	var (
		begun  atomic.Int32
		logged bytes.Buffer
	)

	h := noticeHarness(t)
	h.opts.Mode = ModeServe
	h.commands.before = func(ctx context.Context, request CommandRequest) error {
		if request.Run[0] != notifyProgram[0] {
			return nil
		}

		begun.Add(1)
		<-ctx.Done()

		return ctx.Err()
	}
	engine := h.engineWith(t, func(e *Engine) { e.logger = newLogger(&logged, runRedactor(nil)) })

	require.Error(t, runFlowText(t, engine, testItem, noticeFailFlow))
	require.Error(t, runFlowText(t, engine, "13", "def main(item):\n    fail(\"the key is old\")\n"))
	require.NoError(t, engine.Shutdown(t.Context()), "the stop does not wait for the command")
	assert.Equal(t, int32(1), begun.Load(), "the time of the stop is over after the first command")
	assert.Equal(t, 1, strings.Count(logged.String(), "the notify command did not run"), logged.String())

	held, err := ledger.Open(t.Context(), h.opts.Database, h.opts.StateDir)
	require.NoError(t, err)

	defer held.Close()

	assert.ElementsMatch(t, []string{testRun, "item-13-r1"}, pendingRuns(t, held), "the next engine sends them")
}

func TestEndNotice_AStopOfRunGivesAllNoticesOneLimitAndKeepsTheRest(t *testing.T) {
	t.Parallel()

	var begun atomic.Int32

	h := noticeHarness(t)
	h.facts = func(project string) model.Project {
		return model.Project{Name: project, Notify: notifyProgram, NotifyTimeout: time.Millisecond}
	}
	h.commands.before = func(ctx context.Context, request CommandRequest) error {
		if request.Run[0] != notifyProgram[0] {
			return nil
		}

		if begun.Add(1) == 1 {
			return context.DeadlineExceeded // the first program reaches its own limit
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Second): // a slow program that ends, far behind the limit of the stop
			return nil
		}
	}
	engine := started(t, h)

	for item, cause := range map[string]string{"21": "one", "22": "two", "23": "three", "24": "four"} {
		require.Error(t, runFlowText(t, engine, item, "def main(item):\n    fail(\"cause "+cause+"\")\n"))
	}

	require.NoError(t, engine.Shutdown(t.Context()))
	assert.Equal(t, int32(2), begun.Load(), "the limit is over in the second program")

	held, err := ledger.Open(t.Context(), h.opts.Database, h.opts.StateDir)
	require.NoError(t, err)

	defer held.Close()

	assert.Len(t, pendingRuns(t, held), 3, "the next engine sends all but the one that reached its own limit")
}

func TestEndNotice_TheLimitOfAStopIsTheLongestNotifyTimeoutOfTheProjectsThatWait(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	limits := map[string]time.Duration{"short": 2 * time.Second, "long": 45 * time.Second, "unset": 0}
	h.facts = func(project string) model.Project {
		return model.Project{Name: project, Notify: notifyProgram, NotifyTimeout: limits[project]}
	}
	engine := h.engine(t)
	assert.Equal(t, 31*time.Second, engine.noticeLimit(), "no notice waits")

	for _, test := range []struct {
		project string
		want    time.Duration
	}{{"short", 3 * time.Second}, {"long", 46 * time.Second}, {"unset", 46 * time.Second}} {
		require.NoError(t, engine.ledger.AddNotice(t.Context(), ledger.Notice{Run: test.project, Project: test.project, Item: "12", At: time.Now()}))
		assert.Equal(t, test.want, engine.noticeLimit(), test.project)
	}

	engine.serving = true
	assert.Equal(t, 5*time.Second, engine.noticeLimit(), "beehest serve")
}

func TestEndNotice_ARowThatTheLedgerDoesNotDeleteIsSentOnceByThisEngine(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	engine := h.engine(t)

	require.Error(t, runFlowText(t, engine, testItem, noticeFailFlow))

	_, err := engine.ledger.DB().ExecContext(t.Context(), `CREATE TRIGGER keep BEFORE DELETE ON notices BEGIN SELECT RAISE(ABORT, 'kept'); END`)
	require.NoError(t, err)

	engine.sendNotices(0)
	engine.sendNotices(0)
	assert.Len(t, notifyRequests(h), 1)

	_, err = engine.ledger.DB().ExecContext(t.Context(), `DROP TRIGGER keep`)
	require.NoError(t, err)
	engine.sendNotices(0)
	assert.Len(t, notifyRequests(h), 1)
	assert.Empty(t, pendingRuns(t, engine.ledger))
}

func TestEndNotice_ATurnThatStillRunsIsNotJoinedByASecondOne(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	engine := h.engine(t)

	require.Error(t, runFlowText(t, engine, testItem, noticeFailFlow))

	engine.noticing.Store(true)
	engine.startNotices()
	require.NoError(t, engine.Shutdown(t.Context()), "a stop waits for each turn that began")
	assert.True(t, engine.noticing.Load(), "a second turn would clear the mark of the first one at its end")
	assert.Len(t, notifyRequests(h), 1, "the stop sends the notice")
}

func TestEndNotice_ARoundGivesOneNoticeAtItsLastPassWithTheCountsOfItsItems(t *testing.T) {
	t.Parallel()

	const file = `def worker(item):
    if item.id == "22":
        fail("the disk is full")
    if item.id == "23":
        wait(name = "ask", question = "Which one?")

def main(item):
    if round_pass().number == 0:
        spawn(items = ["21", "22", "23"], entry = "worker", name = "fan")
        next_pass()
`

	h := noticeHarness(t)
	h.items.byItem = map[string]map[string]string{"22": {"id": "22"}, "23": {"id": "23"}}
	engine := h.engine(t)
	client := h.client(t, testVersion)

	require.NoError(t, runFlowText(t, engine, testRound, file))
	pollRunState(t, client, passID(testRoundBase, 1, 1), runDone)
	pollRunState(t, client, "item-21-r1", runDone)
	pollRunState(t, client, "item-22-r1", runFailed)
	waitOn(t, condition(func() bool { return len(notifyRequests(h)) == 1 }))

	engine.sendNotices(0)

	texts := noticeTexts(h)
	require.Len(t, texts, 3, "the question, the failed item and the round, and none for the run that asked for the next pass")
	assert.ElementsMatch(t, []string{"Which one?", "Round " + testRound + " ended: 1 done, 1 failed, 1 waiting. Run beehest status to see each item."}, []string{texts[0], roundText(texts)})
}

func TestEndNotice_APassThatHandsOverToTheNextOneGivesNoNotice(t *testing.T) {
	t.Parallel()

	const ask = `def main(item):
    number = round_pass().number
    if number < 2:
        wait(name = "ask", question = "Go on from %d?" % number)
    if number == 0:
        next_pass()
`

	h := noticeHarness(t)
	first, done, file := started(t, h), make(chan error, 1), writeFlow(t, ask)

	go func() {
		_, err := first.RunFile(testRound, testProject, file, modeOff())
		done <- err
	}()

	waitOn(t, condition(func() bool { return asks(first, testRoundRun) }))
	require.NoError(t, first.Shutdown(t.Context()))
	require.Error(t, receive(t, done), "the stop cuts the first pass")

	engine, client, pass := h.engine(t), h.client(t, testVersion), passID(testRoundBase, 1, 1)
	require.Equal(t, []string{testRoundRun}, pendingRuns(t, engine.ledger), "the cut left a row")
	require.NoError(t, client.Reply(testRound, Reply{Text: "go"}))
	waitOn(t, condition(func() bool { return asks(engine, pass) }))
	pollRunState(t, client, testRoundRun, runDone)
	engine.sendNotices(0)
	assert.Empty(t, roundText(noticeTexts(h)), "the round goes on in its next pass")
	assert.Empty(t, pendingRuns(t, engine.ledger))

	require.NoError(t, client.Reply(testRound, Reply{Text: "go"}))
	pollRunState(t, client, pass, runDone)
	engine.sendNotices(0)
	assert.Contains(t, roundText(noticeTexts(h)), "Round "+testRound+" ended: ")
}

// asks reports whether the run waits for an answer.
func asks(engine *Engine, id string) bool {
	question, _, err := engine.asClient().waitOf(id)

	return err == nil && question != ""
}

func TestEndNotice_APassThatAStepStopsAfterItAskedForTheNextOneGivesNoNotice(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if request.Run[0] == "check" {
			return CommandOutput{RC: 3}, nil
		}

		return CommandOutput{}, nil
	}
	engine := h.engine(t)

	require.NoError(t, runFlowText(t, engine, testRound, "def main(item):\n    if round_pass().number == 0:\n        next_pass()\n        command(name = \"look\", run = [\"check\"], stop_on_rc = [3])\n"))
	pollRunState(t, h.client(t, testVersion), passID(testRoundBase, 1, 1), runDone)
	engine.sendNotices(0)

	texts := noticeTexts(h)
	require.Len(t, texts, 1, "only the last pass ends the round")
	assert.Contains(t, texts[0], "Round "+testRound+" ended: ")
}

// roundText is the one text about a round.
func roundText(texts []string) string {
	for _, text := range texts {
		if strings.HasPrefix(text, "Round ") {
			return text
		}
	}

	return ""
}

func TestEndNotice_AFailedPassGivesOneNoticeWithTheCauseTheCountsAndTheCommandsThatWork(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	engine := h.engine(t)
	client := h.client(t, testVersion)
	pass := passID(testRoundBase, 1, 1)

	require.NoError(t, runFlowText(t, engine, testRound, "def main(item):\n    if round_pass().number == 0:\n        next_pass()\n    else:\n        fail(\"no base\")\n"))
	pollRunState(t, client, pass, runFailed)
	engine.sendNotices(0)

	texts := noticeTexts(h)
	require.Len(t, texts, 1)
	assert.Contains(t, texts[0], "Round "+testRound+` failed: "`)
	assert.Contains(t, texts[0], "no base")
	assert.Contains(t, texts[0], "Its items: 0 done, 0 failed, 0 waiting. Run beehest cancel --run "+pass+" to end it, then run beehest run "+testRound+" to start again from the first step.")

	require.NoError(t, client.CancelRun(pass))
	require.NoError(t, runFlowText(t, engine, testRound, noticeDoneFlow))
}

func TestEndNotice_ARoundWhoseItemsCannotBeReadSaysSo(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	engine := h.engine(t)

	require.NoError(t, runFlowText(t, engine, testRound, noticeDoneFlow))
	_, err := engine.ledger.DB().ExecContext(t.Context(), `DROP TABLE round_items`)
	require.NoError(t, err)

	engine.sendNotices(0)
	assert.Equal(t, []string{"Round " + testRound + " ended: the items could not be counted. Run beehest status to see each item."}, noticeTexts(h))
}

func TestEndNotice_AStoreThatCannotBeReadKeepsTheNoticeForTheNextTurn(t *testing.T) {
	t.Parallel()

	var logged bytes.Buffer

	h := noticeHarness(t)
	engine := h.engineWith(t, func(e *Engine) { e.logger = newLogger(&logged, runRedactor(nil)) })

	require.Error(t, runFlowText(t, engine, testItem, noticeFailFlow))
	execStore(t, engine, `ALTER TABLE workflow_status RENAME COLUMN queue_name TO queue_away`)
	engine.sendNotices(0)

	counts := engine.roundCounts(ledger.Notice{Item: testRound, Round: roundWithItem(t, engine, testRun)})

	execStore(t, engine, `ALTER TABLE workflow_status RENAME COLUMN queue_away TO queue_name`)
	assert.Empty(t, notifyRequests(h))
	assert.Equal(t, "the items could not be counted", counts)

	engine.sendNotices(0)
	assert.Len(t, notifyRequests(h), 1)
	require.NoError(t, engine.Shutdown(t.Context()))
	assert.Contains(t, logged.String(), "read the runs of the notices")
}

func TestEndNotice_AnOpenItemWhoseQuestionCannotBeReadIsNotCounted(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	engine := h.engine(t)
	done, file := make(chan error, 1), writeFlow(t, notifyPlainWait)

	go func() {
		_, err := engine.RunFile("22", testProject, file, modeOff())
		done <- err
	}()

	waitOn(t, condition(func() bool { return len(notifyRequests(h)) == 1 }))

	row := ledger.Notice{Item: testRound, Round: roundWithItem(t, engine, "item-22-r1")}

	execStore(t, engine, `ALTER TABLE workflow_events RENAME TO events_away`)

	counts := engine.roundCounts(row)

	execStore(t, engine, `ALTER TABLE events_away RENAME TO workflow_events`)
	assert.Equal(t, "the items could not be counted", counts)
	require.NoError(t, h.client(t, testVersion).Reply("22", Reply{Text: "go"}))
	require.NoError(t, receive(t, done))
}

// roundWithItem opens a round that holds one item with this run and returns its number.
func roundWithItem(t *testing.T, engine *Engine, id string) int {
	t.Helper()

	number, err := engine.ledger.BeginRound(t.Context(), testRoundBase, "v1", "")
	require.NoError(t, err)
	require.NoError(t, engine.ledger.SetRoundItem(t.Context(), ledger.RoundItem{Base: testRoundBase, Round: number, Item: "22", Attempt: 1, Run: id, State: ledger.ItemRunning}))

	return number
}

func TestEndNotice_ALedgerWithNoTableLogsAndChangesNoResult(t *testing.T) {
	t.Parallel()

	var logged bytes.Buffer

	h := noticeHarness(t)
	engine := h.engineWith(t, func(e *Engine) { e.logger = newLogger(&logged, runRedactor(nil)) })
	_, err := engine.ledger.DB().ExecContext(t.Context(), `DROP TABLE notices`)
	require.NoError(t, err)

	require.ErrorContains(t, runFlowText(t, engine, testItem, noticeFailFlow), "the disk is full")
	engine.sendNotices(0)
	require.NoError(t, engine.Shutdown(t.Context()))
	assert.Contains(t, logged.String(), "cannot record the notice of a run that ended")
	assert.Contains(t, logged.String(), "cannot send the notices of the runs that ended")
}

func TestEndNotice_ARunThatEndsWhileTheEngineStopsKeepsItsRow(t *testing.T) {
	t.Parallel()

	engine := noticeHarness(t).engine(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	require.NoError(t, engine.recordNotice(ctx, testRun, ItemInput{Project: testProject, Item: testItem}))
	assert.Equal(t, []string{testRun}, pendingRuns(t, engine.ledger))
}

func TestEndNotice_TheEngineOfADryRunRecordsNoNotice(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	engine := h.engineWith(t, func(e *Engine) { e.walksOneRun = true })

	require.Error(t, runFlowText(t, engine, testItem, noticeFailFlow))
	assert.Empty(t, pendingRuns(t, engine.ledger))
}

func TestEndNotice_ACauseStaysOneQuotedLineWithNoSecretAndNoLoginOfAnAddress(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ cause, want string }{
		"lines and control characters": {"one\r\n\ttwo\x1b[31m\u202ethree", "one two [31m three"},
		"a quote":                      {`it broke". Run beehest cancel 12. "`, "it broke'. Run beehest cancel 12. '"},
		"a password":                   {"git push https://bob:s3cret@forge.test/x failed", "git push https://forge.test/x failed"},
		"a password with a slash":      {"open https://bob:s3/cret@forge.test/x", "open https://forge.test/x"},
		"a password with an at sign":   {"open https://bob:p@ss@forge.test/x", "open https://forge.test/x"},
		"at signs and a slash":         {"open https://bob:p@s/s@@forge.test/x", "open https://forge.test/x"},
		"a mail address as the user":   {"open https://bob@corp.test:s3/cret@forge.test/x", "open https://forge.test/x"},
		"a user with an at sign":       {"open https://bob@corp.test@forge.test/x", "open https://forge.test/x"},
		"a password with a control":    {"open https://bob:s3\x01cret@forge.test/x", "open https://forge.test/x"},
		"two addresses":                {"https://a:p@q@one.test/x and https://b:r@s@two.test/y", "https://one.test/x and https://two.test/y"},
		"a token as the user":          {"fetch https://tok@forge.test/x", "fetch https://forge.test/x"},
		"an address with no login":     {"fetch https://forge.test/@x", "fetch https://forge.test/@x"},
		"nothing":                      {" \n", "no cause was recorded"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.want, plainCause(test.cause))
		})
	}
}

func TestEndNotice_ALongForeignCauseWithASecretIsCutAndRedacted(t *testing.T) {
	t.Parallel()

	h := noticeHarness(t)
	secret := strings.Repeat("hunter2", noticeCauseLimit) // the cut of the cause falls inside it
	h.opts.Env = map[string]string{"MY_TOKEN": secret}
	engine := started(t, h)

	require.Error(t, runFlowText(t, engine, testItem, "def main(item):\n    fail(\"--exec\\n"+secret+" \" + \"x\" * 5000)\n"))
	require.NoError(t, engine.Shutdown(t.Context()))

	text := noticeTexts(h)[0]
	assert.NotContains(t, text, "hunter2")
	assert.NotContains(t, text, "\n")
	assert.Less(t, len([]rune(text)), noticeCauseLimit+150)
	assert.True(t, strings.HasPrefix(text, "Item "), "the text never looks like a flag")
}

func TestEndNotice_AProviderLimitGivesOneNoticeAfterTheLastWaitWithTheQuotedWordsOfTheProvider(t *testing.T) {
	t.Parallel()

	h := limitedHarness(t, limitReset)
	h.facts = notifyFacts(notifyProgram)
	inTurn(h, refusedByProvider(time.Time{}, 0))
	engine := started(t, h)

	_, err := engine.Run(testItem, testProject)
	require.ErrorContains(t, err, "stopped at the provider limit")
	require.Len(t, h.agents.seen(), overloadWaits+1, "each wait of the backoff is over")
	require.NoError(t, engine.Shutdown(t.Context()))

	texts := noticeTexts(h)
	require.Len(t, texts, 1, "a wait for a limit is no failure")
	assert.Contains(t, texts[0], "The provider said 'You exceeded your current quota.'")
	assert.Equal(t, 2, strings.Count(texts[0], `"`), "only the quotes of the notice")
	assert.True(t, strings.HasSuffix(texts[0], "Run beehest resume "+testItem+" to continue it from its last finished step."), texts[0])
}

func TestEndNotice_TheCommandOfAFailedRunNamesTheFlagThatItsResumeNeeds(t *testing.T) {
	t.Parallel()

	engine := &Engine{version: "v2"}

	for name, test := range map[string]struct{ version, run, cause, want string }{
		"plain":           {"v2", testRun, "x", "Run beehest resume 12 to continue it from its last finished step"},
		"another build":   {"v1", testRun, "x", "Run beehest resume 12 --on-this-build to continue it from its last finished step"},
		"a changed file":  {"v2", testRun, "y. Run beehest resume 12 --on-this-file", "Look at the workflow file, then run beehest resume 12 --on-this-file to continue it"},
		"both":            {"v1", testRun, "y. Run beehest resume 12 --on-this-file", "Look at the workflow file, then run beehest resume 12 --on-this-build --on-this-file to continue it"},
		"a pass":          {"v1", passID(testRoundBase, 1, 1), "x", "Run beehest cancel --run " + passID(testRoundBase, 1, 1) + " to end it, then run beehest run 12 to start again from the first step"},
		"file of another": {"v2", testRun, "Run beehest resume 13 --on-this-file", "Run beehest resume 12 to continue it from its last finished step"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			status := dbos.WorkflowStatus{ID: test.run, Status: dbos.WorkflowStatusError, ApplicationVersion: test.version}
			assert.Equal(t, test.want, engine.noticeStep(runEnd{row: ledger.Notice{Item: "12"}, run: run{Status: status}, state: runFailed, cause: test.cause}))
		})
	}
}

func TestEndNotice_TheGroupKeyLeavesOutOnlyTheIdsOfTheRunItself(t *testing.T) {
	t.Parallel()

	key := func(project, item, format string) string {
		id := "item-" + item + "-r1"

		return runEnd{row: ledger.Notice{Run: id, Project: project, Item: item}, state: runFailed, cause: fmt.Sprintf(format, id, item)}.groupKey()
	}

	const lost = "%s: the claim of item %s is gone"

	assert.Equal(t, key("p", "12", lost), key("p", "13", lost))
	assert.NotEqual(t, key("p", "12", lost), key("q", "13", lost), "another project")
	assert.NotEqual(t, key("p", "12", "%s exit %s"), key("p", "13", "%s exit %s"), "a number that is no id of the run")
	assert.NotEqual(t, key("p", "12", lost), key("p", "12", lost+" again"), "another cause")

	long := lost + strings.Repeat(" and more", noticeCauseLimit)
	assert.NotEqual(t, key("p", "12", long), key("p", "12", long+" again"), "causes that differ only after the part that a notice shows")
}

func TestEndNotice_ARoundThatSpawnedNothingHasNoRoundNumberAndNoError(t *testing.T) {
	t.Parallel()

	round, err := noticeHarness(t).engine(t).openRoundOf(t.Context(), testRound)
	require.NoError(t, err)
	assert.Zero(t, round)
}

func TestEndNotice_AStepThatStoppedARunAndPrintedNothingLeavesNoColonAtTheEnd(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "the step command:look#1 ended with 3", stopCause(Stopped{Step: "command:look#1", RC: 3, Output: " \n"}))
	assert.Equal(t, "the step command:look#1 ended with 3: no", stopCause(Stopped{Step: "command:look#1", RC: 3, Output: "no"}))
}

func TestEndNotice_AnItemOfTheRoundCountsUnderTheStateOfItsRun(t *testing.T) {
	t.Parallel()

	engine := noticeHarness(t).engine(t)

	for want, status := range map[string]dbos.WorkflowStatus{
		string(runDone):      {},
		string(runFailed):    {ID: "a", Status: dbos.WorkflowStatusMaxRecoveryAttemptsExceeded},
		string(runCancelled): {ID: "b", Status: dbos.WorkflowStatusCancelled},
		string(runQueued):    {ID: "c", Status: dbos.WorkflowStatusEnqueued},
	} {
		got, err := engine.itemWord(status)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
}

func TestEndNotice_TheCountsNameAnotherStateOnlyWhenAnItemIsInIt(t *testing.T) {
	t.Parallel()

	engine := noticeHarness(t).engine(t)

	require.Error(t, runFlowText(t, engine, "21", noticeFailFlow))
	require.NoError(t, engine.asClient().Cancel("21"))

	assert.Equal(t, "0 done, 0 failed, 0 waiting, 1 "+string(runCancelled), engine.roundCounts(ledger.Notice{Item: testRound, Round: roundWithItem(t, engine, "item-21-r1")}))
}
