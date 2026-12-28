package host_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

// tool is a real program of this machine.
func tool(name string) proc.Runner { return proc.NewExecRunner(name, "") }

// before runs a hook before each call of a real program, so a test forces what another job does in the middle of a look.
type before struct {
	proc.Runner

	hook func(args []string)
}

func (b before) Run(ctx context.Context, args []string) model.CommandResult {
	b.hook(args)

	return b.Runner.Run(ctx, args)
}

// jobFolderIn makes the folder of a job below root, with the marker and a clone in it that holds one commit on no remote. It returns the folder and the clone.
func jobFolderIn(t *testing.T, root, name string) (folder, clone string) {
	t.Helper()

	folder = filepath.Join(root, name)
	clone = filepath.Join(folder, "tree")
	require.NoError(t, os.MkdirAll(clone, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(folder, model.JobMarker), nil, 0o600))
	git(t, clone, "init")
	commit(t, clone, "w")

	return folder, clone
}

// hold takes the lock of a folder, as a job does for as long as it lives.
func hold(t *testing.T, folder string) {
	t.Helper()
	lockAs(t, folder, syscall.LOCK_EX)
}

// lockAs takes the lock of a folder, for one holder or for many, until the test ends.
func lockAs(t *testing.T, folder string, how int) {
	t.Helper()

	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("flock is not on PATH")
	}

	lock, err := os.Open(folder) //nolint:gosec // a folder of the test
	require.NoError(t, err)
	require.NoError(t, syscall.Flock(int(lock.Fd()), how|syscall.LOCK_NB))
	t.Cleanup(func() { assert.NoError(t, lock.Close()) })
}

// afterJob is the look at root at the end of a job with no folder, with the real programs.
func afterJob(t *testing.T, root, private string) error {
	t.Helper()

	return host.BankAfterJob(t.Context(), tool("git"), tool("find"), tool("sh"), root, private)
}

func TestBankAfterJob_LeavesOutTheFolderOfAJobThatRuns(t *testing.T) { //nolint:paralleltest // sets the git environment
	isolate(t)

	for _, name := range []string{"beehest-gate-a-1", "beehest-gate-ü b\n-2"} {
		root, _ := workRoot(t)
		folder, _ := jobFolderIn(t, root, name)
		require.ErrorIs(t, afterJob(t, root, ""), host.ErrUnbanked, "control: no job holds the folder %q", name)

		hold(t, folder)

		require.NoError(t, afterJob(t, root, ""), "the job of the folder %q answers for its commit", name)

		// A clone that git still makes: the repository is there and cannot be read.
		require.NoError(t, os.WriteFile(filepath.Join(folder, "tree", ".git", "HEAD"), []byte("half"), 0o600))
		require.NoError(t, afterJob(t, root, ""), "the job of the folder %q answers for its half-made clone", name)
	}
}

func TestBankAfterJob_ReportsWorkThatNoRunningJobAnswersFor(t *testing.T) { //nolint:paralleltest,tparallel // t.Setenv forbids a parallel parent; the subtests run in parallel
	isolate(t)

	for name, plant := range map[string]func(t *testing.T, root string) string{
		"the_job_was_killed": func(t *testing.T, root string) string {
			t.Helper()

			_, clone := jobFolderIn(t, root, "beehest-gate-dead-1")

			return clone
		},
		"another_look_reads_the_lock_of_the_killed_job": func(t *testing.T, root string) string {
			t.Helper()

			folder, clone := jobFolderIn(t, root, "beehest-gate-dead-1")
			lockAs(t, folder, syscall.LOCK_SH)

			return clone
		},
		"a_locked_folder_with_no_marker": func(t *testing.T, root string) string {
			t.Helper()

			folder, clone := jobFolderIn(t, root, "person")
			require.NoError(t, os.Remove(filepath.Join(folder, model.JobMarker)))
			hold(t, folder)

			return clone
		},
		"a_name_that_starts_as_the_folder_of_a_running_job": func(t *testing.T, root string) string {
			t.Helper()

			folder, _ := jobFolderIn(t, root, "beehest-gate-live-1")
			hold(t, folder)

			_, clone := jobFolderIn(t, root, "beehest-gate-live-12")

			return clone
		},
		"a_repository_that_cannot_be_read": func(t *testing.T, root string) string {
			t.Helper()

			clone := filepath.Join(root, "damaged")
			require.NoError(t, os.MkdirAll(filepath.Join(clone, ".git"), 0o750))

			return clone
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root, _ := workRoot(t)
			clone := plant(t, root)

			err := afterJob(t, root, "")

			require.ErrorIs(t, err, host.ErrUnbanked)
			assert.ErrorContains(t, err, clone+" ")
		})
	}
}

func TestBankAfterJob_PushesTheWorkOfADeadJobAndNothingOfAJobThatRuns(t *testing.T) { //nolint:paralleltest // sets the git environment
	isolate(t)

	root, _ := workRoot(t)
	folder, live := jobFolderIn(t, root, "beehest-gate-live-1")
	hold(t, folder)

	_, dead := jobFolderIn(t, root, "beehest-gate-dead-1")
	commit(t, dead, "only in the dead clone")

	private := bare(t, dead, privateURL)
	git(t, live, "config", "url."+private+".insteadOf", privateURL)

	require.NoError(t, afterJob(t, root, privateURL))
	assert.Equal(t, []string{bankedRef(git(t, dead, "rev-parse", "HEAD"))}, refsOf(t, private))
}

func TestBankAfterJob_AFolderThatGoesAwayBetweenTwoReadsIsNoRefusal(t *testing.T) { //nolint:paralleltest // sets the git environment
	isolate(t)

	root, _ := workRoot(t)
	folder, _ := jobFolderIn(t, root, "beehest-gate-ends-1")
	gone := false

	ends := before{Runner: tool("git"), hook: func(args []string) {
		if !gone && slices.Contains(args, "worktree") && slices.Contains(args, filepath.Join(folder, "tree")) {
			gone = true

			assert.NoError(t, os.RemoveAll(folder))
		}
	}}

	require.NoError(t, host.BankAfterJob(t.Context(), ends, tool("find"), tool("sh"), root, ""))
	assert.True(t, gone, "control: the folder went away in the middle of the read")
}

// movingTest is the `test` that find runs, first for `<repository>/objects/../refs`. For the first bare repository that find visits it moves the other one out of the root, so find meets a name that it listed and that is gone.
const movingTest = `#!/bin/sh
here=$(cd "$2/.." && pwd) && root=$(dirname "$here")
for d in "$root"/*.git; do
  [ -d "$AWAY/moved" ] && break
  [ "$d" = "$here" ] || mv "$d" "$AWAY/moved"
done
exec /bin/test "$@"
`

func TestBankAfterJob_AFolderThatGoesAwayDuringTheListIsNoRefusal(t *testing.T) {
	if _, err := os.Stat("/bin/test"); err != nil {
		t.Skip("this machine has no /bin/test")
	}

	isolate(t)

	root, away, bin := filepath.Join(t.TempDir(), "root"), t.TempDir(), t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(bin, "test"), movingTest))
	t.Setenv("AWAY", away)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH")) //nolint:forbidigo // the test puts its own test first

	for _, name := range []string{"one.git", "two.git"} {
		git(t, t.TempDir(), "init", "--bare", filepath.Join(root, name))
	}

	require.NoError(t, afterJob(t, root, ""))
	assert.DirExists(t, filepath.Join(away, "moved"), "control: a repository went away while find ran")
}

func TestBankAfterJob_AFolderThatGetsANewNameDuringTheLookIsReportedByThatName(t *testing.T) { //nolint:paralleltest // sets the git environment
	isolate(t)

	root, _ := workRoot(t)
	folder, clone := jobFolderIn(t, root, "beehest-gate-dead-1")
	moved := filepath.Join(root, "kept")

	rename := before{Runner: tool("git"), hook: func(args []string) {
		if slices.Contains(args, "worktree") && slices.Contains(args, clone) {
			assert.NoError(t, os.Rename(folder, moved))
		}
	}}

	err := host.BankAfterJob(t.Context(), rename, tool("find"), tool("sh"), root, "")

	require.ErrorIs(t, err, host.ErrUnbanked)
	assert.ErrorContains(t, err, filepath.Join(moved, "tree"))
}

func TestBankAfterJob_AHostThatCannotReadTheLocksReportsTheFolder(t *testing.T) { //nolint:paralleltest // sets the git environment
	isolate(t)

	root, _ := workRoot(t)
	folder, clone := jobFolderIn(t, root, "beehest-gate-live-1")
	hold(t, folder)

	flock := func(code int) string { return "flock() { return " + strconv.Itoa(code) + "; }; " }

	for name, shell := range map[string]proc.Runner{
		"no answer":             proctest.Always(model.CommandResult{ExitCode: 255, Stdout: folder + "\x00"}),
		"no flock":              withPrelude{flock(127)},
		"a flock that fails":    withPrelude{flock(71)},
		"a lock that is free":   withPrelude{flock(0)},
		"no folder of a job":    proctest.Always(model.CommandResult{}),
		"a folder of elsewhere": proctest.Always(model.CommandResult{Stdout: "/elsewhere\x00"}),
	} {
		err := host.BankAfterJob(t.Context(), tool("git"), tool("find"), shell, root, "")

		require.ErrorIs(t, err, host.ErrUnbanked, name)
		require.ErrorContains(t, err, clone, name)
	}

	require.NoError(t, host.BankAfterJob(t.Context(), tool("git"), tool("find"), withPrelude{flock(1)}, root, ""), "control: code 1 says that a job holds the lock")
}

// withPrelude is a real sh that runs some words before the script.
type withPrelude struct{ words string }

func (p withPrelude) Run(ctx context.Context, args []string) model.CommandResult {
	return tool("sh").Run(ctx, append([]string{"-c", p.words + args[1]}, args[2:]...))
}

// refusingFind is a find that always fails. When each is set, each failure has its own text.
type refusingFind struct {
	calls int
	each  bool
	hook  func()
}

func (f *refusingFind) Run(context.Context, []string) model.CommandResult {
	f.calls++

	if f.hook != nil {
		f.hook()
	}

	text := "Permission denied"
	if f.each {
		text += " " + strconv.Itoa(f.calls)
	}

	return model.CommandResult{ExitCode: 1, Stderr: text}
}

func TestBankAfterJob_AListThatKeepsFailingIsARefusalAfterAFewLooks(t *testing.T) {
	t.Parallel()

	same, each := &refusingFind{}, &refusingFind{each: true}

	require.ErrorContains(t, host.BankAfterJob(t.Context(), tool("git"), same, tool("sh"), "/work", ""), "scan /work for repositories: exit 1: Permission denied")
	assert.Equal(t, 2, same.calls, "the second look gives the same reason")

	require.ErrorContains(t, host.BankAfterJob(t.Context(), tool("git"), each, tool("sh"), "/work", ""), "Permission denied 3")
	assert.Equal(t, 3, each.calls)
}

func TestBankAfterJob_ACanceledLookStartsNoNewOne(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	find := &refusingFind{each: true, hook: cancel}

	require.Error(t, host.BankAfterJob(ctx, tool("git"), find, tool("sh"), "/work", ""))
	assert.Equal(t, 1, find.calls)
}

func TestBankFolder_AFolderThatTheNextJobDeletesDuringTheLookHoldsNoWork(t *testing.T) { //nolint:paralleltest // sets the git environment
	isolate(t)

	folder, clone := jobFolderIn(t, t.TempDir(), "beehest-gate-dead-1")
	require.ErrorIs(t, host.BankFolder(t.Context(), tool("git"), tool("find"), tool("test"), folder, ""), host.ErrUnbanked, "control: the folder stays")

	sweep := before{Runner: tool("git"), hook: func(args []string) {
		if slices.Contains(args, "worktree") && slices.Contains(args, clone) {
			assert.NoError(t, os.RemoveAll(folder))
		}
	}}

	err := host.BankFolder(t.Context(), sweep, tool("find"), tool("test"), folder, "")

	require.ErrorIs(t, err, host.ErrNoRepos)
	assert.NotErrorIs(t, err, host.ErrUnbanked)
}

func TestTeardown_KeepsTheHostUpForTheFolderOfAJobThatRuns(t *testing.T) { //nolint:paralleltest // sets the git environment
	isolate(t)

	root, _ := workRoot(t)
	folder, clone := jobFolderIn(t, root, "beehest-gate-live-1")
	hold(t, folder)
	require.NoError(t, afterJob(t, root, ""), "control: the end of a job leaves the folder out")

	h := &orderHost{stubHost: stubHost{root: root}}

	err := host.Teardown(t.Context(), h, tool("git"), tool("find"), "")

	require.ErrorIs(t, err, host.ErrUnbanked)
	require.ErrorContains(t, err, clone)
	assert.Zero(t, h.downs)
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
