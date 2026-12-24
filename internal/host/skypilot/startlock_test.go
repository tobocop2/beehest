package skypilot

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestStart_ASecondStartOfTheClusterWaitsForTheFirstSoItNeverReadsItAsAbsent(t *testing.T) {
	t.Parallel()

	locks := filepath.Join(t.TempDir(), "starts")
	second := &cloud{launch: launchWorks}
	other := cloudHost(t, second, WithStartLocks(locks))

	var waited error

	first := &cloud{launch: func() model.CommandResult {
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		defer cancel()

		waited = other.Up(ctx)

		return launchWorks()
	}}

	require.NoError(t, cloudHost(t, first, WithStartLocks(locks)).Up(t.Context()))
	require.ErrorIs(t, waited, context.DeadlineExceeded)
	assert.Empty(t, second.calls, "the second start reads and launches nothing while the first runs")

	require.NoError(t, other.Up(t.Context()), "the first start freed the lock")
}

func TestStart_ALockThatCannotBeMadeRefusesTheStartBeforeSkyRuns(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	sky := &cloud{launch: launchWorks}

	require.ErrorContains(t, cloudHost(t, sky, WithStartLocks(file)).Up(t.Context()), "lock the start of cluster lane-host")
	assert.Empty(t, sky.calls)
}
