package gitexectest_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/gitexectest"
)

// ended is a run of tests that ended with its number as the exit code.
type ended int

func (e ended) Run() int { return int(e) }

// initAt makes a repository at dir with a call under guard in the empty folder of a project.
func initAt(t *testing.T, guard gitexec.Guard, dir string) model.CommandResult {
	t.Helper()

	return gitexec.NewRepositories(t.TempDir(), guard).Folder("p", t.TempDir(), 0).Run(t.Context(), []string{"init", "-q", dir})
}

func TestMain_ReturnsTheExitCodeOfTheTests(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 3, gitexectest.Main(ended(3)))
}

func TestGuard_GitWritesItsFolderAndNoOther(t *testing.T) {
	t.Parallel()

	guard, other := gitexectest.Guard(), filepath.Join(t.TempDir(), "other")

	inside := initAt(t, guard, ".")
	require.NoError(t, inside.SetupErr)
	assert.Zero(t, inside.ExitCode, inside.Stderr)

	outside := initAt(t, guard, other)
	require.NoError(t, outside.SetupErr)
	assert.NotZero(t, outside.ExitCode)
	assert.NoDirExists(t, filepath.Join(other, ".git"))
}

func TestGuard_RefusesACallOnAMachineWithNoGit(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	assert.Error(t, initAt(t, gitexectest.Guard(), ".").SetupErr)
}

func TestUnconfined_GitRunsWithNoEnforcer(t *testing.T) {
	t.Parallel()

	other := filepath.Join(t.TempDir(), "other")

	out := initAt(t, gitexectest.Unconfined(), other)
	require.NoError(t, out.SetupErr)
	assert.Zero(t, out.ExitCode, out.Stderr)
	assert.DirExists(t, filepath.Join(other, ".git"))
}

func TestUnconfined_GitRunsWithNoEnforcerInAClone(t *testing.T) {
	t.Parallel()

	root, other := t.TempDir(), filepath.Join(t.TempDir(), "other")
	made := initAt(t, gitexectest.Unconfined(), filepath.Join(root, "p"))
	require.NoError(t, made.SetupErr)
	require.Zero(t, made.ExitCode, made.Stderr)

	clone := gitexec.NewRepositories(root, gitexectest.Unconfined()).Runner(filepath.Join(root, "p"), 0)
	out := clone.Run(t.Context(), []string{"config", "--file", other, "a.b", "c"})
	require.NoError(t, out.SetupErr)
	assert.Zero(t, out.ExitCode, out.Stderr)
	assert.FileExists(t, other)
}

func TestFollowIdentityNote_RemovesTheNameAndTheEmailFromTheFileOfTheText(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(file, []byte("[core]\n\tbare = false\n[user]\n\tname = Wrong\n\temail =\n"), 0o600))

	note := "Set both. If the file " + file + " holds one, remove it there with a text editor."
	named, err := gitexectest.FollowIdentityNote(note)
	require.NoError(t, err)
	assert.Equal(t, file, named)

	held, err := os.ReadFile(file) //nolint:gosec // G304: a file of the temporary folder of the test
	require.NoError(t, err)
	assert.Equal(t, "[core]\n\tbare = false\n[user]\n", string(held))

	named, err = gitexectest.FollowIdentityNote("no file here")
	require.NoError(t, err)
	assert.Empty(t, named)

	require.NoError(t, os.Remove(file))

	_, err = gitexectest.FollowIdentityNote(note)
	require.ErrorIs(t, err, os.ErrNotExist)
}
