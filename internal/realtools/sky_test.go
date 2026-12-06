package realtools_test

import (
	"context"
	"fmt"
	"strings"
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

// skyCleanupLimit is the time that the cleanup keeps for Down and the check that the cluster is gone.
const skyCleanupLimit = 10 * time.Minute

// skyMinRun is the shortest go test deadline that the test accepts: one launch, three jobs and the cleanup need it. The default deadline of go test, 10 minutes, is shorter.
const skyMinRun = 45 * time.Minute

// skyClusterPrefix starts the name of every cluster that the test owns. Down deletes the cluster, so a name outside the prefix is refused.
const skyClusterPrefix = "beehest-real-sky-"

// skyWorkBudget is the time that the sky calls of the test may use before the cleanup starts. The go test deadline kills the test without running the cleanup, so the cleanup must end before it.
// A run with a deadline under skyMinRun is refused before any sky call.
func skyWorkBudget(now, deadline time.Time, hasDeadline bool) (time.Duration, error) {
	if !hasDeadline {
		return 0, nil
	}

	remaining := deadline.Sub(now)
	if remaining < skyMinRun {
		return 0, fmt.Errorf("the go test deadline leaves %s and the test needs %s: run make test-real-sky, or pass -timeout 55m", remaining.Round(time.Second), skyMinRun)
	}

	return remaining - skyCleanupLimit - time.Minute, nil
}

// skyWorkContext returns the context of the sky calls. It ends before the cleanup needs its time, so the cleanup runs before the go test deadline.
func skyWorkContext(t *testing.T) context.Context {
	t.Helper()

	deadline, hasDeadline := t.Deadline()
	budget, err := skyWorkBudget(time.Now(), deadline, hasDeadline)
	require.NoError(t, err)

	if !hasDeadline {
		return t.Context()
	}

	ctx, cancel := context.WithTimeout(t.Context(), budget)
	t.Cleanup(cancel)

	return ctx
}

// requireSky skips the test unless make test-real-sky started it, and returns the host of the adapter over the cluster that the script names.
// The skip comes before any sky call: a run without BEEHEST_REAL_SKY=1 starts no machine and costs nothing.
func requireSky(t *testing.T) *skypilot.Host {
	t.Helper()

	if env("BEEHEST_REAL_SKY") != "1" {
		t.Skip("BEEHEST_REAL_SKY is not 1: run make test-real-sky (it launches a cloud machine that costs money)")
	}

	cluster := env("BEEHEST_REAL_SKY_CLUSTER")
	require.NotEmpty(t, cluster, "BEEHEST_REAL_SKY_CLUSTER is not set: make test-real-sky sets it")
	require.True(t, strings.HasPrefix(cluster, skyClusterPrefix), "BEEHEST_REAL_SKY_CLUSTER %q does not start with %q: the test deletes this cluster", cluster, skyClusterPrefix)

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
func skyWait(ctx context.Context, t *testing.T, host *skypilot.Host, id model.JobID) model.JobState {
	t.Helper()

	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	state, err := host.Wait(ctx, id)
	require.NoError(t, err)

	return state
}

// TestRealSkyPilot runs the SkyPilot adapter against the real sky command: launch one cluster, run a job to its end, run a second job that fails, cancel a third job, and delete the cluster.
// It is paid. It skips unless make test-real-sky sets BEEHEST_REAL_SKY=1, and the script of that target deletes the cluster on every exit.
func TestRealSkyPilot(t *testing.T) {
	t.Parallel()

	host := requireSky(t)
	work := skyWorkContext(t)

	// The cleanup runs after the parallel rows end: it deletes the cluster and reads that it is gone. The cluster also deletes itself after skyIdleMinutes.
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), skyCleanupLimit)
		defer cancel()

		assert.NoError(t, host.Down(ctx))

		status, err := host.Status(ctx)
		require.NoError(t, err)
		assert.Equal(t, model.HostAbsent, status.State, "the cluster after Down")
	})

	require.NoError(t, host.Up(work))

	status, err := host.Status(work)
	require.NoError(t, err)
	assert.Equal(t, model.HostUp, status.State, "the cluster after Up")

	// The jobs run at the same time on the one cluster.
	t.Run("succeeded", func(t *testing.T) {
		t.Parallel()

		id, err := host.Submit(work, model.JobSpec{Name: "real-sky-ok", Command: "echo real-sky-ok"})
		require.NoError(t, err)

		assert.Equal(t, model.JobSucceeded, skyWait(work, t, host, id))

		log, err := host.Log(work, id)
		require.NoError(t, err)
		assert.Contains(t, log, "real-sky-ok")
	})

	t.Run("failed", func(t *testing.T) {
		t.Parallel()

		id, err := host.Submit(work, model.JobSpec{Name: "real-sky-failed", Command: "exit 3"})
		require.NoError(t, err)

		assert.Equal(t, model.JobFailed, skyWait(work, t, host, id))
	})

	t.Run("cancel", func(t *testing.T) {
		t.Parallel()

		id, err := host.Submit(work, model.JobSpec{Name: "real-sky-cancel", Command: "sleep 600"})
		require.NoError(t, err)

		require.NoError(t, host.Cancel(work, id))
		assert.Equal(t, model.JobCanceled, skyWait(work, t, host, id))
	})
}

// TestSkyWorkBudget checks the deadline rule that keeps the cleanup alive: a short deadline is refused, and a long one leaves the cleanup its time.
func TestSkyWorkBudget(t *testing.T) {
	t.Parallel()

	now := time.Now()

	_, err := skyWorkBudget(now, now.Add(10*time.Minute), true)
	require.ErrorContains(t, err, "-timeout 55m")

	budget, err := skyWorkBudget(now, now.Add(55*time.Minute), true)
	require.NoError(t, err)
	assert.Equal(t, 44*time.Minute, budget)

	budget, err = skyWorkBudget(now, time.Time{}, false)
	require.NoError(t, err)
	assert.Zero(t, budget)
}
