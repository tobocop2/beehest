package host_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/host"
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

// oneRoot is a build host that knows its work root only.
type oneRoot struct {
	gate.Remote

	root string
}

func (r oneRoot) WorkRoot(context.Context) (string, error) { return r.root, nil }

func isThere(path string) bool {
	_, err := os.Lstat(path)

	return err == nil
}

func TestBankAfterJob_AJobThatDeletesAFolderIsNoRefusalAtAnyPointOfTheDelete(t *testing.T) { //nolint:paralleltest,tparallel // t.Setenv forbids a parallel parent; the subtests run in parallel
	isolate(t)

	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("flock is not on PATH")
	}

	// Each case plants what the job finds and names the folder whose delete the looks watch. own is the folder of the job.
	for name, plant := range map[string]func(t *testing.T, root, own string) string{
		"the_job_ends": func(_ *testing.T, _, own string) string { return own },
		"the_job_sweeps_the_folder_of_a_killed_job": func(t *testing.T, root, _ string) string {
			t.Helper()

			folder, _ := jobFolderIn(t, root, "beehest-gate-dead-1")

			return folder
		},
		"the_job_replaces_its_own_folder_and_a_child_of_its_killed_first_try_lives": func(t *testing.T, root, own string) string {
			t.Helper()

			folder, _ := jobFolderIn(t, root, filepath.Base(own))
			hold(t, folder)

			return folder
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root, _ := workRoot(t)
			src, bin, pause := t.TempDir(), t.TempDir(), t.TempDir()
			git(t, src, "init")
			commit(t, src, "a")
			require.NoError(t, exectest.Write(filepath.Join(bin, "rm"), slowRm))

			own, command, err := gate.CloneJob(t.Context(), oneRoot{root: root}, model.Project{Name: "p", BuildHost: "h"}, src, git(t, src, "rev-parse", "HEAD"), "k", "true")
			require.NoError(t, err)

			watched := filepath.Join(plant(t, root, own), "tree")

			job := exec.CommandContext(t.Context(), "/bin/sh", "-c", command) //nolint:gosec // the command is the one the code under test composes
			job.Dir = root
			job.Env = append(os.Environ(), "PAUSE="+pause, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH")) //nolint:forbidigo // the job gets the slow rm first
			require.NoError(t, job.Start())

			ended := make(chan error, 1)

			go func() { ended <- job.Wait() }()

			looks, now := 0, filepath.Join(pause, "now")

			for running := true; running; {
				select {
				case err := <-ended:
					require.NoError(t, err, "the job")

					running = false
				case <-time.After(5 * time.Millisecond):
					if !isThere(now) {
						continue
					}

					if isThere(watched) {
						looks++
					}

					assert.NoError(t, afterJob(t, root, ""), "a look during the delete")
					require.NoError(t, os.Remove(now))
				}
			}

			assert.Positive(t, looks, "control: a look ran while a part of the clone was there")
			assert.NoDirExists(t, own, "control: the job deleted its folder")
			assert.NoError(t, afterJob(t, root, ""), "nothing is left")
		})
	}
}

// closeFolder makes a folder that find cannot read, so each list that enters it fails.
func closeFolder(t *testing.T, folder string) {
	t.Helper()

	if os.Geteuid() == 0 {
		t.Skip("root reads every directory")
	}

	closed := filepath.Join(folder, "closed")
	require.NoError(t, os.Mkdir(closed, 0o000))
	t.Cleanup(func() { assert.NoError(t, os.Chmod(closed, 0o700)) }) //nolint:gosec // the folder must open for the cleanup
}

func TestBankAfterJob_TheListNeverEntersTheFolderOfAJobThatRuns(t *testing.T) { //nolint:paralleltest // sets the git environment
	isolate(t)

	for _, name := range []string{"beehest-gate-a-1", `beehest-gate-[a]*?\ü b-2`} {
		root, _ := workRoot(t)
		folder, _ := jobFolderIn(t, root, name)
		closeFolder(t, folder)

		require.ErrorContains(t, afterJob(t, root, ""), "Permission denied", "control: no job holds the folder %q, so a list that fails is a refusal", name)

		hold(t, folder)

		require.NoError(t, afterJob(t, root, ""), "the list leaves out the folder %q", name)
	}
}

func TestBankAfterJob_AFolderNameWithAStarLeavesOutNoOtherFolder(t *testing.T) { //nolint:paralleltest // sets the git environment
	isolate(t)

	root, _ := workRoot(t)
	folder, _ := jobFolderIn(t, root, "beehest-gate-*")
	hold(t, folder)

	_, dead := jobFolderIn(t, root, "beehest-gate-dead-1")

	err := afterJob(t, root, "")

	require.ErrorIs(t, err, host.ErrUnbanked)
	assert.ErrorContains(t, err, dead+" ")
}

func TestBankAfterJob_AJobThatStartsDuringTheLookHasNothingPushed(t *testing.T) { //nolint:paralleltest // sets the git environment
	isolate(t)

	root, _ := workRoot(t)
	private := ""

	starts := before{Runner: tool("find"), hook: func([]string) {
		if private == "" {
			folder, clone := jobFolderIn(t, root, "beehest-gate-new-1")
			private = bare(t, clone, privateURL)

			hold(t, folder)
		}
	}}

	require.NoError(t, host.BankAfterJob(t.Context(), tool("git"), starts, tool("sh"), root, privateURL))
	require.NotEmpty(t, private, "control: the job started between the read of the locks and the list")
	assert.Empty(t, refsOf(t, private))
}
