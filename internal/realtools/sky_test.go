package realtools_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host/jobwait"
	"github.com/tobocop2/beehest/internal/host/skypilot"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// skyIdleMinutes is the idle limit of the test cluster: SkyPilot deletes it after this many minutes without a job, even if the run dies.
const skyIdleMinutes = 5

// skyDiskGB is the boot disk of the test cluster, the smallest that SkyPilot takes.
const skyDiskGB = 10

// skyCallLimit is the longest one sky call may run. A launch creates a machine, which takes minutes.
const skyCallLimit = 30 * time.Minute

// requireSky skips the test unless make test-real-sky started it, and returns the host of the adapter over the cluster that the script names.
// The skip comes before any sky call: a run without BEEHEST_REAL_SKY=1 starts no machine and costs nothing.
func requireSky(t *testing.T) *skypilot.Host {
	t.Helper()

	if env("BEEHEST_REAL_SKY") != "1" {
		t.Skip("BEEHEST_REAL_SKY is not 1: run make test-real-sky (it launches a cloud machine that costs money)")
	}

	cluster := env("BEEHEST_REAL_SKY_CLUSTER")
	require.NotEmpty(t, cluster, "BEEHEST_REAL_SKY_CLUSTER is not set: make test-real-sky sets it")

	config := model.HostConfig{
		Provider:      skypilot.Name,
		IdleMinutes:   skyIdleMinutes,
		MaxRun:        time.Hour,
		StaleMinutes:  20,
		PrivateRemote: "private",
		Block: model.NewBlock("real-sky", []model.BlockEntry{
			model.WholeEntry(skypilot.BlockDiskSizeGB, skyDiskGB),
		}),
	}
	poll := skypilot.WithClock(jobwait.Clock{Poll: 10 * time.Second, Now: time.Now, Sleep: proc.Sleep})

	host, err := skypilot.New(cluster, config, proc.ExecRunner{Binary: "sky", Timeout: skyCallLimit}, proc.NewExecRunner("ssh", ""), poll)
	require.NoError(t, err)

	return host
}

// skyWait waits through the adapter for the job to reach a final state, ten minutes at most.
func skyWait(t *testing.T, host *skypilot.Host, id model.JobID) model.JobState {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()

	state, err := host.Wait(ctx, id)
	require.NoError(t, err)

	return state
}

// TestRealSkyPilot runs the SkyPilot adapter against the real sky command: launch one cluster, run a job to its end, cancel a second job, and delete the cluster.
// It is paid. It skips unless make test-real-sky sets BEEHEST_REAL_SKY=1, and the script of that target deletes the cluster on every exit.
func TestRealSkyPilot(t *testing.T) {
	t.Parallel()

	host := requireSky(t)

	// The cleanup runs after the parallel rows end: it deletes the cluster and reads that it is gone. The cluster also deletes itself after skyIdleMinutes.
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 10*time.Minute)
		defer cancel()

		assert.NoError(t, host.Down(ctx))

		status, err := host.Status(ctx)
		require.NoError(t, err)
		assert.Equal(t, model.HostAbsent, status.State, "the cluster after Down")
	})

	require.NoError(t, host.Up(t.Context()))

	status, err := host.Status(t.Context())
	require.NoError(t, err)
	assert.Equal(t, model.HostUp, status.State, "the cluster after Up")

	// The jobs run at the same time on the one cluster.
	t.Run("succeeded", func(t *testing.T) {
		t.Parallel()

		id, err := host.Submit(t.Context(), model.JobSpec{Name: "real-sky-ok", Command: "echo real-sky-ok"})
		require.NoError(t, err)

		assert.Equal(t, model.JobSucceeded, skyWait(t, host, id))

		log, err := host.Log(t.Context(), id)
		require.NoError(t, err)
		assert.Contains(t, log, "real-sky-ok")
	})

	t.Run("failed", func(t *testing.T) {
		t.Parallel()

		id, err := host.Submit(t.Context(), model.JobSpec{Name: "real-sky-failed", Command: "exit 3"})
		require.NoError(t, err)

		assert.Equal(t, model.JobFailed, skyWait(t, host, id))
	})

	t.Run("cancel", func(t *testing.T) {
		t.Parallel()

		id, err := host.Submit(t.Context(), model.JobSpec{Name: "real-sky-cancel", Command: "sleep 600"})
		require.NoError(t, err)

		require.NoError(t, host.Cancel(t.Context(), id))
		assert.Equal(t, model.JobCanceled, skyWait(t, host, id))
	})
}
