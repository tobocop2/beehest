package gate_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/model"
)

// slowRm is the `rm` of a job. It deletes a job folder in the order of ext4 that hurts most: the marker goes first and the clone is half gone when it stops.
// It goes on when the test removes the file `now`. An rm that names something else, or a folder that is not there, runs at once.
const slowRm = `#!/bin/sh
for last; do :; done
case "$last" in */beehest-gate-*) ;; *) exec /bin/rm "$@" ;; esac
[ -d "$last" ] || exec /bin/rm "$@"
/bin/rm -f "$last/.beehest-job" "$last/.git/HEAD" "$last/tree/.git/HEAD"
: > "$PAUSE/now"
while [ -e "$PAUSE/now" ]; do sleep 0.01; done
exec /bin/rm "$@"
`

// lockFolder opens a job folder and tries to take its lock, as flock(1) does. The lock is free again when the test ends.
func lockFolder(t *testing.T, folder string) error {
	t.Helper()

	lock, err := os.Open(folder) //nolint:gosec // a folder of the test
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, lock.Close()) })

	return syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

// leftFolder makes the folder of a killed job: the marker, and a clone.
func leftFolder(t *testing.T, folder string) string {
	t.Helper()

	require.NoError(t, os.MkdirAll(filepath.Join(folder, "tree", ".git"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(folder, "tree", ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(folder, model.JobMarker), nil, 0o600))

	return folder
}

// startSlowJob starts the command line of a job with slowRm. It returns the file that is there while a delete waits, and the end of the job.
func startSlowJob(t *testing.T, root, command string) (now string, ended <-chan error) {
	t.Helper()

	bin, pause := t.TempDir(), t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(bin, "rm"), slowRm))

	job := exec.CommandContext(t.Context(), "/bin/sh", "-c", command) //nolint:gosec // the command is the one the code under test composes
	job.Dir = root
	job.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "PAUSE="+pause, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH")) //nolint:forbidigo // the job gets the slow rm first
	require.NoError(t, job.Start())

	end := make(chan error, 1)

	go func() { end <- job.Wait() }()

	return filepath.Join(pause, "now"), end
}

// checkEachDelete checks the folder each time that a delete of the job waits, until the job ends: while a part of the clone is there, the marker is there and
// the lock is held. It returns how many of the checks found a part of the clone.
func checkEachDelete(t *testing.T, folder, now string, ended <-chan error) int {
	t.Helper()

	checks := 0

	for {
		select {
		case err := <-ended:
			require.NoError(t, err, "the job")

			return checks
		case <-time.After(5 * time.Millisecond):
		}

		if !exists(now) {
			continue
		}

		if exists(filepath.Join(folder, "tree")) {
			checks++

			assert.FileExists(t, filepath.Join(folder, model.JobMarker), "the marker outlives the clone")
			require.ErrorIs(t, lockFolder(t, folder), syscall.EWOULDBLOCK, "the lock is held for the whole delete")
		}

		require.NoError(t, os.Remove(now))
	}
}

// The look at the end of another job leaves out a folder that is marked and locked (see host.BankAfterJob).
func TestHostCommand_AJobFolderStaysMarkedAndLockedUntilItsCloneIsGone(t *testing.T) {
	t.Parallel()

	_, err := exec.LookPath("flock")
	require.NoError(t, err, "the job needs flock on this machine")

	// Each case plants what the job finds and returns the folder whose delete the test watches. own is the folder of the job.
	for name, plant := range map[string]func(t *testing.T, root, own string) string{
		"the_job_ends": func(_ *testing.T, _, own string) string { return own },
		"the_job_sweeps_the_folder_of_a_killed_job": func(t *testing.T, root, _ string) string {
			t.Helper()

			return leftFolder(t, filepath.Join(root, "beehest-gate-dead-1"))
		},
		"the_job_replaces_its_own_folder_and_a_child_of_its_killed_first_try_lives": func(t *testing.T, _, own string) string {
			t.Helper()

			require.NoError(t, lockFolder(t, leftFolder(t, own)))

			return own
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			repo, head := cloneSource(t, "")

			own, command, err := gate.CloneJob(t.Context(), &fakeRemote{root: root}, hostProject(), repo, head, "k", "true")
			require.NoError(t, err)

			watched := plant(t, root, own)
			now, ended := startSlowJob(t, root, command)

			assert.Positive(t, checkEachDelete(t, watched, now, ended), "control: a delete waited while a part of the clone was there")
			assert.NoDirExists(t, watched, "control: the job deleted the folder")
			assert.NoDirExists(t, own, "control: the job deleted its own folder")
		})
	}
}
