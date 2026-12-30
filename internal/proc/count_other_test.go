//go:build !linux

package proc

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUserProcesses_CountsTheProcessesOfTheUserWithTheSystemPs(t *testing.T) {
	t.Parallel()

	got, err := userProcesses(t.Context())

	require.NoError(t, err)
	assert.Positive(t, got, "this test process is one of them")
}

func TestCountByPs_FailsWhenPsCannotRun(t *testing.T) {
	t.Parallel()

	_, err := countByPs(t.Context(), "/nonexistent/ps", os.Getuid())

	require.Error(t, err)
}

func TestUserProcesses_ACanceledRunCountsNothing(t *testing.T) {
	t.Parallel()

	canceled, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := userProcesses(canceled)

	require.ErrorIs(t, err, context.Canceled)
}

// The ps of the count is in a group of its own, so only the context of the run ends it at a stop.
func TestCapHelper_TheCountTakesTheContextOfTheRun(t *testing.T) {
	t.Parallel()

	canceled, cancel := context.WithCancel(t.Context())
	cancel()

	count := func(ctx context.Context) (int, error) { return 0, ctx.Err() }

	_, err := ExecRunner{MaxNewProcesses: 1, hooks: platformHooks{count: count}}.capHelper(canceled, "/bin/cat", nil)

	require.ErrorIs(t, err, context.Canceled)
}
