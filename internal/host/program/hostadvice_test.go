package program

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestHostOutput_AStoppedHostJobGivesTheWholeActionOfEachState(t *testing.T) {
	t.Parallel()

	tests := []struct {
		state  model.JobState
		action string
	}{
		{model.JobDied, "Run the command again"},
		{model.JobStale, "raise `host.stale_minutes` if the command is slow, then run it again"},
		{model.JobTimedOut, "Raise `host.max_run` if the command is slow, then run it again"},
		{model.JobDiskFull, "Free disk space on the host, then run it again"},
	}

	for _, test := range tests {
		t.Run(string(test.state), func(t *testing.T) {
			t.Parallel()

			_, err := hostOutput(test.state)

			require.ErrorIs(t, err, ErrHostJob)
			assert.Contains(t, err.Error(), test.action, "the advice for state %s lost its action words", test.state)
		})
	}
}

func TestAwait_AHostJobThatReachedItsRunLimitWhileItWaitedSaysWhoHadThePlace(t *testing.T) {
	t.Parallel()

	waited := fmt.Errorf("wrapped: %w", &model.WaitedError{Wait: "waits for a slot; job beehest-old has the place"})
	h := &fakeHost{state: model.JobTimedOut, waitErr: waited}

	_, err := awaitOn(t.Context(), h, Request{Item: "x"}, "job-1")

	require.ErrorIs(t, err, ErrHostJob)
	assert.Contains(t, err.Error(), "Raise `host.max_run`")
	assert.Contains(t, err.Error(), "job beehest-old has the place")
}
