package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec/gitexectest"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
	"github.com/tobocop2/beehest/internal/store"
)

var errFake = errors.New("fake failure")

// scripted is a proc.Runner that records its arguments and returns one result.
type scripted struct {
	result model.CommandResult
	args   *[]string
}

func (s scripted) Run(_ context.Context, args []string) model.CommandResult {
	if s.args != nil {
		*s.args = args
	}

	return s.result
}

type treeAt string

func (t treeAt) Path(context.Context, string, string) (string, error) { return string(t), nil }

func (t treeAt) Holds(context.Context, string, string, string, string) (model.BranchPlace, error) {
	return model.BranchPlace{}, nil
}

func (t treeAt) Ensure(context.Context, string, string, string, string) (string, error) {
	return string(t), nil
}

type treeFails struct{}

func (treeFails) Path(context.Context, string, string) (string, error) { return "", errFake }

func (treeFails) Holds(context.Context, string, string, string, string) (model.BranchPlace, error) {
	return model.BranchPlace{}, nil
}

func (treeFails) Ensure(context.Context, string, string, string, string) (string, error) {
	return "", errFake
}

func TestWorktrees_PathIsTheFolderThatGitListsAsAWorktree(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	dir := filepath.Join(root, "p", "bb-1")
	require.NoError(t, os.MkdirAll(dir, 0o700))

	other := filepath.Join(root, "p", "bb-2")
	require.NoError(t, os.MkdirAll(other, 0o700))

	for _, tree := range []string{dir, other} {
		require.NoError(t, os.WriteFile(filepath.Join(tree, ".git"), nil, 0o600))
	}

	tests := []struct {
		name    string
		item    string
		result  model.CommandResult
		want    string
		wantErr string
	}{
		{"listed", "bb-1", model.CommandResult{Stdout: "worktree /nowhere\n\nworktree " + dir + "\nHEAD abc\n"}, dir, ""},
		{"not listed", "bb-2", model.CommandResult{Stdout: "worktree " + dir + "\n"}, "", ""},
		{"no folder", "bb-3", model.CommandResult{}, "", ""},
		{"git fails", "bb-1", model.CommandResult{ExitCode: 128, Stderr: "not a repository"}, "", "exited with code 128: not a repository"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			var asked *[]string

			trees := worktrees{root: root, repos: t.TempDir(), git: func(string) proc.Runner { return scripted{result: test.result, args: asked} }}

			got, err := trees.Path(t.Context(), "p", test.item)
			if test.wantErr != "" {
				require.ErrorContains(t, err, test.wantErr)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, test.want, got)
		})
	}
}

func TestWorktrees_AskGitToListTheWorktreesInTheItemFolder(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "p", "1_2E5", ".git"), 0o700))

	var (
		asked []string
		inDir string
	)

	trees := worktrees{root: root, repos: t.TempDir(), git: func(dir string) proc.Runner {
		inDir = dir

		return scripted{args: &asked}
	}}

	_, err := trees.Path(t.Context(), "p", "1.5")
	require.NoError(t, err)
	assert.Equal(t, []string{"worktree", "list", "--porcelain"}, asked)
	assert.Equal(t, filepath.Join(root, "p", "1_2E5"), inDir)
}

func TestWorktrees_TheFolderOfAnItemHoldsOnlyLettersDigitsAndFewMarks(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	item := "review#5 \"x\"/y"

	var inDir string

	folder := filepath.Join(root, "p", model.SafeName(item))
	require.NoError(t, os.MkdirAll(filepath.Join(folder, ".git"), 0o700))

	trees := worktrees{root: root, repos: t.TempDir(), git: func(dir string) proc.Runner {
		inDir = dir

		return scripted{args: new([]string)}
	}}

	_, err := trees.Path(t.Context(), "p", item)
	require.NoError(t, err)

	rel, err := filepath.Rel(root, inDir)
	require.NoError(t, err)
	assert.Regexp(t, `^[A-Za-z0-9._/-]+$`, rel)
}

func TestWorktrees_AFolderThatCannotBeReadIsAnError(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	// A file where the project folder should be makes the item folder unreadable (ENOTDIR).
	require.NoError(t, os.WriteFile(filepath.Join(root, "p"), nil, 0o600))

	_, err := worktrees{root: root}.Path(t.Context(), "p", "1")
	require.ErrorContains(t, err, "read the folder")
}

func TestWorktrees_ALinkThatCannotBeFollowedIsAnError(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "p"), 0o700))
	require.NoError(t, os.Symlink(filepath.Join(root, "gone"), filepath.Join(root, "p", "1")))

	got, err := worktrees{root: root}.Path(t.Context(), "p", "1")
	require.ErrorIs(t, err, worktree.ErrLinkedFolder)
	assert.Empty(t, got)
}

type fakeHost struct {
	host.Host

	state     model.JobState
	submitErr error
	waitErr   error
	spec      model.JobSpec
	log       string
	// waitPlace is the place that the context of the last Wait carried.
	waitPlace uint
}

func (*fakeHost) WorkRoot(context.Context) (string, error) { return "/home/ob", nil }

// Log gives no log: the gate reads the log of every failed job, and this host keeps none.
// A test that sets log gets it.
func (f *fakeHost) Log(context.Context, model.JobID) (string, error) {
	if f.log == "" {
		return "", errFake
	}

	return f.log, nil
}

func (f *fakeHost) Submit(_ context.Context, spec model.JobSpec) (model.JobID, error) {
	f.spec = spec

	return "job-1", f.submitErr
}

func (*fakeHost) Status(context.Context) (model.HostStatus, error) {
	return model.HostStatus{Disk: model.DiskReading{FreeBytes: 1 << 40, Readable: true}}, nil
}

func (f *fakeHost) Wait(ctx context.Context, _ model.JobID) (model.JobState, error) {
	f.waitPlace = host.Place(ctx)

	return f.state, f.waitErr
}

func TestNewWorktrees_RunGitInTheFolderAndKeepTheTreesUnderTheStateFolder(t *testing.T) {
	t.Parallel()

	state := t.TempDir()
	trees := newWorktrees(nil, flow.Options{StateDir: state}, nil, nil, gitexectest.Guard())

	assert.Equal(t, filepath.Join(state, "trees"), trees.root)
	assert.Equal(t, filepath.Join(state, "repos"), trees.repos)
	clone := filepath.Join(state, "repos", "p")
	require.NoError(t, os.MkdirAll(clone, 0o700))
	runGit(t, clone, "init", "-q")
	assert.Equal(t, 0, trees.git(clone).Run(t.Context(), []string{"--version"}).ExitCode, "a clone of the repos folder runs git")
	assert.Equal(t, 128, trees.git(t.TempDir()).Run(t.Context(), []string{"--version"}).ExitCode, "a folder outside the state folder runs no git")
}

func TestNewWorktrees_EveryGitCallRefusesToPromptForCredentials(t *testing.T) {
	state := evaluated(t, t.TempDir())
	clone := filepath.Join(state, "repos", "p")
	require.NoError(t, os.MkdirAll(filepath.Join(clone, ".git"), 0o700))

	bin := t.TempDir()
	seen := filepath.Join(bin, "seen")
	require.NoError(t, exectest.Write(filepath.Join(bin, "git"), "#!/bin/sh\necho \"prompt=${GIT_TERMINAL_PROMPT-unset}\" >> "+seen+"\n"))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")

	newWorktrees(nil, flow.Options{StateDir: state}, nil, nil, gitexectest.Unconfined()).git(clone).Run(t.Context(), []string{"status"})

	data, err := os.ReadFile(seen) //nolint:gosec // a file of the test
	require.NoError(t, err)
	assert.Equal(t, "prompt=0\nprompt=0\n", string(data), "the listing of the settings and the call")
}

// fakeTracker is a store.Tracker that returns fixed fields for an item.
type fakeTracker struct {
	store.Tracker
}

func (fakeTracker) Item(_ context.Context, id string) (map[string]string, error) {
	return map[string]string{"id": id}, nil
}

func TestTrackerItems_ReadTheFieldsFromTheTrackerOfTheProject(t *testing.T) {
	t.Parallel()

	items := trackerItems{
		projects: map[string]config.Project{"p": {}},
		tracker: func(context.Context, model.Project) (store.Tracker, error) {
			return fakeTracker{}, nil
		},
	}

	got, err := items.Fields(t.Context(), "p", "bb-1")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"id": "bb-1"}, got)

	_, err = items.Fields(t.Context(), "zzz", "bb-1")
	require.ErrorIs(t, err, errUnknownProject)

	items.tracker = func(context.Context, model.Project) (store.Tracker, error) { return nil, errFake }
	_, err = items.Fields(t.Context(), "p", "bb-1")
	require.ErrorIs(t, err, errFake)
}

type closingTracker struct {
	fakeTracker

	closed int
	err    error
}

func (c *closingTracker) Close() error {
	c.closed++

	return c.err
}

func TestTrackerItems_ClosesTheTrackerAfterEveryReadAndReportsAFailedClose(t *testing.T) {
	t.Parallel()

	closing := &closingTracker{}
	items := trackerItems{
		projects: map[string]config.Project{"p": {}},
		tracker:  func(context.Context, model.Project) (store.Tracker, error) { return closing, nil },
	}

	_, err := items.Fields(t.Context(), "p", "bb-1")
	require.NoError(t, err)
	assert.Equal(t, 1, closing.closed)

	closing.err = errFake
	_, err = items.Fields(t.Context(), "p", "bb-1")
	require.ErrorIs(t, err, errFake)
}

func TestTrackerItems_ALocalProjectRefusesAnItemThatWasNeverAdded(t *testing.T) {
	t.Parallel()

	table := newAdapters(nil, stateAt(t.TempDir()), nil)
	items := trackerItems{projects: map[string]config.Project{"p": {Project: localProjectNamed("p")}}, tracker: table.tracker}

	_, err := items.Fields(t.Context(), "p", "fix-login")

	require.EqualError(t, err, "no item fix-login in project p. Add it: beehest item add")
}

func TestDepsOn_TheCommandsRunAHostJobInTwoCalls(t *testing.T) {
	t.Parallel()

	deps := depsOn(config.Config{}, flow.Options{StateDir: t.TempDir()}, logins{}, newAdapters(nil, nil, nil))

	assert.NotNil(t, deps.Commands.HostJobs(), "the engine records the host job of a command call as its own step when the commands give a runner")
}

func TestWorktrees_ProjectReturnsTheNamedProjectAndRefusesAnUnknownName(t *testing.T) {
	t.Parallel()

	known := config.Project{Project: model.Project{Name: "p", BaseBranch: "main"}}
	trees := worktrees{projects: map[string]config.Project{"p": known}}

	got, err := trees.project("p")
	require.NoError(t, err)
	assert.Equal(t, known, got)

	_, err = trees.project("q")

	require.ErrorIs(t, err, errUnknownProject)
	require.ErrorContains(t, err, `"q"`)
}
