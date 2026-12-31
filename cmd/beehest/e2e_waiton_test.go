package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestWithFileEnd_GivesTheStateAndTheLastLinesOfTheFile(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "serve.err")
	lines := make([]string, 0, e2eEndLines+1)

	for i := range e2eEndLines + 1 {
		lines = append(lines, fmt.Sprintf("line %d", i))
	}

	require.NoError(t, os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), e2eFileMode))

	got := withFileEnd(func() string { return "the status" }, path)()

	assert.Equal(t, "the status; the end of the file:\n"+strings.Join(lines[1:], "\n"), got)
}

func TestWithFileEnd_GivesTheStartOfADumpThatIsBeforeTheEnd(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "serve.err")
	lines := []string{"step one done", "SIGQUIT: quit", "PC=0x1"}

	for i := range e2eEndLines {
		lines = append(lines, fmt.Sprintf("r%d 0x0", i))
	}

	require.NoError(t, os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), e2eFileMode))

	got := withFileEnd(func() string { return "the status" }, path)()

	assert.Equal(t, "the status; the start of a dump in the file:\nSIGQUIT: quit\nPC=0x1; the end of the file:\n"+strings.Join(lines[3:], "\n"), got)
}

func TestWithFileEnd_SaysThatTheFileCannotBeRead(t *testing.T) {
	t.Parallel()

	got := withFileEnd(func() string { return "the status" }, filepath.Join(t.TempDir(), "none"))()

	assert.Contains(t, got, "the status; the file cannot be read: ")
}

// failures records the failure texts of a wait, as ts.Fatalf does for a script.
type failures struct{ texts []string }

func (f *failures) fail(format string, args ...any) {
	f.texts = append(f.texts, fmt.Sprintf(format, args...))
}

// runsOf writes a runs folder with one record for each pid and returns it.
func runsOf(t *testing.T, pids ...int) string {
	t.Helper()

	tmp := t.TempDir()
	folder := e2eRunsFolder(tmp)
	require.NoError(t, os.MkdirAll(folder, e2eFolderMode))

	for _, pid := range pids {
		require.NoError(t, os.WriteFile(filepath.Join(folder, strconv.Itoa(pid)), nil, e2eFileMode))
	}

	return folder
}

// endedPid is the pid of a process that ran and was waited for.
func endedPid(t *testing.T) int {
	t.Helper()

	command := exec.CommandContext(t.Context(), "true")
	require.NoError(t, command.Run())

	return command.Process.Pid
}

func TestWaitOn_ReturnsWhenTheFactIsRecorded(t *testing.T) {
	t.Parallel()

	var got failures

	reads := 0

	waitOn(got.fail, e2eWaiting{what: "the file", runs: runsOf(t, os.Getpid()), bound: time.Minute, found: func() bool {
		reads++

		return reads == 3
	}})

	assert.Equal(t, 3, reads)
	assert.Empty(t, got.texts)
}

// recordsOnce is a fact that is absent and, at its first read, records a run that began and ended during the wait.
func recordsOnce(t *testing.T, folder string, reads *int) func() bool {
	t.Helper()

	return func() bool {
		*reads++

		if *reads == 1 {
			require.NoError(t, os.WriteFile(filepath.Join(folder, strconv.Itoa(endedPid(t))), nil, e2eFileMode))
		}

		return false
	}
}

func TestWaitOn_FailsAtOnceWhenARunBeganAndEndedDuringTheWaitAndTheFactIsAbsent(t *testing.T) {
	t.Parallel()

	var got failures

	reads := 0
	folder := runsOf(t)

	waitOn(got.fail, e2eWaiting{what: "the file", runs: folder, bound: time.Minute, state: func() string { return "item-7-r1 running" }, found: recordsOnce(t, folder, &reads)})

	assert.Equal(t, 2, reads, "one read records the run, one follows the end")
	assert.Equal(t, []string{"every run of the script ended and the file is not there; item-7-r1 running"}, got.texts)
}

func TestWaitOn_ReturnsAFactThatTheEndOfTheRunWrote(t *testing.T) {
	t.Parallel()

	var got failures

	reads := 0
	folder := runsOf(t)
	record := recordsOnce(t, folder, &reads)

	waitOn(got.fail, e2eWaiting{what: "the file", runs: folder, bound: time.Minute, found: func() bool { return record() || reads == 2 }})

	assert.Empty(t, got.texts)
}

func TestWaitOn_FailsAtOnceWhenTheEndedChannelIsClosedAndTheFactIsAbsent(t *testing.T) {
	t.Parallel()

	var got failures

	ended := make(chan struct{})
	close(ended)

	waitOn(got.fail, e2eWaiting{what: "the file", ended: ended, bound: time.Minute, found: func() bool { return false }})

	assert.Equal(t, []string{"the run ended and the file is not there"}, got.texts)
}

func TestWaitOn_IgnoresARunThatEndedBeforeTheWaitBegan(t *testing.T) {
	t.Parallel()

	var got failures

	waitOn(got.fail, e2eWaiting{what: "the file", runs: runsOf(t, endedPid(t)), bound: 2 * e2ePoll, found: func() bool { return false }})

	require.Len(t, got.texts, 1)
	assert.Contains(t, got.texts[0], "waited 200ms for the file")
}

func TestWaitOn_KeepsWaitingWhileAnotherRunLives(t *testing.T) {
	t.Parallel()

	var got failures

	reads := 0
	folder := runsOf(t, os.Getpid())

	waitOn(got.fail, e2eWaiting{what: "the file", runs: folder, bound: 3 * e2ePoll, found: recordsOnce(t, folder, &reads)})

	require.Len(t, got.texts, 1)
	assert.Contains(t, got.texts[0], "waited 300ms for the file")
}

func TestRunsEndedSince_NeedsANewRecordAndNoLiveProcess(t *testing.T) {
	t.Parallel()

	ended := endedPid(t)
	none := map[string]bool{}

	assert.False(t, runsEndedSince(filepath.Join(t.TempDir(), "none"), none), "no folder")
	assert.False(t, runsEndedSince(runsOf(t), none), "no record")
	assert.False(t, runsEndedSince(runsOf(t, os.Getpid()), none), "a live process")
	assert.True(t, runsEndedSince(runsOf(t, ended), none), "an ended process")
	assert.False(t, runsEndedSince(runsOf(t, ended), map[string]bool{strconv.Itoa(ended): true}), "an ended process of before")
	assert.False(t, runsEndedSince(runsOf(t, ended, os.Getpid()), none), "an ended process beside a live one")

	folder := runsOf(t, ended)
	require.NoError(t, os.WriteFile(filepath.Join(folder, "not-a-pid"), nil, e2eFileMode))
	assert.False(t, runsEndedSince(folder, none), "a record that is no pid")
}

func TestRecordRun_RecordsTheProcessOfRunAndServeOnly(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		args   []string
		record bool
	}{
		{[]string{"run", "7"}, true},
		{[]string{"serve"}, true},
		{[]string{"status"}, false},
		{nil, false},
	} {
		tmp := t.TempDir()
		require.NoError(t, recordRun(tmp, tc.args))

		_, err := os.Stat(filepath.Join(e2eRunsFolder(tmp), strconv.Itoa(os.Getpid())))
		assert.Equal(t, tc.record, err == nil, "args %v", tc.args)
	}
}

func TestRecordRun_RefusesAFolderItCannotMake(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, e2eFileMode))

	require.Error(t, recordRun(file, []string{"run"}))
}

func TestMergePR_EndsItsBarrierWithItsOwnContext(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	remote, work, dir := filepath.Join(root, "remote.git"), filepath.Join(root, "work"), filepath.Join(root, "forge")
	require.NoError(t, os.MkdirAll(work, e2eFolderMode))
	require.NoError(t, os.MkdirAll(dir, e2eFolderMode))

	hostGit(t, root, "init", "-q", "--bare", "-b", "main", remote)
	hostGit(t, work, "init", "-q", "-b", "main")
	require.NoError(t, os.WriteFile(filepath.Join(work, "a.txt"), []byte("a"), e2eFileMode))
	hostGit(t, work, "add", "a.txt")
	hostGit(t, work, "commit", "-q", "-m", "base")
	hostGit(t, work, "push", "-q", remote, "main")
	hostGit(t, work, "checkout", "-q", "-b", "feature")
	require.NoError(t, os.WriteFile(filepath.Join(work, "b.txt"), []byte("b"), e2eFileMode))
	hostGit(t, work, "add", "b.txt")
	hostGit(t, work, "commit", "-q", "-m", "feature")
	hostGit(t, work, "push", "-q", remote, "feature")

	// The barrier names a task that never ends, so only the context of the merge can end the wait before the bound of a forge with no script.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "pause-after-merge"), []byte("c\n"), e2eFileMode))

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	sha := hostGit(t, work, "rev-parse", "HEAD")
	start := time.Now()
	err := swarmForgeAt{remote: remote, dir: dir}.MergePR(ctx, 1, sha)

	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), e2eWait/2, "the barrier ends with the context, not at its bound")
	assert.FileExists(t, filepath.Join(dir, "merged-1"), "the merge is recorded before the barrier")
}

func TestBarrierBound_LastsUntilTheScriptGivesUp(t *testing.T) {
	t.Parallel()

	forge := swarmForgeAt{dir: t.TempDir()}
	assert.Equal(t, e2eWait, forge.barrierBound(), "a forge folder with no script")

	end := strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10)
	require.NoError(t, os.WriteFile(forge.path(swarmEndFile), []byte(end), e2eFileMode))

	assert.InDelta(t, time.Hour, forge.barrierBound(), float64(time.Minute))
}

func TestPauseAfterMerge_EndsAtOnceWhenTheContextIsDone(t *testing.T) {
	t.Parallel()

	forge := barrierForge(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	start := time.Now()
	err := forge.pauseAfterMerge(ctx, time.Minute)

	require.ErrorIs(t, err, context.Canceled)
	assert.Less(t, time.Since(start), 10*time.Second, "the wait ends with the context, not at its bound of a minute")
}

func TestPauseAfterMerge_FailsAtTheBoundWhenNothingOpensTheBarrier(t *testing.T) {
	t.Parallel()

	require.ErrorIs(t, barrierForge(t).pauseAfterMerge(context.Background(), time.Millisecond), errBarrierClosed)
}

func TestPauseAfterMerge_ReturnsWhenTheTaskHasEnded(t *testing.T) {
	t.Parallel()

	forge := barrierForge(t)
	require.NoError(t, os.WriteFile(filepath.Join(forge.dir, "..", "ended-c"), nil, e2eFileMode))

	require.NoError(t, forge.pauseAfterMerge(context.Background(), time.Minute))
}

func TestPauseAfterMerge_HoldsNoBarrierWithoutTheFile(t *testing.T) {
	t.Parallel()

	forge := swarmForgeAt{dir: filepath.Join(t.TempDir(), "forge")}

	require.NoError(t, forge.pauseAfterMerge(context.Background(), time.Millisecond))
}

// barrierForge is a forge folder whose barrier file names the task c.
func barrierForge(t *testing.T) swarmForgeAt {
	t.Helper()

	dir := filepath.Join(t.TempDir(), "forge")
	require.NoError(t, os.MkdirAll(dir, e2eFolderMode))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "pause-after-merge"), []byte("c\n"), e2eFileMode))

	return swarmForgeAt{dir: dir}
}

// pushedForge is a forge over a bare repository whose branches 7 and 8 are pushed.
func pushedForge(t *testing.T) swarmForgeAt {
	t.Helper()

	root := t.TempDir()
	remote, work, dir := filepath.Join(root, "remote.git"), filepath.Join(root, "work"), filepath.Join(root, "forge")
	require.NoError(t, os.MkdirAll(work, e2eFolderMode))
	require.NoError(t, os.MkdirAll(dir, e2eFolderMode))

	hostGit(t, root, "init", "-q", "--bare", "-b", "main", remote)
	hostGit(t, work, "init", "-q", "-b", "main")
	require.NoError(t, os.WriteFile(filepath.Join(work, "a.txt"), []byte("a"), e2eFileMode))
	hostGit(t, work, "add", "a.txt")
	hostGit(t, work, "commit", "-q", "-m", "base")
	hostGit(t, work, "push", "-q", remote, "main")

	for _, branch := range []string{"7", "8"} {
		hostGit(t, work, "push", "-q", remote, "main:refs/heads/"+branch)
	}

	return swarmForgeAt{remote: remote, dir: dir}
}

func TestCreatePR_RecordsTheBaseOfTheRequest(t *testing.T) {
	t.Parallel()

	forge := pushedForge(t)

	number, err := forge.CreatePR(t.Context(), model.NewPull{Head: "8", Base: "7"})
	require.NoError(t, err)
	assert.Equal(t, 2, number, "a pushed branch is a pull request without the file open-on-create")

	got, err := os.ReadFile(filepath.Join(forge.dir, "opened-2"))
	require.NoError(t, err)
	assert.Equal(t, "7\n", string(got), "the file holds the base that the call asked for")
	assert.NoFileExists(t, filepath.Join(forge.dir, "opened-1"), "the other pull request has no record")

	_, err = forge.CreatePR(t.Context(), model.NewPull{Head: "9", Base: "main"})
	require.Error(t, err, "a branch that the remote lacks has no pull request")

	_, err = forge.CreatePR(t.Context(), model.NewPull{Head: "8", Base: "9"})
	require.ErrorContains(t, err, "the base 9 is not a branch of the repository")
}

func TestPRView_AStackedPullRequestTargetsTheBranchOfItsParentUntilTheParentMerges(t *testing.T) {
	t.Parallel()

	forge := pushedForge(t)

	number, err := forge.CreatePR(t.Context(), model.NewPull{Head: "8", Base: "7"})
	require.NoError(t, err)

	view, err := forge.PRView(t.Context(), number)
	require.NoError(t, err)
	assert.Equal(t, "7", model.Deref(view.BaseRefName))

	require.NoError(t, os.WriteFile(forge.path("merged-1"), []byte("2026-01-01T00:00:00Z"), e2eFileMode))

	view, err = forge.PRView(t.Context(), number)
	require.NoError(t, err)
	assert.Equal(t, "main", model.Deref(view.BaseRefName))
}

func TestCreatePR_OpensTheBranchOnlyWithTheFileOpenOnCreate(t *testing.T) {
	t.Parallel()

	forge := pushedForge(t)
	require.NoError(t, os.WriteFile(filepath.Join(forge.dir, "open-on-create"), nil, e2eFileMode))

	branches, err := forge.branches(t.Context())
	require.NoError(t, err)
	assert.Empty(t, branches, "a pushed branch is no pull request before the call")

	number, err := forge.CreatePR(t.Context(), model.NewPull{Head: "8", Base: "7"})
	require.NoError(t, err)
	assert.Equal(t, 1, number)

	branches, err = forge.branches(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"8"}, branches, "only the named branch became a pull request")

	got, err := os.ReadFile(filepath.Join(forge.dir, "opened-1"))
	require.NoError(t, err)
	assert.Equal(t, "7\n", string(got))

	_, err = forge.CreatePR(t.Context(), model.NewPull{Head: "9", Base: "main"})
	require.Error(t, err, "a branch that the remote lacks cannot become a pull request")
}

func TestWaitOn_ARunThatMakesStepsKeepsTheWaitOpenPastTheBound(t *testing.T) {
	t.Parallel()

	var got failures

	made := 0

	waitOn(got.fail, e2eWaiting{what: "the file", runs: runsOf(t, os.Getpid()), bound: 100 * time.Millisecond, found: func() bool { return made >= 3 }, steps: func() int {
		made++

		return made
	}})

	assert.Empty(t, got.texts)
}

func TestWaitOn_ARunThatMakesNoNewStepFailsAtTheBound(t *testing.T) {
	t.Parallel()

	var got failures

	waitOn(got.fail, e2eWaiting{what: "the file", runs: runsOf(t, os.Getpid()), bound: 100 * time.Millisecond, found: func() bool { return false }, steps: func() int { return 7 }})

	assert.Equal(t, []string{"waited 100ms for the file; the run made 7 steps"}, got.texts)
}

func TestWaitOn_ARunThatMakesStepsWithoutEndFailsAtTheLastWindow(t *testing.T) {
	t.Parallel()

	var got failures

	made := 0

	waitOn(got.fail, e2eWaiting{what: "the file", runs: runsOf(t, os.Getpid()), bound: 20 * time.Millisecond, found: func() bool { return false }, steps: func() int {
		made++

		return made
	}})

	assert.Equal(t, []string{"waited 100ms for the file; the run made 6 steps"}, got.texts)
}

func TestWaitOn_ARunThatMakesStepsFailsAtTheEndOfTheWait(t *testing.T) {
	t.Parallel()

	var got failures

	made := 0

	waitOn(got.fail, e2eWaiting{what: "the file", runs: runsOf(t, os.Getpid()), bound: 100 * time.Millisecond, end: time.Now().Add(250 * time.Millisecond), found: func() bool { return false }, steps: func() int {
		made++

		return made
	}})

	require.Len(t, got.texts, 1)
	assert.Contains(t, got.texts[0], "for the file; the run made ")
	assert.Less(t, made, e2eWindows+1, "the end of the wait comes before the last window")
}
