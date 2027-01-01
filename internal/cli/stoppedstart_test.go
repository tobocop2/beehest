//go:build unix

package cli_test

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/flow"
)

// stoppedRun is the text of a beehest run that was stopped.
const stoppedRun = "stopped before the item finished: run beehest run again to continue it"

// stoppedFailure is the failure of a step of a start that was stopped.
func stoppedFailure(t *testing.T) error {
	t.Helper()

	ctx, stop := context.WithCancel(t.Context())
	stop()

	return flow.StartFailure(ctx, errFake)
}

func TestRun_AStopDuringTheStartPrintsTheTextOfAStoppedRunAndNoErrorOfAStore(t *testing.T) {
	t.Parallel()

	for name, hold := range map[string]func(rig *flowRig, stop func(), failure error){
		"at the open of the client": func(rig *flowRig, stop func(), _ error) {
			rig.clientOf = func() error { stop(); return errFake }
		},
		"at the read of the open run": func(rig *flowRig, stop func(), _ error) {
			rig.clientOf = func() error { stop(); return nil }
			rig.steering.openErr = errFake
		},
		"at the look for an engine": func(rig *flowRig, stop func(), _ error) {
			rig.clientOf = func() error { stop(); return nil }
			rig.steering.runningErr = errFake
		},
		"at the check of the start": func(rig *flowRig, stop func(), _ error) {
			rig.clientOf = func() error { stop(); return nil }
			rig.steering.startRefusal = errFake
		},
		"at the client that joins another engine": func(rig *flowRig, stop func(), _ error) {
			rig.engineOf = func() error {
				rig.clientOf = func() error { stop(); return errFake }

				return flow.ErrStateBusy
			}
		},
		"at the open of the engine": func(rig *flowRig, stop func(), failure error) {
			rig.engineOf = func() error { stop(); return failure }
		},
		"at the launch": func(rig *flowRig, stop func(), failure error) {
			rig.runner.onLaunch, rig.runner.launchErr = stop, failure
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx, stop := context.WithCancel(t.Context())
			defer stop()

			rig := newRig(t)
			hold(rig, stop, stoppedFailure(t))

			code, _, stderr := rig.execute(ctx, "run", "12")

			assert.Equal(t, 1, code)
			assert.Equal(t, "beehest: "+stoppedRun+"\n", stderr)
		})
	}
}

// With no project named, beehest run opens the stores once more, to read the project of the open run.
func TestRun_AStopWhileItLooksForTheProjectPrintsTheTextOfAStoppedRun(t *testing.T) {
	t.Parallel()

	for name, failed := range map[string]struct{ open, read error }{
		"at the open of the client":   {open: errFake},
		"at the read of the open run": {read: errFake},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx, stop := context.WithCancel(t.Context())
			defer stop()

			rig := newRig(t)
			writeConfig(t, rig.dir, "projects/q.star", validProject)
			rig.clientOf = func() error { stop(); return failed.open }
			rig.steering.openErr = failed.read

			code, _, stderr := rig.execute(ctx, "run", "12")

			assert.Equal(t, 1, code)
			assert.Equal(t, "beehest: "+stoppedRun+"\n", stderr)
		})
	}
}

func TestRun_AStopDuringTheStartKeepsTheErrorOfAFailedCleanup(t *testing.T) {
	t.Parallel()

	const cleanup = "remove engine.info: permission denied"

	for name, hold := range map[string]func(rig *flowRig, failure error){
		"of the open": func(rig *flowRig, failure error) {
			rig.engineOf = func() error { return errors.Join(failure, errors.New(cleanup)) }
		},
		"of the stop after the launch": func(rig *flowRig, failure error) {
			rig.runner.launchErr, rig.runner.shutdownErr = failure, errors.New(cleanup)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newRig(t)
			hold(rig, stoppedFailure(t))

			code, _, stderr := rig.execute(t.Context(), "run", "12")

			assert.Equal(t, 1, code)
			assert.Contains(t, stderr, stoppedRun)
			assert.Contains(t, stderr, cleanup)
			assert.NotContains(t, stderr, errFake.Error())
		})
	}
}

func TestServe_ALaunchThatWasStoppedExitsZeroAndPrintsNothing(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.runner.launchErr = stoppedFailure(t)

	code, stdout, stderr := rig.execute(t.Context(), "serve")

	assert.Equal(t, 0, code)
	assert.Empty(t, stdout)
	assert.Empty(t, stderr)
	assert.Equal(t, 1, rig.runner.count(), "the engine shuts down")
}

func TestServe_ALaunchThatWasStoppedWithAFailedCleanupExitsOneAndNamesIt(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.runner.launchErr, rig.runner.shutdownErr = stoppedFailure(t), errors.New("remove engine.info: permission denied")

	code, _, stderr := rig.execute(t.Context(), "serve")

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "remove engine.info: permission denied")
}

func TestStart_ASecondInterruptDuringTheStopOfAStoppedLaunchExits130(t *testing.T) { //nolint:paralleltest // a signal reaches every running command
	for _, args := range [][]string{{"serve"}, {"run", "12"}} { //nolint:paralleltest // a signal reaches every running command
		t.Run(args[0], func(t *testing.T) {
			rig := newRig(t)
			rig.runner.launchErr = stoppedFailure(t)
			rig.runner.started = make(chan struct{})
			rig.runner.slow = make(chan struct{})

			t.Cleanup(func() { close(rig.runner.slow) })

			// main gives the command a context that the signal cancels, so the signal does not end the process.
			ctx, stop := signal.NotifyContext(t.Context(), os.Interrupt)
			defer stop()

			done := make(chan serveResult, 1)

			go func() {
				code, stdout, stderr := rig.execute(ctx, args...)
				done <- serveResult{code, stdout, stderr}
			}()

			waitFor(t, rig.runner.started, "Shutdown")
			signalSelf(t, syscall.SIGINT)

			select {
			case got := <-done:
				require.Equal(t, 130, got.code, got.stderr)
			case <-time.After(serveWait):
				t.Fatal("a second interrupt did not end the command")
			}

			assert.Equal(t, 1, rig.runner.count(), "the second interrupt does not call Shutdown again")
		})
	}
}
