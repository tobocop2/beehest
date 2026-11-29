package realtools_test

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host/jobwait"
	"github.com/tobocop2/beehest/internal/host/slurm"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// slurmCluster is the Slurm container that make test-real-slurm starts: the adapter host that reaches it, and a plain ssh runner that reads the cluster without the adapter.
type slurmCluster struct {
	host *slurm.Host
	ssh  proc.ExecRunner
	port string
	key  string
}

// requireSlurm skips the test unless make test-real-slurm started it, and returns the host of the adapter over the container.
func requireSlurm(t *testing.T) slurmCluster {
	t.Helper()

	if env("BEEHEST_REAL_SLURM") != "1" {
		t.Skip("BEEHEST_REAL_SLURM is not 1: run make test-real-slurm")
	}

	port, key, sshBinary := env("BEEHEST_REAL_SLURM_PORT"), env("BEEHEST_REAL_SLURM_KEY"), env("BEEHEST_REAL_SLURM_SSH")
	require.NotEmpty(t, port, "BEEHEST_REAL_SLURM_PORT is not set: make test-real-slurm sets it")
	require.NotEmpty(t, key, "BEEHEST_REAL_SLURM_KEY is not set: make test-real-slurm sets it")
	require.NotEmpty(t, sshBinary, "BEEHEST_REAL_SLURM_SSH is not set: make test-real-slurm sets it")

	number, err := strconv.Atoi(port)
	require.NoError(t, err)

	config := model.HostConfig{
		Provider:      slurm.Name,
		MaxRun:        time.Hour,
		StaleMinutes:  20,
		PrivateRemote: "private",
		Block: model.NewBlock("real-slurm", []model.BlockEntry{
			model.TextEntry(slurm.BlockAddress, "127.0.0.1"),
			model.TextEntry(slurm.BlockUser, "root"),
			model.WholeEntry(slurm.BlockPort, number),
			model.TextEntry(slurm.BlockIdentity, key),
			model.TextEntry(slurm.BlockKnownHosts, model.KnownHostsAcceptNew),
		}),
	}
	ssh := proc.NewExecRunner(sshBinary, "")
	poll := slurm.WithClock(jobwait.Clock{Poll: 2 * time.Second, Now: time.Now, Sleep: proc.Sleep})

	host, err := slurm.NewHost("beehest-real-slurm", config, ssh, poll)
	require.NoError(t, err)

	return slurmCluster{host: host, ssh: ssh, port: port, key: key}
}

// remote runs one command on the head node over plain ssh, outside the adapter, and returns its trimmed output.
func (c slurmCluster) remote(ctx context.Context, command string) string {
	args := []string{"-i", c.key, "-p", c.port, "-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes", "-o", "StrictHostKeyChecking=accept-new", "root@127.0.0.1", command}

	return strings.TrimSpace(c.ssh.Run(ctx, args).Stdout)
}

// number returns the Slurm job number of a job id of the adapter: the digits before the dash.
func number(id model.JobID) string {
	digits, _, _ := strings.Cut(string(id), "-")

	return digits
}

// submit queues a job through the adapter and returns its id.
func (c slurmCluster) submit(t *testing.T, name, command string) model.JobID {
	t.Helper()

	id, err := c.host.Submit(t.Context(), model.JobSpec{Name: name, Command: command})
	require.NoError(t, err)
	require.Regexp(t, `^[0-9]+`, string(id))

	return id
}

// cancelAtEnd cancels the job when the test ends, so no job outlives its row.
func (c slurmCluster) cancelAtEnd(t *testing.T, id model.JobID) {
	t.Helper()

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 2*time.Minute)
		defer cancel()

		assert.NoError(t, c.host.Cancel(ctx, id))
	})
}

// accounted waits until sacct holds a record of the job and returns it as `State|ExitCode`.
func (c slurmCluster) accounted(t *testing.T, id model.JobID) string {
	t.Helper()

	var record string

	require.Eventually(t, func() bool {
		record = c.remote(t.Context(), "sacct -X -n -P -j "+number(id)+" -o State,ExitCode")

		return record != ""
	}, time.Minute, time.Second, "sacct holds no record of job %s", number(id))

	return record
}

// forgotten waits until the controller no longer lists the job, so a state read after it can come only from sacct.
func (c slurmCluster) forgotten(t *testing.T, id model.JobID) {
	t.Helper()

	require.Eventually(t, func() bool {
		return c.remote(t.Context(), "squeue -h -j "+number(id)+" -o %T") == ""
	}, time.Minute, time.Second, "squeue still lists job %s", number(id))
}

// waitFinal waits through the adapter for the job to reach a final state, two minutes at most.
func (c slurmCluster) waitFinal(t *testing.T, id model.JobID) model.JobState {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	state, err := c.host.Wait(ctx, id)
	require.NoError(t, err)

	return state
}

// TestRealSlurm runs the Slurm adapter over ssh against the Slurm container of make test-real-slurm: submit, read the state, cancel, and a failed job.
// The fake in internal/host/slurmtest answers the same commands, and this test is the check that the real tools agree with it.
func TestRealSlurm(t *testing.T) {
	t.Parallel()

	cluster := requireSlurm(t)

	t.Run("submit", func(t *testing.T) {
		t.Parallel()

		id := cluster.submit(t, "real-submit", "sleep 30")
		cluster.cancelAtEnd(t, id)

		assert.Contains(t, []string{"RUNNING", "PENDING"}, cluster.remote(t.Context(), "squeue -h -j "+number(id)+" -o %T"))

		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		defer cancel()

		state, err := cluster.host.Wait(ctx, id)
		require.Error(t, err, "Wait returned while the job runs")
		assert.False(t, state.Terminal(), "state %s", state)

		require.Eventually(t, func() bool {
			return cluster.remote(t.Context(), "test -f slurm-"+number(id)+".out && echo yes") == "yes"
		}, time.Minute, time.Second, "the log of the job is not in the login folder")
	})

	t.Run("state", func(t *testing.T) {
		t.Parallel()

		id := cluster.submit(t, "real-state", "echo ok")

		assert.Equal(t, model.JobSucceeded, cluster.waitFinal(t, id))
		cluster.forgotten(t, id)
		assert.Equal(t, model.JobSucceeded, cluster.waitFinal(t, id), "the state after the controller forgot the job")
		assert.Equal(t, "COMPLETED|0:0", cluster.accounted(t, id))

		log, err := cluster.host.Log(t.Context(), id)
		require.NoError(t, err)
		assert.Contains(t, log, "ok")
	})

	t.Run("cancel", func(t *testing.T) {
		t.Parallel()

		id := cluster.submit(t, "real-cancel", "sleep 600")

		require.Eventually(t, func() bool {
			return cluster.remote(t.Context(), "squeue -h -j "+number(id)+" -o %T") == "RUNNING"
		}, time.Minute, time.Second, "the job did not start")

		require.NoError(t, cluster.host.Cancel(t.Context(), id))
		record := cluster.accounted(t, id)
		assert.True(t, strings.HasPrefix(record, "CANCELLED"), "sacct reads %q", record)
		assert.Empty(t, cluster.remote(t.Context(), "squeue -h -j "+number(id)+" -o %T"))

		proof, err := cluster.host.LostProof(t.Context(), id)
		require.NoError(t, err)
		assert.Equal(t, model.LostEnded, proof.Kind, proof.Note)
	})

	t.Run("failed", func(t *testing.T) {
		t.Parallel()

		id := cluster.submit(t, "real-failed", "exit 3")

		assert.Equal(t, model.JobFailed, cluster.waitFinal(t, id))
		assert.Equal(t, "FAILED|3:0", cluster.accounted(t, id))
	})
}
