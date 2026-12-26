package flow

import (
	"bytes"
	"regexp"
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
    late = gather(runs, timeout = "1s", on_timeout = "return", name = "late")
    three = now()
    let_go()
    gather(runs, timeout = "1h", name = "end")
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
