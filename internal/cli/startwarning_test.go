package cli_test

import (
	"context"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
)

const startedRound = "round/integration/s1"

// spentRig is a rig whose one login is over its limit.
func spentRig(t *testing.T) *flowRig {
	t.Helper()

	rig := newRig(t)
	rig.logins = map[model.Agent]func(context.Context, model.Runner) model.Reading{"claude": sevenDayUse(93)}

	return rig
}

func TestResume_AStartOfARoundAgainWarnsAboutALoginAtItsLimit(t *testing.T) {
	t.Parallel()

	round := flow.FailedRun{Item: startedRound, ID: "item-" + startedRound + "-r1"}
	other := flow.FailedRun{Item: "12", ID: "item-12-r1"}

	for name, tc := range map[string]struct {
		args   []string
		failed []flow.FailedRun
		forked string
		warns  bool
	}{
		"resume_of_a_round":       {args: []string{"resume", startedRound}, warns: true},
		"resume_of_a_round_moved": {args: []string{"resume", startedRound, "--on-this-build"}, warns: true},
		"resume_of_an_item":       {args: []string{"resume", "12"}},
		"resume_failed_round":     {args: []string{"resume", "--failed"}, failed: []flow.FailedRun{other, round}, warns: true},
		"resume_failed_items":     {args: []string{"resume", "--failed"}, failed: []flow.FailedRun{other}},
		"resume_failed_dry_run":   {args: []string{"resume", "--failed", "--dry-run"}, failed: []flow.FailedRun{round}},
		"fork_of_a_round":         {args: []string{"fork", round.ID, "--from", "command:a#1"}, forked: "item-" + startedRound + "-r2", warns: true},
		"fork_of_an_item":         {args: []string{"fork", other.ID, "--from", "command:a#1"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := spentRig(t)
			rig.steering.failed, rig.steering.forked = tc.failed, tc.forked

			code, _, stderr := rig.execute(t.Context(), tc.args...)

			require.Equal(t, 0, code, stderr)

			want := 0
			if tc.warns {
				want = 1
			}

			assert.Equal(t, want, strings.Count(stderr, "warning: "+overText+"\n"), stderr)
		})
	}
}

func TestResume_ARefusedResumeOfARoundGivesNoWarning(t *testing.T) {
	t.Parallel()

	rig := spentRig(t)
	rig.steering.resumeErrs = map[string]error{startedRound: errFake}

	code, _, stderr := rig.execute(t.Context(), "resume", startedRound)

	require.NotEqual(t, 0, code)
	assert.NotContains(t, stderr, "warning: ")
}

func TestServe_WarnsAboutALoginAtItsLimit(t *testing.T) { //nolint:paralleltest // a signal reaches every running serve command
	rig := spentRig(t)
	rig.runner.launched = make(chan struct{})

	done := startServe(t, rig)
	waitFor(t, rig.runner.launched, "Launch")
	time.Sleep(200 * time.Millisecond)
	signalSelf(t, syscall.SIGTERM)

	select {
	case got := <-done:
		require.Equal(t, 0, got.code, got.stderr)
		assert.Equal(t, 1, strings.Count(got.stderr, "warning: "+overText+"\n"), got.stderr)
	case <-time.After(serveWait):
		t.Fatal("serve did not end after SIGTERM")
	}
}

func TestServe_AStopEndsTheUsageReadAtOnce(t *testing.T) { //nolint:paralleltest // a signal reaches every running serve command
	rig := newRig(t)
	reading := make(chan struct{})
	rig.logins = map[model.Agent]func(context.Context, model.Runner) model.Reading{"claude": func(ctx context.Context, _ model.Runner) model.Reading {
		close(reading)
		<-ctx.Done()

		return model.Unknown("the read was stopped")
	}}

	done := startServe(t, rig)
	waitFor(t, reading, "the usage read")
	signalSelf(t, syscall.SIGTERM)

	select {
	case got := <-done:
		require.Equal(t, 0, got.code, got.stderr)
		assert.NotContains(t, got.stderr, "warning: ")
	case <-time.After(serveWait):
		t.Fatal("serve did not end after SIGTERM")
	}
}
