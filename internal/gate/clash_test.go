package gate_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/model"
)

// hostJob is a real process that runs the command of a host gate, with the text it prints.
type hostJob struct {
	cmd *exec.Cmd
	out strings.Builder
}

// startGateJob starts the job that the gate sends for the call with the key. The gate command writes the file <name>-started in signs, waits for the file <name>-go
// there, and passes when its clone still holds script.sh.
func startGateJob(t *testing.T, repo, head, root, signs, name, key string) *hostJob {
	t.Helper()

	project := hostProject()
	project.Gate = "touch " + signs + "/" + name + "-started; " + exectest.LoopUntil("[ -e "+signs+"/"+name+"-go ]") + "; test -f script.sh"

	request := hostRequest(project)
	request.CloneURL, request.JobKey = repo, key

	remote := &fakeRemote{root: root}
	_, err := build(&fakeShell{}, &fakeTree{states: []gate.State{clean(head)}}, remote).Submit(t.Context(), request)
	require.NoError(t, err)
	require.Len(t, remote.submitted, 1)

	job := &hostJob{cmd: exec.CommandContext(t.Context(), "env", "GIT_CONFIG_GLOBAL="+os.DevNull, "sh", "-c", remote.submitted[0].Command)} //nolint:gosec // the command under test
	job.cmd.Dir, job.cmd.Stdout, job.cmd.Stderr = root, &job.out, &job.out
	require.NoError(t, job.cmd.Start())

	return job
}

// awaitSign waits until the file name is in signs.
func awaitSign(t *testing.T, signs, name string) {
	t.Helper()

	require.Eventually(t, func() bool { return exists(filepath.Join(signs, name)) }, 20*time.Second, 10*time.Millisecond, "no file %s", name)
}

// The job of a canceled run can still run when the new run of the item starts a job at the same head.
func TestSubmit_TwoJobsAtOneHeadRunAtTheSameTimeAndEachDeletesItsOwnClone(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("a host job needs flock, which this system does not have")
	}

	for name, keys := range map[string][2]string{"two_calls": {"run-1:4", "run-2:4"}, "no_key": {"", ""}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, head := cloneSource(t, "true\n")
			root, signs := t.TempDir(), t.TempDir()

			first := startGateJob(t, repo, head, root, signs, "first", keys[0])
			awaitSign(t, signs, "first-started")

			second := startGateJob(t, repo, head, root, signs, "second", keys[1])
			awaitSign(t, signs, "second-started")

			require.NoError(t, os.WriteFile(filepath.Join(signs, "first-go"), nil, 0o600))
			require.NoError(t, first.cmd.Wait(), first.out.String())

			require.NoError(t, os.WriteFile(filepath.Join(signs, "second-go"), nil, 0o600))
			require.NoError(t, second.cmd.Wait(), second.out.String())

			left, err := os.ReadDir(root)
			require.NoError(t, err)
			assert.Empty(t, left, "each job deletes its clone at its end")
		})
	}
}

func TestCloneJob_ACallWithNoKeyGetsANewFolderEachTime(t *testing.T) {
	t.Parallel()

	folderOf := func(key string) string {
		folder, _, err := gate.CloneJob(t.Context(), &fakeRemote{}, hostProject(), cloneURL, headA, key, "true")
		require.NoError(t, err)

		return folder
	}

	first, again := folderOf("run-1:4"), folderOf("run-1:4")
	assert.Equal(t, first, again, "a repeated submit has the same folder")

	first, again = folderOf(""), folderOf("")
	assert.NotEqual(t, first, again)
}

func TestRun_AContextThatEndsGivesNoVerdictForAJobThatTheHostLost(t *testing.T) {
	t.Parallel()

	for _, state := range []model.JobState{model.JobDied, model.JobStale, model.JobTimedOut, model.JobDiskFull} {
		remote := &fakeRemote{state: state}
		g := build(&fakeShell{}, &fakeTree{states: []gate.State{clean(headA)}}, remote)

		_, err := g.Run(endedContext(nil), hostRequest(hostProject()))

		require.ErrorContains(t, err, "wait for the gate on", "state %v", state)
	}
}
