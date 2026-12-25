package gate_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/gate"
)

// cloneSource makes a repository with a main branch and a head on top of it that holds script.sh, and returns its folder and the head.
func cloneSource(t *testing.T, script string) (repo, head string) {
	t.Helper()

	repo = t.TempDir()
	run := func(args ...string) string {
		full := append([]string{"-c", "user.name=t", "-c", "user.email=t@example.test", "-c", "commit.gpgsign=false", "-C", repo}, args...)
		out, err := exec.CommandContext(t.Context(), "git", full...).CombinedOutput() //nolint:gosec // fixed binary, arguments from the test
		require.NoError(t, err, string(out))

		return strings.TrimSpace(string(out))
	}

	run("init", "-b", "main")
	run("commit", "--allow-empty", "-m", "base")
	run("checkout", "-b", "item")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "script.sh"), []byte(script), 0o600))
	run("add", "script.sh")
	run("commit", "-m", "head")
	head = run("rev-parse", "HEAD")
	run("checkout", "main")

	return repo, head
}

// runJob runs the command line of a job as a build host does and returns its output and its exit code.
func runJob(t *testing.T, command string) (string, int) {
	t.Helper()

	if runtime.GOOS != "linux" {
		t.Skip("a host job needs flock, which this system does not have")
	}

	job := exec.CommandContext(t.Context(), "env", "GIT_CONFIG_GLOBAL="+os.DevNull, "sh", "-c", command) //nolint:gosec // the command under test

	out, _ := job.CombinedOutput() //nolint:errcheck // the exit code holds the result

	return string(out), job.ProcessState.ExitCode()
}

func TestCloneJob_RunsTheProgramOfTheHeadBesideTheBaseBranchAndKeepsOnlyItsOutput(t *testing.T) {
	t.Parallel()

	repo, head := cloneSource(t, "echo \"base $(git rev-parse --verify -q \"$1\" > /dev/null && echo found)\"\ngit rev-parse HEAD\nexit 3\n")
	remote := &fakeRemote{root: t.TempDir()}

	folder, command, err := gate.CloneJob(t.Context(), remote, hostProject(), repo, head, "run-1:4", "sh script.sh origin/main")
	require.NoError(t, err)

	out, code := runJob(t, command)

	assert.Equal(t, "base found\n"+head+"\n", out, "the log holds the output of the program and no line of git or of the gate")
	assert.Equal(t, 3, code, "the exit code of the program is the exit code of the job")
	assert.NoDirExists(t, folder, "the job deletes its clone")
}

func TestCloneJob_AHeadThatTheRepositoryLacksIsAnErrorInTheLogAndTheProgramDoesNotStart(t *testing.T) {
	t.Parallel()

	repo, _ := cloneSource(t, "echo started\n")
	gone := strings.Repeat("ab", 20)

	folder, command, err := gate.CloneJob(t.Context(), &fakeRemote{root: t.TempDir()}, hostProject(), repo, gone, "k", "echo started")
	require.NoError(t, err)

	out, code := runJob(t, command)

	assert.NotZero(t, code)
	assert.Contains(t, out, gone)
	assert.NotContains(t, out, "started")
	assert.NoDirExists(t, folder)
}

func TestCloneJob_NoPartOfTheLineRunsWhenTheCheckoutFails(t *testing.T) {
	t.Parallel()

	repo, _ := cloneSource(t, "echo started\n")
	gone := strings.Repeat("ab", 20)

	for name, line := range map[string]string{
		"a semicolon":  "true; echo started",
		"a new line":   "true\necho started",
		"an ampersand": "true & echo started",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, command, err := gate.CloneJob(t.Context(), &fakeRemote{root: t.TempDir()}, hostProject(), repo, gone, "k", line)
			require.NoError(t, err)

			out, code := runJob(t, command)

			assert.NotZero(t, code, out)
			assert.NotContains(t, out, "started")
		})
	}
}

func TestCloneJob_GivesEachCallItsOwnFolderBelowTheWorkRoot(t *testing.T) {
	t.Parallel()

	folderOf := func(key string) string {
		folder, command, err := gate.CloneJob(t.Context(), &fakeRemote{}, hostProject(), "https://github.com/owner/name.git", "a1b2c3", key, "true")
		require.NoError(t, err)
		assert.Contains(t, command, "{ mkdir "+folder+"\n}")

		return folder
	}

	first := folderOf("run-1:4")

	assert.Regexp(t, "^"+clone+"-[0-9a-f]{12}$", first, "the folder of a gate on the same commit is another one")
	assert.Equal(t, first, folderOf("run-1:4"), "a repeated submit has the same folder")
	assert.NotEqual(t, first, folderOf("run-1:5"))
}

func TestCloneJob_IsRefusedWithNoRepositoryURLAndWithNoWorkRoot(t *testing.T) {
	t.Parallel()

	_, _, err := gate.CloneJob(t.Context(), &fakeRemote{}, hostProject(), "", "a1b2c3", "k", "true")
	require.ErrorIs(t, err, gate.ErrNoCloneURL)

	_, _, err = gate.CloneJob(t.Context(), &fakeRemote{rootErr: assert.AnError}, hostProject(), "https://github.com/owner/name.git", "a1b2c3", "k", "true")
	require.ErrorIs(t, err, assert.AnError)
}
