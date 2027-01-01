package flow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/require"
)

// stillEvery is the time between two looks of a kill test at the steps of its runs.
const stillEvery = time.Minute

// dumpWhenStill logs the state of the runs of the engine once, when they record no step between two looks. A run of a kill test stood still once, and its log did not say where.
// The caller calls stop before the test ends.
func dumpWhenStill(t *testing.T, engine *Engine) (stop func()) {
	t.Helper()

	ticker := time.NewTicker(stillEvery)
	end := watchStill(engine, ticker.C, func(text string) { t.Log(text) })

	return func() {
		ticker.Stop()
		end()
	}
}

// watchStill looks at the steps at each tick, and says the state of the runs once when the count did not change since the last look. The returned call ends the watch and waits for its end.
func watchStill(engine *Engine, ticks <-chan time.Time, say func(string)) (stop func()) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(engine.ctx))
	ended := make(chan struct{})

	go func() {
		defer close(ended)

		for last := -1; ; {
			select {
			case <-ctx.Done():
				return
			case <-ticks:
			}

			count, text := runsState(engine)
			if count == last {
				say(fmt.Sprintf("STILL: no run recorded a step since the last look\n%s%s%s", text, ownersState(engine.dir), goroutineStacks()))

				return
			}

			last = count
		}
	}()

	return func() {
		cancel()
		<-ended
	}
}

// runsState is the count of the steps of all runs, and a line for each run with its row and its last step.
func runsState(engine *Engine) (int, string) {
	rows, err := dbos.ListWorkflows(engine.ctx, dbos.WithFilterLoadInput(false), dbos.WithFilterLoadOutput(false))

	var out strings.Builder

	fmt.Fprintf(&out, "%d runs, error %v\n", len(rows), err)

	count := 0

	for _, row := range rows {
		steps, err := dbos.GetWorkflowSteps(engine.ctx, row.ID)
		count += len(steps)
		last := "none"

		if len(steps) > 0 {
			step := steps[len(steps)-1]
			last = fmt.Sprintf("%d %s, started %s, ended %s", step.StepID, step.StepName, step.StartedAt, step.CompletedAt)
		}

		fmt.Fprintf(&out, "RUN %s %s build=%s queue=%s executor=%s attempts=%d ended=%s attributes=%v\n    last step: %s, error %v\n",
			row.ID, row.Status, row.ApplicationVersion, row.QueueName, row.ExecutorID, row.Attempts, row.CompletedAt, row.Attributes, last, err)
	}

	return count, out.String()
}

// ownersState names the runs whose claim token is in the state folder. It leaves the tokens out.
func ownersState(dir string) string {
	files, err := os.ReadDir(filepath.Join(dir, ownersDir))
	if errors.Is(err, os.ErrNotExist) {
		return "no claim tokens\n"
	}

	var out strings.Builder

	fmt.Fprintf(&out, "%d claim tokens, error %v\n", len(files), err)

	for _, file := range files {
		fmt.Fprintf(&out, "TOKEN %s\n", file.Name())
	}

	return out.String()
}

// TestWatchStill_RunsThatRecordNoStepAreDumpedOnce gives the watch two ticks with no step between them.
func TestWatchStill_RunsThatRecordNoStepAreDumpedOnce(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newFaultRig(t, base)
		ticks, said := make(chan time.Time), make(chan string, 1)
		stop := watchStill(rig.engine, ticks, func(text string) { said <- text })

		ticks <- time.Time{}

		ticks <- time.Time{}

		text := receive(t, said)

		stop()

		for _, want := range []string{"RUN " + testRun + " ERROR", "RUN " + childOne + " ERROR", "last step: ", "claim tokens", "goroutine "} {
			require.Contains(t, text, want)
		}
	})
}

// TestWatchStill_AWatchThatIsStoppedSaysNothing stops the watch after one tick.
func TestWatchStill_AWatchThatIsStoppedSaysNothing(t *testing.T) {
	t.Parallel()

	rig := newFaultRig(t, newAgentRig(t))
	ticks, said := make(chan time.Time), make(chan string, 1)
	stop := watchStill(rig.engine, ticks, func(text string) { said <- text })

	ticks <- time.Time{}

	stop()
	require.Empty(t, said)
}
