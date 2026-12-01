package gate_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/model"
)

func TestSteps_AStoppedHostJobGivesTheWholeActionOfEachStateInTheReport(t *testing.T) {
	t.Parallel()

	tests := []struct {
		state  model.JobState
		action string
	}{
		{model.JobDied, "Run the gate again."},
		{model.JobStale, "raise `host.stale_minutes` if the gate is slow, then run the gate again"},
		{model.JobTimedOut, "Raise `host.max_run` if the gate is slow, then run the gate again"},
		{model.JobDiskFull, "Free disk space on the host, then run the gate again"},
	}

	for _, test := range tests {
		t.Run(string(test.state), func(t *testing.T) {
			t.Parallel()

			g := build(&fakeShell{}, &fakeTree{states: []gate.State{clean(headA)}}, &fakeRemote{state: test.state})

			result, err := g.Run(context.Background(), hostRequest(hostProject()))

			require.NoError(t, err)
			assert.Contains(t, result.Report, test.action, "the report for state %s lost its action words", test.state)
		})
	}
}
