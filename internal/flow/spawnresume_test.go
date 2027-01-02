package flow

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// workRuns counts the runs of the work command of each item. The first run of item 21 fails, and the first run of item 22 hangs until a cancel cuts it off.
type workRuns struct {
	mu    sync.Mutex
	count map[string]int
	job   cutOnce
}

func (w *workRuns) before(ctx context.Context, request CommandRequest) error {
	switch request.Run[0] {
	case "hold":
		return w.job.started(ctx)
	case "work":
	default:
		return nil
	}

	w.mu.Lock()
	w.count[request.Item]++
	first := w.count[request.Item] == 1
	w.mu.Unlock()

	switch {
	case request.Item == "22":
		return w.job.run(ctx)
	case request.Item == "21" && first:
		return errFake
	}

	return nil
}

func (w *workRuns) of(item string) int {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.count[item]
}

const spawnWorker = `def worker(item):
    command(name = "work", run = ["work"])

`

// spawnRounds are rounds whose item 21 fails while item 22 is open.
var spawnRounds = map[string]string{
	"one spawn call": spawnWorker + `def main(item):
    fan = spawn(items = ["21", "22"], entry = "worker", name = "fan")
    command(name = "hold", run = ["hold"])
    gather(fan.runs, failure = "raise", name = "fan")
`,
	"one spawn call for each item": spawnWorker + `def main(item):
    a = spawn(items = ["21"], entry = "worker", name = "a")
    b = spawn(items = ["22"], entry = "worker", name = "b")
    command(name = "hold", run = ["hold"])
    gather(a.runs + b.runs, failure = "raise", name = "fan")
`,
}

// newWorkRuns gives a harness whose work commands are counted.
func newWorkRuns(t *testing.T, places int) (*harness, *workRuns) {
	t.Helper()

	h := newHarness(t)
	h.opts.MaxConcurrent = places
	works := &workRuns{count: map[string]int{}}
	h.commands.before = works.before

	return h, works
}

// attempts counts the runs of the item in the store.
func attempts(t *testing.T, engine *Engine, item string) int {
	t.Helper()

	runs, err := attemptsOf(engine.store(), item)
	require.NoError(t, err)

	return len(runs)
}

func TestSpawnResume_ARoundGoesOnWithTheOpenRunsOfItsOwnItems(t *testing.T) {
	t.Parallel()

	for form, text := range spawnRounds {
		for name, places := range map[string]int{"one place": 1, "two places": 2} {
			onStores(t, form+", "+name, places, func(t *testing.T, on func(*harness)) {
				t.Helper()

				h, works := newWorkRuns(t, places)
				on(h)

				file := writeFlow(t, text)
				engine := h.engine(t)

				_, err := engine.RunFile(testItem, testProject, file, modeOff())
				require.ErrorContains(t, err, "did not finish")
				waitOn(t, condition(func() bool { h.tick(t); return works.job.ended.Load() }))
				require.NoError(t, h.client(t, testVersion).Resume(testItem))

				last := acc933Last(t, engine, run.terminal)
				require.Equal(t, runDone, stateOf(last.Status.Status), "error: %v", last.Status.Error)

				for _, item := range []string{"21", "22"} {
					assert.Equal(t, dbos.WorkflowStatusSuccess, childStatus(t, engine, item), "item %s", item)
					assert.Equal(t, 1, attempts(t, engine, item), "item %s goes on in its own run", item)
					assert.Equal(t, 2, works.of(item), "item %s", item)
				}
			})
		}
	}
}

// busyPicks is a pool that records, for each pick of an item, the logins that the pick was told are busy.
type busyPicks struct {
	fakeLogins

	mu   *sync.Mutex
	busy map[string][][]string
}

func (p busyPicks) Pick(ctx context.Context, project, item string, busy []string, overCap bool) (string, error) {
	p.mu.Lock()
	p.busy[item] = append(p.busy[item], busy)
	p.mu.Unlock()

	return p.fakeLogins.Pick(ctx, project, item, busy, overCap)
}

func TestSpawnResume_ARunThatGoesOnCountsOnceForItsLogin(t *testing.T) {
	t.Parallel()

	h, _ := newWorkRuns(t, 3)
	h.opts.PerLogin = 2
	picks := busyPicks{fakeLogins: fakeLogins{login: testLogin, byItem: map[string]string{"22": "login-22"}}, mu: &sync.Mutex{}, busy: map[string][][]string{}}
	// Item 9 ends before the resume, so the resumed call starts a new run of it beside the open run of item 22.
	file := writeFlow(t, spawnWorker+`def main(item):
    a = spawn(items = ["21"], entry = "worker", name = "a")
    b = spawn(items = ["22", "9"], entry = "worker", again = True, name = "b")
    command(name = "hold", run = ["hold"])
    gather(b.runs[1:], failure = "raise", name = "nine")
    gather(a.runs + b.runs, failure = "raise", name = "fan")
`)
	engine := h.engineWith(t, func(e *Engine) { e.deps.Logins = picks })

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.ErrorContains(t, err, "did not finish")
	require.NoError(t, h.client(t, testVersion).Resume(testItem))

	last := acc933Last(t, engine, run.terminal)
	require.Equal(t, runDone, stateOf(last.Status.Status), "error: %v", last.Status.Error)

	picks.mu.Lock()
	defer picks.mu.Unlock()

	require.Len(t, picks.busy["9"], 2)
	assert.Empty(t, picks.busy["9"][1], "the open run of item 22 holds its login once, below the limit of two")
}

// reopenOrders are the places of item 22, whose run opens again, and of item 9, which gets a new run, in the calls of the script.
var reopenOrders = map[string]string{
	"the run that opens again is first in the call": `    both = spawn(items = ["22", "9"], entry = "worker", again = True, name = "b").runs
    nine, rest = both[1:], both[:1]
`,
	"the run that opens again is last in the call": `    both = spawn(items = ["9", "22"], entry = "worker", again = True, name = "b").runs
    nine, rest = both[:1], both[1:]
`,
	"the run that opens again is in a later call": `    nine = spawn(items = ["9"], entry = "worker", again = True, name = "b").runs
    rest = spawn(items = ["22"], entry = "worker", again = True, name = "c").runs
`,
}

// The raise cancels item 22, and the resumed run opens it again after the plan of its call. Until then the store lists no open run with its login.
func TestSpawnResume_AnEndedRunThatOpensAgainCountsForItsLogin(t *testing.T) {
	t.Parallel()

	for name, calls := range reopenOrders {
		// onStores adds Postgres only to a row of one place.
		onStores(t, name, 1, func(t *testing.T, on func(*harness)) {
			t.Helper()

			h, works := newWorkRuns(t, 3)
			on(h)

			h.opts.PerLogin = 1
			picks := busyPicks{fakeLogins: fakeLogins{login: testLogin, byItem: map[string]string{"22": "login-22"}}, mu: &sync.Mutex{}, busy: map[string][][]string{}}
			file := writeFlow(t, spawnWorker+`def main(item):
    a = spawn(items = ["21"], entry = "worker", name = "a")
`+calls+`    command(name = "hold", run = ["hold"])
    gather(nine, failure = "raise", name = "nine")
    gather(a.runs + nine + rest, failure = "raise", name = "fan")
`)
			engine := h.engineWith(t, func(e *Engine) { e.deps.Logins = picks })

			_, err := engine.RunFile(testItem, testProject, file, modeOff())
			require.ErrorContains(t, err, "did not finish")
			waitOn(t, condition(func() bool { h.tick(t); return works.job.ended.Load() }))
			require.NoError(t, h.client(t, testVersion).Resume(testItem))

			last := acc933Last(t, engine, run.terminal)
			require.Equal(t, runDone, stateOf(last.Status.Status), "error: %v", last.Status.Error)
			assert.Equal(t, 1, attempts(t, engine, "22"), "item 22 goes on in its own run")

			picks.mu.Lock()
			defer picks.mu.Unlock()

			require.Len(t, picks.busy["9"], 2)
			assert.Contains(t, picks.busy["9"][1], "login-22", "item 22 opens again with its login")
		})
	}
}

func TestSpawnResume_ASecondSpawnOfAnOpenItemIsStillRefused(t *testing.T) {
	t.Parallel()

	h, works := newWorkRuns(t, 2)
	file := writeFlow(t, spawnWorker+`def main(item):
    a = spawn(items = ["22"], entry = "worker", name = "a")
    command(name = "hold", run = ["hold"])
    spawn(items = ["22"], entry = "worker", name = "b")
`)
	engine := h.engine(t)

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.ErrorContains(t, err, "item 22 has an open run")
	assert.Equal(t, int32(1), works.job.runs.Load(), "the run of the first call is the one run")
}

func TestSpawnResume_ASpawnOfAnItemWithAnOpenRestartedRunIsStillRefused(t *testing.T) {
	t.Parallel()

	h, _ := newWorkRuns(t, 3)
	job, tries := &cutOnce{}, &atomic.Int32{}
	// The first run of item 21 fails, and its restarted run stays open. Item 22 ends after that run started, so first_of returns it.
	h.commands.before = func(ctx context.Context, request CommandRequest) error {
		switch {
		case request.Item == "22":
			return job.started(ctx)
		case tries.Add(1) == 1:
			return errFake
		}

		return job.run(ctx)
	}
	file := writeFlow(t, spawnWorker+`def main(item):
    fan = spawn(items = ["21", "22"], entry = "worker", retries = 1, name = "fan")
    first_of(runs = fan.runs)
    spawn(items = ["21"], entry = "worker", name = "again")
`)
	engine := h.engine(t)

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.ErrorContains(t, err, "item 21 has an open run")
	assert.Equal(t, 2, attempts(t, engine, "21"), "the restarted run is the last one")
}

// No engine of this build starts a run that another build stored, so a spawn that took it back would wait for it for ever. The refusal names the way out.
func TestSpawnResume_AnOpenRunOfAnotherBuildIsStillRefused(t *testing.T) {
	t.Parallel()

	h, _ := newWorkRuns(t, 3)
	// The raise of the first gather fails the round, and the run of the second spawn call stays open.
	file := writeFlow(t, spawnWorker+`def main(item):
    a = spawn(items = ["21"], entry = "worker", name = "a")
    b = spawn(items = ["22"], entry = "worker", name = "b")
    command(name = "hold", run = ["hold"])
    gather(a.runs, failure = "raise", name = "first")
    gather(b.runs, failure = "raise", name = "second")
`)
	engine := h.engine(t)

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.ErrorContains(t, err, "did not finish")
	require.Equal(t, dbos.WorkflowStatusPending, childStatus(t, engine, "22"))
	require.NoError(t, engine.Shutdown(t.Context()))
	require.NoError(t, h.client(t, otherBuild).ResumeOnThisBuild(testItem))

	h.opts.Version = otherBuild
	last := acc933Last(t, h.engine(t), run.terminal)
	require.Equal(t, runFailed, stateOf(last.Status.Status))
	assert.ErrorContains(t, last.Status.Error, "has an open run")
}

func TestSpawnResume_OnOpenReplaceOpensTheEndedRunOfTheItemAgain(t *testing.T) {
	t.Parallel()

	h, works := newWorkRuns(t, 2)
	file := writeFlow(t, spawnWorker+`def main(item):
    a = spawn(items = ["21"], entry = "worker", name = "a")
    b = spawn(items = ["22"], entry = "worker", on_open = "replace", name = "b")
    command(name = "hold", run = ["hold"])
    gather(a.runs + b.runs, failure = "raise", name = "fan")
`)
	engine := h.engine(t)

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.ErrorContains(t, err, "did not finish")
	waitOn(t, condition(func() bool { h.tick(t); return works.job.ended.Load() }))
	require.NoError(t, h.client(t, testVersion).Resume(testItem))

	last := acc933Last(t, engine, run.terminal)
	require.Equal(t, runDone, stateOf(last.Status.Status), "error: %v", last.Status.Error)
	assert.Equal(t, 1, attempts(t, engine, "22"), "the resumed spawn call finds an ended run and no open one, so there is nothing to replace")
}

func TestSpawnResume_AnOpenRunThatAUserStartedIsStillRefused(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.opts.MaxConcurrent = 2
	started, release := make(chan struct{}), make(chan struct{})

	var once, first sync.Once

	finish := sync.OnceFunc(func() { close(release) })

	// A cancel does not cut off a plain command, so the command of the user's run waits for the test.
	h.commands.before = func(_ context.Context, request CommandRequest) error {
		var err error

		switch request.Run[0] {
		case "between":
			once.Do(func() { err = errFake })
		case "work":
			first.Do(func() { close(started) })
			<-release
		}

		return err
	}
	file := writeFlow(t, spawnWorker+`def main(item):
    command(name = "between", run = ["between"])
    fan = spawn(items = ["22"], entry = "worker", name = "fan")
    gather(fan.runs, name = "fan", failure = "return")
`)
	users := writeFlow(t, `def main(item):
    command(name = "work", run = ["work"])
`)
	engine := h.engine(t)
	// The engine stops only after the command of the user's run ended, also when the test fails before its end.
	t.Cleanup(finish)

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.ErrorContains(t, err, errFake.Error())

	ended := make(chan error, 1)
	go func() {
		_, err := engine.RunFile("22", testProject, users, modeOff())
		ended <- err
	}()

	receive(t, started)
	require.NoError(t, h.client(t, testVersion).Resume(testItem))

	last := acc933Last(t, engine, run.terminal)
	require.Error(t, last.Status.Error)
	assert.Contains(t, last.Status.Error.Error(), "item 22 has an open run")

	finish()
	require.NoError(t, receive(t, ended))
}

func TestSpawnResume_ARunThatAPersonCanceledGetsANewAttempt(t *testing.T) {
	t.Parallel()

	h, works := newWorkRuns(t, 2)
	held, release := make(chan struct{}), make(chan struct{})

	var once sync.Once

	h.commands.before = func(ctx context.Context, request CommandRequest) (err error) {
		if request.Item == "9" {
			once.Do(func() {
				close(held)
				<-ctx.Done()

				err = ctx.Err()
			})

			return err
		}

		if request.Item == "21" {
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}

		return works.before(ctx, request)
	}
	// Item 21 fails after the cancel of item 9. The resume goes back to the start of item 21, so it plans the spawn of item 9 again.
	// The first gather waits for item 21 alone, so the canceled run of item 9 does not raise before item 21 failed.
	file := writeFlow(t, spawnWorker+`def main(item):
    a = spawn(items = ["21"], entry = "worker", name = "a")
    b = spawn(items = ["9"], entry = "worker", name = "b")
    gather(a.runs, failure = "raise", name = "first")
    gather(b.runs, failure = "raise", name = "second")
`)
	engine := h.engine(t)

	ran := make(chan error, 1)
	go func() {
		_, err := engine.RunFile(testItem, testProject, file, modeOff())
		ran <- err
	}()

	<-held
	require.NoError(t, h.client(t, testVersion).Cancel("9"))
	waitOn(t, condition(func() bool { h.tick(t); return childStatus(t, engine, "9") == dbos.WorkflowStatusCancelled }))
	close(release)
	require.ErrorContains(t, receive(t, ran), "item 21 did not finish")
	require.NoError(t, h.client(t, testVersion).Resume(testItem))

	last := acc933Last(t, engine, run.terminal)
	require.Equal(t, runDone, stateOf(last.Status.Status), "error: %v", last.Status.Error)
	assert.Equal(t, 2, attempts(t, engine, "9"), "the canceled run stays canceled, and the spawn starts the next one")
}
