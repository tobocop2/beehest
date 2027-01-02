package host_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// lettersFolder is a new folder under parent whose name holds the letters.
func lettersFolder(t *testing.T, parent string) string {
	t.Helper()

	folder := filepath.Join(parent, letters)
	require.NoError(t, os.Mkdir(folder, 0o700))

	return folder
}

// dashInTheCLocale skips the test on a machine with no dash, and gives each program that the test starts the C locale.
func dashInTheCLocale(t *testing.T) {
	t.Helper()

	if _, err := exec.LookPath("dash"); err != nil {
		t.Skip("dash is not on PATH")
	}

	t.Setenv("LC_ALL", "C")
}

// slotScripts are the two job scripts that take a slot, under the state folder.
func slotScripts(t *testing.T, state, command string) map[string]string {
	t.Helper()

	slot := model.Slot{Class: "bench", Count: 1}
	// An idle load of the test's own, because not each machine has the file of the kernel.
	load := filepath.Join(t.TempDir(), "loadavg")
	require.NoError(t, os.WriteFile(load, []byte(idleLoad), 0o600))

	admission := host.Admission{TargetLoad: 1000, LoadFile: load}
	folder := model.ShellQuote(filepath.Join(state, host.SlotsFolder, slot.Class))
	marker := model.ShellQuote(filepath.Join(state, "u"+host.WaitingSuffix))

	return map[string]string{
		"a job of a build host":       host.GuardedJob{Slot: slot, State: state, Unit: "u", Command: command}.Script(),
		"a job with an admission":     host.GuardedJob{Slot: slot, Admission: admission, State: state, Unit: "u", Command: command}.Script(),
		"a job of a scheduler's host": host.SlotWrap(slot, folder, marker, command),
	}
}

func TestJobScripts_ASlotJobUnderAFolderWithLettersRunsInEachShell(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	for _, tool := range []string{"nproc", "awk"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not on PATH")
		}
	}

	for _, shell := range []string{"dash", "bash"} {
		for _, name := range []string{"a job of a build host", "a job with an admission", "a job of a scheduler's host"} {
			t.Run(shell+" "+name, func(t *testing.T) {
				t.Parallel()

				state := lettersFolder(t, t.TempDir())

				out, err := inShell(t, shell, slotScripts(t, state, "echo ran")[name]).CombinedOutput()
				require.NoError(t, err, string(out))
				assert.Equal(t, "ran\n", string(out))
				assert.FileExists(t, filepath.Join(state, host.SlotsFolder, "bench", "1.lock"))

				if name == "a job with an admission" {
					assert.FileExists(t, filepath.Join(state, host.SlotsFolder, ".admit.at"))
				}
			})
		}
	}
}

func TestSlotWrap_AWaitingJobUnderAFolderWithLettersWritesItsMarkerInEachShell(t *testing.T) {
	t.Parallel()

	for _, shell := range []string{"dash", "bash"} {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()

			state := lettersFolder(t, t.TempDir())

			// The slot is never free, and the wait between two tries ends the script.
			script := "flock() { return 1; }\nsleep() { exit 0; }\n" + slotScripts(t, state, "echo ran")["a job of a scheduler's host"]

			out, err := inShell(t, shell, script).CombinedOutput()
			require.NoError(t, err, string(out))
			assert.FileExists(t, filepath.Join(state, "u"+host.WaitingSuffix))
		})
	}
}

func TestBankAfterJob_LeavesOutTheRunningJobUnderAWorkRootWithLettersInDash(t *testing.T) { //nolint:paralleltest // sets the git environment
	isolate(t)
	dashInTheCLocale(t)

	parent, _ := workRoot(t)
	root := lettersFolder(t, parent)
	folder, _ := jobFolderIn(t, root, "beehest-gate-a-1")
	look := func() error { return host.BankAfterJob(t.Context(), tool("git"), tool("find"), tool("dash"), root, "") }

	require.ErrorIs(t, look(), host.ErrUnbanked, "control: no job holds the folder")

	hold(t, folder)

	// The folder of the running job is the only one with a repository, so a look that leaves it out finds none.
	require.ErrorIs(t, look(), host.ErrNoRepos, "the job of the folder answers for its commit")
}

// kept is a real program that keeps the result of its last call.
type kept struct {
	proc.Runner

	last *model.CommandResult
}

func (k kept) Run(ctx context.Context, args []string) model.CommandResult {
	*k.last = k.Runner.Run(ctx, args)

	return *k.last
}

func TestEnsureUnused_SeesAUserOfAFolderWithLettersInDash(t *testing.T) { //nolint:paralleltest // sets the locale
	if runtime.GOOS != "linux" {
		t.Skip("the scan reads /proc")
	}

	dashInTheCLocale(t)

	folder := lettersFolder(t, t.TempDir())

	user := exec.CommandContext(t.Context(), "sleep", "60")
	user.Dir = folder
	require.NoError(t, user.Start())

	t.Cleanup(func() {
		assert.NoError(t, user.Process.Kill())

		var killed *exec.ExitError
		assert.ErrorAs(t, user.Wait(), &killed)
	})

	// Only the resolved path matches a process that holds a folder which is asked for by a link.
	link := filepath.Join(t.TempDir(), "lane")
	require.NoError(t, os.Symlink(folder, link))

	sh := kept{Runner: tool("dash"), last: &model.CommandResult{}}

	// The scan can fail on the processes of other users, so the test reads the link that the scan found.
	require.Error(t, host.EnsureUnused(t.Context(), sh, link))
	assert.Contains(t, sh.last.Stdout, fmt.Sprintf("/proc/%d/", user.Process.Pid), sh.last.Stderr)
}
