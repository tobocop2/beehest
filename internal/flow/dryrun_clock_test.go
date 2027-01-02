package flow

import (
	"bytes"
	"context"
	"math"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/step"
)

// callModule is a module with one builtin per name. Each call of the builtin runs its function.
func callModule(calls map[string]func()) step.Module {
	module := step.Module{Name: "calls"}

	for name, call := range calls {
		module.Builtins = append(module.Builtins, step.Builtin{
			Name: name,
			Call: func(step.Call, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
				call()

				return starlark.None, nil
			},
		})
	}

	return module
}

func TestDryRun_AMachineThatNeedsMoreTimeInOneOfTwoRunsChangesNoText(t *testing.T) {
	t.Parallel()

	file := dryFile(t, `def main(item):
    now()
    work()
    recv(topic = "done", timeout = "10m", name = "got")
    wait(name = "ask", question = "Go?", timeout = "10m")
    fail("AT " + now())
`)

	text := func(work func()) string {
		var out bytes.Buffer

		modules := append(flowModules(), callModule(map[string]func(){"work": work}))
		require.Error(t, DryRun(t.Context(), modules, file, "12", nil, &out))

		return out.String()
	}

	quick := text(func() {})
	slow := text(func() { time.Sleep(1100 * time.Millisecond) })

	assert.Contains(t, quick, "AT 2030-01-02T03:24:05Z")
	assert.Equal(t, quick, slow)
}

func TestDryRun_NowMovesByEachWaitThatEndsOnItsDeadlineAndByNoAnsweredOne(t *testing.T) {
	t.Parallel()

	out, err := dryWithFixture(t, `def main(item):
    sleep("1h", name = "nap")
    wait(name = "ask", question = "Go?", timeout = "10m")
    recv(topic = "done", timeout = "1m", name = "late")
    wait(name = "told", question = "Go?", timeout = "3h")
    recv(topic = "done", timeout = "3h", name = "got")
    fail("AT " + now())
`, `{"wait:told": {"answer": "go"}, "recv:got": {"value": "x"}}`)

	require.Error(t, err)
	assert.Contains(t, out, "AT 2030-01-02T04:15:05Z")
}

// A child that stays open until the parent ends its waits makes each wait on it end at its deadline.
func TestDryRun_AWaitOnAnOpenChildEndsOnItsDeadlineAndMovesTheClockByIt(t *testing.T) {
	t.Parallel()

	file := dryFile(t, `def child(item):
    hold()

def main(item):
    runs = spawn(items = ["21"], entry = "child", name = "fan")
    first = first_of(runs = runs, timeout = "1s", name = "first")
    one = now()
    got = stream(runs.runs[0], timeout = "1s", name = "watch")
    two = now()
    late = gather(runs, timeout = "1s", on_timeout = "return", name = "late", failure = "return")
    three = now()
    let_go()
    gather(runs, timeout = "1h", name = "end", failure = "return")
    fail("AT %s %s %s | %s %s %s | %s" % (one, two, three, first.kind, got.ended, late.results[0].open, now()))
`)
	released := make(chan struct{})

	var out bytes.Buffer

	modules := append(flowModules(), callModule(map[string]func(){"hold": func() { <-released }, "let_go": func() { close(released) }}))
	require.Error(t, DryRun(t.Context(), modules, file, "12", nil, &out))

	assert.Contains(t, out.String(), "AT 2030-01-02T03:04:06Z 2030-01-02T03:04:07Z 2030-01-02T03:04:08Z | timer False True | 2030-01-02T03:04:08Z")

	for step, deadline := range map[string]string{"first_of:first#1": "1893553446000", "stream:watch#1": "2030-01-02T03:04:07Z", "gather:late#1": "1893553448000"} {
		assert.Regexp(t, regexp.QuoteMeta(step+deadlineSuffix)+": .*"+deadline, out.String(), "the recorded deadline counts from the clock of the run")
	}
}

// dryOnClock is DryRun on a machine whose clock set changes. It returns the text of the dry run.
func dryOnClock(ctx context.Context, t *testing.T, modules []step.Module, file, item string, set func(*clock), options ...DryOption) (string, error) {
	t.Helper()

	var out bytes.Buffer

	chosen, err := startDry(&out, item, options)
	require.NoError(t, err)

	root := t.TempDir()
	opts := Options{StateDir: filepath.Join(root, "state"), Version: "dry-run", MaxConcurrent: minMaxConcurrent, MaxReviewConcurrent: minMaxConcurrent, Modules: modules}

	deps, err := dryPrepare(ctx, modules, root, item, file, chosen)
	require.NoError(t, err)

	set(&deps.Clock)

	err = dryReport(ctx, opts, deps, item, file, chosen, &out)

	return strings.ReplaceAll(out.String(), root, "/root"), err
}

// Each reading of the machine clock is one hour after the last one, so each turn of a wait is over at its first look, and a wait of 65 minutes needs no time.
// A first_of whose turns do not move the clock of the run has no last turn. Its child ends at a reading that a right run never reaches, so the test fails and does not hang.
func TestDryRun_AWaitOfMoreThanOneTurnEndsAtItsDeadline(t *testing.T) {
	t.Parallel()

	const (
		spawnChild      = `runs = spawn(items = ["21"], entry = "child", name = "fan")` + "\n    "
		endlessReadings = 3000
	)

	cases := map[string]string{
		"first_of on an empty topic":   spawnChild + `first_of(runs = runs, topics = ["go"], timeout = "65m", name = "w")`,
		"first_of on an open child":    spawnChild + `first_of(runs = runs, timeout = "65m", name = "w")`,
		"stream of an open child":      spawnChild + `stream(runs.runs[0], timeout = "65m", name = "w")`,
		"gather of an open child":      spawnChild + `gather(runs, timeout = "65m", on_timeout = "return", name = "w", failure = "return")`,
		"recv":                         `recv(topic = "go", timeout = "65m", name = "w")`,
		"wait for the owner":           `wait(name = "w", question = "Go?", timeout = "65m")`,
		"wait for people on the forge": `wait(name = "w", question = "Go?", to = ["ana"], via = 1, timeout = "65m", remind = [0.5])`,
		"sleep":                        `sleep("65m", name = "w")`,
		"a loop on now":                "until = now()[:11] + \"04:09:05Z\"\n    for n in range(100):\n        if now() >= until:\n            break\n        sleep(\"1m\", name = \"w\")",
	}

	for name, call := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			released := make(chan struct{})
			release := sync.OnceFunc(func() { close(released) })
			modules := append(flowModules(), callModule(map[string]func(){"hold": func() { <-released }, "let_go": release}))
			file := dryFile(t, "def child(item):\n    hold()\n\ndef main(item):\n    "+call+"\n    let_go()\n    fail(\"AT \" + now())\n")

			var readings atomic.Int64

			out, err := dryOnClock(t.Context(), t, modules, file, "12", func(c *clock) {
				c.Reading = func() time.Time {
					n := readings.Add(1)
					if n == endlessReadings {
						release()
					}

					return dryNow().Add(time.Duration(n) * time.Hour)
				}
			})

			require.Error(t, err)
			assert.Contains(t, out, "AT 2030-01-02T04:09:05Z")
			assert.Less(t, readings.Load(), int64(endlessReadings), "the wait had no last turn")
		})
	}
}

// The two machines are one year apart, so a step that records the clock of its machine prints another text on each of them. The folder of a dry run and the ids of its executions are
// random names, so the comparison leaves them out.
func TestDryRun_TwoMachinesWithDifferentClocksPrintTheSameText(t *testing.T) {
	t.Parallel()

	type walk struct {
		file, item string
		options    []DryOption
	}

	body := func(text string) walk {
		return walk{file: dryFile(t, "def main(item):\n    "+strings.ReplaceAll(text, "\n", "\n    ")+"\n"), item: "12"}
	}

	cases := map[string]walk{
		"a write with no check":        body(`write(run = ["push"], name = "w")`),
		"a write with an undo":         body(`write(run = ["push"], undo = ["drop"], name = "w")`),
		"a write with a check":         body(`write(run = ["push"], read_back = ["check"], name = "w")`),
		"a gate and its merge":         body(dryHead + dryMergeOver),
		"a hand-off":                   body(dryHead + `hand_off(prs = members, base = "main", repo = "o/r", ` + ownWork + `name = "b")`),
		"the pipeline of the example":  {file: dryRoundFile, item: "12", options: []DryOption{dryPipeline, dryRound}},
		"a round of the example":       {file: dryRoundFile, item: "round/integration", options: []DryOption{dryRound}},
		"a later pass of that round":   {file: dryRoundFile, item: "round/integration", options: []DryOption{dryRound, WithPass(1)}},
		"now before and after a sleep": body(`now()` + "\n" + `sleep("1h", name = "nap")` + "\n" + `now()`),
	}

	for step, walked := range dryWalked {
		cases[step] = body(walked.body)
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			on := func(years int) string {
				later := func(m *clock) { m.Now = func() time.Time { return time.Now().AddDate(years, 0, 0) } }

				out, err := dryOnClock(t.Context(), t, flowModules(), c.file, c.item, later, c.options...)
				require.NoError(t, err, out)

				return regexp.MustCompile(`"execution":"\w+`).ReplaceAllString(out, `"execution":"ID`)
			}

			assert.Equal(t, on(65), on(66))
		})
	}
}

// The end notice of a gathered child is still in the inbox, so first_of takes its short turns. Each one brings it nearer to its deadline.
func TestDryRun_AFirstOfAfterAGatherReachesItsDeadlineInItsShortTurns(t *testing.T) {
	t.Parallel()

	file := dryFile(t, `def child(item):
    pass

def main(item):
    gather(spawn(items = ["21"], entry = "child", name = "fan"), name = "all", failure = "return")
    first_of(topics = ["go"], timeout = "2s", name = "w")
    fail("AT " + now())
`)

	var out bytes.Buffer

	require.Error(t, DryRun(t.Context(), flowModules(), file, "12", nil, &out))
	assert.Contains(t, out.String(), "AT 2030-01-02T03:04:07Z")

	// Two seconds hold eight turns of a quarter of a second. One look comes before the notice.
	assert.LessOrEqual(t, strings.Count(out.String(), "first_of:w#1.look"), 9, out.String())
}

// The first_of has no timeout, so it takes turns until the child ends, and the child ends after some turns.
func TestDryRun_AWaitThatAChildEndsDoesNotMoveTheClock(t *testing.T) {
	t.Parallel()

	file := dryFile(t, `def child(item):
    hold()

def main(item):
    runs = spawn(items = ["21"], entry = "child", name = "fan")
    first = first_of(runs = runs, name = "w")
    one = now()
    got = stream(runs.runs[0], timeout = "65m", name = "watch")
    fail("AT %s %s | %s %s" % (one, now(), first.kind, got.ended))
`)

	// The child ends 200 readings after its start. A turn reads the clock a few times, and the engine once a second beside it.
	var readings, last atomic.Int64

	last.Store(math.MaxInt64)

	released := make(chan struct{})
	release := sync.OnceFunc(func() { close(released) })
	modules := append(flowModules(), callModule(map[string]func(){"hold": func() {
		last.Store(readings.Load() + 200)
		<-released
	}}))

	out, err := dryOnClock(t.Context(), t, modules, file, "12", func(c *clock) {
		c.Reading = func() time.Time {
			n := readings.Add(1)
			if n >= last.Load() {
				release()
			}

			return dryNow().Add(time.Duration(n) * time.Hour)
		}
	})

	require.Error(t, err)
	assert.Contains(t, out, "first_of:w#1.look3", "control: the call took turns before the child ended")
	assert.Contains(t, out, "AT 2030-01-02T03:04:05Z 2030-01-02T03:04:05Z | run True")
}

func TestDryRun_SleepsOfManyYearsDoNotTurnTheClockBack(t *testing.T) {
	t.Parallel()

	out, err := dryWithFixture(t, "def main(item):\n    for n in range(3):\n        sleep(\"876000h\", name = \"long\")\n        sleep(\"876000h\", name = \"longer\")\n    fail(\"AT \" + now())\n", "{}")

	require.Error(t, err)
	assert.Contains(t, out, "AT "+dryNow().Add(876000*time.Hour).Add(876000*time.Hour).Add(876000*time.Hour).Add(876000*time.Hour).Add(876000*time.Hour).Add(876000*time.Hour).Format(time.RFC3339))
}

// Each reading of the machine clock is on a full hour. A run that added its waits of one minute to that clock would return another minute.
func TestNow_ARealRunReadsTheMachineClockAndNotItsWaits(t *testing.T) {
	t.Parallel()

	var readings atomic.Int64

	start := time.Date(2026, time.May, 4, 3, 0, 0, 0, time.UTC)
	engine := newHarness(t).engineWith(t, func(e *Engine) {
		e.deps.Clock.Reading = func() time.Time { return start.Add(time.Duration(readings.Add(1)) * time.Hour) }
	})

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow(`recv(topic = "go", timeout = "1m", name = "late")
first_of(topics = ["go"], timeout = "1m", name = "first")
fail("AT " + now())`)), modeOff())

	require.Error(t, err)
	assert.Regexp(t, `AT 2026-05-\d\dT\d\d:00:00Z`, err.Error())
}
