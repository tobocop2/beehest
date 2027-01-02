package worktree_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

var (
	errNoProject = errors.New("no such project")
	errNoLane    = errors.New("a lane is broken")
	errNoForge   = errors.New("the forge is not there")
)

// failing is a git runner whose calls of the named commands exit with code 1, and whose every call fails when it names none. Any other call runs the real git in its folder.
type failing struct {
	dir   string
	fails []string
}

func (f failing) Run(ctx context.Context, args []string) model.CommandResult {
	if len(f.fails) == 0 || slices.Contains(f.fails, args[0]) {
		return model.CommandResult{ExitCode: 1, Stderr: "boom\n"}
	}

	return gitexec.New(f.dir, 0).Run(ctx, args)
}

// pruneRefused refuses the git command worktree prune and runs every other git command for real.
type pruneRefused struct{ dir string }

func (p pruneRefused) Run(ctx context.Context, args []string) model.CommandResult {
	if len(args) > 1 && args[0] == "worktree" && args[1] == "prune" {
		return model.CommandResult{ExitCode: 1, Stderr: "boom\n"}
	}

	return gitexec.New(p.dir, 0).Run(ctx, args)
}

// urlForge is a forge that knows only the clone URL.
type urlForge struct {
	forge.Forge
	url string
}

func (u urlForge) CloneURL() string { return u.url }

// cloneRig is a remote with one commit on main, the folders of the clones and of the push repository, and the Clones that work on them with real git.
// held records the calls that the Clones make to the engine. lane is a lane of the clone, as EachLane finds it. restore names the folders that a test made read only.
type cloneRig struct {
	remote  string
	repos   string
	clone   string
	push    string
	lane    string
	project config.Project
	clones  worktree.Clones
	held    []string
	restore []string
	// mkdir makes a folder, or sets the mode of one that is there.
	mkdir func(dir string, mode os.FileMode)
}

// reopen gives the write permission back to each folder of restore, so the test can remove it.
func (r *cloneRig) reopen(t *testing.T) {
	t.Helper()

	for _, dir := range r.restore {
		require.NoError(t, exectest.ChmodFolder(dir, 0o700))
	}
}

func newCloneRig(t *testing.T) *cloneRig {
	t.Helper()

	root := t.TempDir()
	r := &cloneRig{remote: filepath.Join(root, "remote"), repos: filepath.Join(root, "repos"), clone: filepath.Join(root, "repos", "p"), push: filepath.Join(root, "push", "p.git"), lane: filepath.Join(root, "repos", "p.lane.item")}
	r.project = config.Project{Project: model.Project{Name: "p", Source: r.remote}}
	r.mkdir = func(dir string, mode os.FileMode) {
		require.NoError(t, os.MkdirAll(dir, 0o700))
		require.NoError(t, exectest.ChmodFolder(dir, mode))
	}

	for _, dir := range []string{r.remote, r.repos, r.lane} {
		require.NoError(t, os.MkdirAll(dir, 0o700))
	}

	git(t, r.remote, "init", "-q", "-b", "main")
	git(t, r.remote, "commit", "-q", "--allow-empty", "-m", "first")
	git(t, r.lane, "init", "-q", "-b", "main")

	hold := func(_ context.Context, project string, fn func(clone string) error) error {
		r.held = append(r.held, project)

		return fn(r.clone)
	}

	r.clones = worktree.Clones{
		Repos:   r.repos,
		Local:   func(dir string) proc.Runner { return gitexec.New(dir, 0) },
		Reach:   func(_, dir, _ string) proc.Runner { return gitexec.New(dir, 0) },
		Project: func(string) (config.Project, error) { return r.project, nil },
		Forge:   func(model.Project) (forge.Forge, error) { return nil, errNoForge },
		Hold:    hold,
	}

	return r
}

// out returns what git prints for args in dir.
func out(t *testing.T, dir string, args ...string) string {
	t.Helper()

	got := gitexec.New(dir, 0).Run(t.Context(), args)
	require.Zero(t, got.ExitCode, "git %v: %s", args, got.Stderr)

	return strings.TrimSpace(got.Stdout)
}

// blockPushRepository puts the folder of the push repositories under a file, so the clones cannot make a push repository.
func (r *cloneRig) blockPushRepository() {
	r.clones.Repos = filepath.Join(r.remote, ".git", "HEAD", "repos")
}

// cloned makes the clone of the project.
func (r *cloneRig) cloned(t *testing.T) {
	t.Helper()
	require.NoError(t, r.clones.Clone(t.Context(), r.project, r.clone))
}

// advance adds the branch to the remote, with a tag on its commit, and returns its commit.
func (r *cloneRig) advance(t *testing.T, branch string) string {
	t.Helper()

	git(t, r.remote, "checkout", "-q", "-b", branch)
	git(t, r.remote, "commit", "-q", "--allow-empty", "-m", branch)
	git(t, r.remote, "tag", "tag-"+branch)

	return out(t, r.remote, "rev-parse", "HEAD")
}

func TestClones_FetchBringsEveryBranchAndItsTagsIntoTheClone(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	r.cloned(t)
	tip := r.advance(t, "late")

	require.NoError(t, r.clones.Fetch(t.Context(), "p"))
	assert.Equal(t, tip, out(t, r.clone, "rev-parse", "refs/remotes/origin/late"))
	assert.Contains(t, out(t, r.clone, "tag", "--list"), "tag-late", "a tag that points into a fetched branch comes with it")
	assert.Equal(t, []string{"p"}, r.held, "the fetch runs under the lock of the clone")
	assert.Equal(t, tip, out(t, r.lane, "rev-parse", "refs/remotes/origin/late"), "the lanes take the branches after the clone does")
}

func TestClones_FetchIsAnErrorWhenAStepFails(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		change func(r *cloneRig)
		want   string
	}{
		"the project is unknown": {func(r *cloneRig) {
			r.clones.Project = func(string) (config.Project, error) { return config.Project{}, errNoProject }
		}, errNoProject.Error()},
		"the project has no source and no forge": {func(r *cloneRig) { r.project.Source = "" }, errNoForge.Error()},
		"the push repository cannot be opened":   {func(r *cloneRig) { r.blockPushRepository() }, "make the push repository"},
		"the remote is gone":                     {func(r *cloneRig) { r.project.Source = filepath.Join(r.repos, "absent") }, "git fetch in " + "%PUSH%" + " exited with code"},
		"the clone refuses the objects": {func(r *cloneRig) {
			r.clones.Local = func(dir string) proc.Runner { return failing{dir: dir, fails: []string{"fetch"}} }
		}, "git fetch in %CLONE% exited with code 1: boom"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newCloneRig(t)
			r.cloned(t)
			test.change(r)

			err := r.clones.Fetch(t.Context(), "p")
			require.Error(t, err)
			want := strings.NewReplacer("%PUSH%", r.push, "%CLONE%", r.clone).Replace(test.want)
			assert.Contains(t, err.Error(), want)
		})
	}
}

func TestClones_FetchBranchSetsTheRemoteRefOfTheCloneToTheTipThatItFetched(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	r.cloned(t)
	tip := r.advance(t, "late")

	require.NoError(t, r.clones.FetchBranch(t.Context(), r.project, r.clone, "late"))
	assert.Equal(t, tip, out(t, r.clone, "rev-parse", "refs/remotes/origin/late"))
	assert.NotContains(t, out(t, r.clone, "tag", "--list"), "tag-late", "a fetch of one branch follows no tag")
}

func TestClones_FetchBranchIsAnErrorWhenAStepFails(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		change func(r *cloneRig)
		want   string
	}{
		"the project has no source and no forge": {func(r *cloneRig) { r.project.Source = "" }, errNoForge.Error()},
		"the push repository cannot be opened":   {func(r *cloneRig) { r.blockPushRepository() }, "make the push repository"},
		"the remote lacks the branch":            {func(r *cloneRig) { r.project.Source = r.lane }, "git fetch in %PUSH% exited with code"},
		"the clone refuses the objects": {func(r *cloneRig) {
			r.clones.Local = func(dir string) proc.Runner { return failing{dir: dir, fails: []string{"fetch"}} }
		}, "git fetch in %CLONE% exited with code 1: boom"},
		"the clone refuses the ref": {func(r *cloneRig) {
			r.clones.Local = func(dir string) proc.Runner { return failing{dir: dir, fails: []string{"update-ref"}} }
		}, "git update-ref in %CLONE% exited with code 1: boom"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newCloneRig(t)
			r.cloned(t)
			r.advance(t, "late")
			test.change(r)

			err := r.clones.FetchBranch(t.Context(), r.project, r.clone, "late")
			require.Error(t, err)
			want := strings.NewReplacer("%PUSH%", r.push, "%CLONE%", r.clone).Replace(test.want)
			assert.Contains(t, err.Error(), want)
		})
	}
}

func TestClones_FetchBaseNamesTheBaseAndTheItemWhenTheRemoteLacksTheBase(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	r.cloned(t)
	tip := out(t, r.remote, "rev-parse", "main")

	require.NoError(t, r.clones.FetchBase(t.Context(), r.project, r.clone, "main", "bb-1"))
	assert.Equal(t, tip, out(t, r.clone, "rev-parse", "refs/remotes/origin/main"))

	err := r.clones.FetchBase(t.Context(), r.project, r.clone, "gone", "bb-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `fetch the base branch "gone" of round item bb-1`)
}

func TestClones_HeadsListsTheBranchesOfTheRemote(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	tip := out(t, r.remote, "rev-parse", "main")

	got, err := r.clones.Heads(t.Context(), "p")
	require.NoError(t, err)
	assert.Equal(t, tip+"\trefs/heads/main", strings.TrimSpace(got))
}

func TestClones_HeadsIsAnErrorWhenAStepFails(t *testing.T) {
	t.Parallel()

	for name, change := range map[string]func(r *cloneRig){
		"the project is unknown": func(r *cloneRig) {
			r.clones.Project = func(string) (config.Project, error) { return config.Project{}, errNoProject }
		},
		"the project has no source and no forge": func(r *cloneRig) { r.project.Source = "" },
		"the push repository cannot be opened":   func(r *cloneRig) { r.blockPushRepository() },
		"the remote is gone":                     func(r *cloneRig) { r.project.Source = filepath.Join(r.repos, "absent") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newCloneRig(t)
			change(r)

			_, err := r.clones.Heads(t.Context(), "p")
			require.Error(t, err)
		})
	}
}

func TestClones_BaseTipIsTheCommitThatTheBranchNamesAtTheRemote(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	main := out(t, r.remote, "rev-parse", "main")
	late := r.advance(t, "late")
	require.NotEqual(t, main, late)

	got, err := r.clones.BaseTip(t.Context(), "p", r.remote, "main")
	require.NoError(t, err)
	assert.Equal(t, main, got)

	got, err = r.clones.BaseTip(t.Context(), "p", r.remote, "late")
	require.NoError(t, err)
	assert.Equal(t, late, got, "the tip is the one of the branch that is named")
}

func TestClones_BaseTipIsAnErrorWhenAStepFails(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)

	_, err := r.clones.BaseTip(t.Context(), "p", r.remote, "absent")
	require.ErrorIs(t, err, gitexec.ErrNoTip, "a branch that the remote lacks has no tip")

	_, err = r.clones.BaseTip(t.Context(), "p", filepath.Join(r.repos, "absent"), "main")
	require.Error(t, err, "a remote that is gone cannot be read")

	blocked := newCloneRig(t)
	blocked.blockPushRepository()
	_, err = blocked.clones.BaseTip(t.Context(), "p", blocked.remote, "main")
	require.ErrorContains(t, err, "make the push repository")
}

func TestClones_FetchCommitBringsTheCommitIntoTheCloneAndEachLane(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	r.cloned(t)
	tip := r.advance(t, "late")

	require.NoError(t, r.clones.FetchCommit(t.Context(), "p", r.remote, tip))
	assert.Equal(t, tip, out(t, r.clone, "rev-parse", tip+"^{commit}"))
	assert.Equal(t, tip, out(t, r.lane, "rev-parse", tip+"^{commit}"), "a gate reads the commit in the lane of its item")
}

func TestClones_FetchCommitIsAnErrorWhenAStepFails(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		change func(r *cloneRig)
		want   string
	}{
		"the remote lacks the commit": {func(*cloneRig) {}, "a fetch by id needs a source that serves a commit by its id"},
		"the clone refuses the objects": {func(r *cloneRig) {
			r.clones.Local = func(dir string) proc.Runner { return failing{dir: dir, fails: []string{"fetch"}} }
		}, "git fetch in %CLONE% exited with code 1: boom"},
		"the push repository cannot be opened": {func(r *cloneRig) { r.blockPushRepository() }, "make the push repository"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newCloneRig(t)
			r.cloned(t)
			sha := out(t, r.remote, "rev-parse", "HEAD")
			if name == "the remote lacks the commit" {
				sha = strings.Repeat("a", 40)
			}

			test.change(r)

			err := r.clones.FetchCommit(t.Context(), "p", r.remote, sha)
			require.Error(t, err)
			assert.Contains(t, err.Error(), strings.ReplaceAll(test.want, "%CLONE%", r.clone))
		})
	}
}

func TestClones_CloneMakesTheCloneOfTheSourceOfTheProject(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)

	require.NoError(t, r.clones.Clone(t.Context(), r.project, r.clone))
	assert.Equal(t, out(t, r.remote, "rev-parse", "main"), out(t, r.clone, "rev-parse", "HEAD"))
}

func TestClones_CloneLeavesAnExistingCloneAlone(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	require.NoError(t, os.MkdirAll(filepath.Join(r.clone, ".git"), 0o700))
	r.clones.Reach = func(_, dir, _ string) proc.Runner { return failing{dir: dir} }

	require.NoError(t, r.clones.Clone(t.Context(), r.project, r.clone), "a clone that exists makes no git call")
}

func TestClones_CloneIsAnErrorWhenAStepFails(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	file := filepath.Join(r.repos, "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	err := r.clones.Clone(t.Context(), r.project, filepath.Join(file, "under"))
	require.ErrorContains(t, err, "read the clone of project p", "a folder that cannot be read is no missing clone")

	absent := r.project
	absent.Source = filepath.Join(r.repos, "absent")
	err = r.clones.Clone(t.Context(), absent, r.clone)
	require.ErrorContains(t, err, "git clone in "+r.repos+" exited with code", "a remote that is gone makes no clone")

	absent.Source = ""
	require.ErrorIs(t, r.clones.Clone(t.Context(), absent, r.clone), errNoForge, "a project with neither source nor forge has no address")
}

func TestCloneSource_IsTheSourceOfTheProjectOrTheCloneURLOfItsForge(t *testing.T) {
	t.Parallel()

	forges := func(model.Project) (forge.Forge, error) { return urlForge{url: "https://example.test/o/r.git"}, nil }

	got, err := worktree.CloneSource(model.Project{Source: "/srv/r"}, forges)
	require.NoError(t, err)
	assert.Equal(t, "/srv/r", got, "a source wins and the forge is not asked")

	got, err = worktree.CloneSource(model.Project{}, forges)
	require.NoError(t, err)
	assert.Equal(t, "https://example.test/o/r.git", got)

	_, err = worktree.CloneSource(model.Project{}, func(model.Project) (forge.Forge, error) { return nil, forge.ErrNoForge })
	require.ErrorIs(t, err, forge.ErrNoForge)
}

func TestClones_RunReturnsAnErrorThatCarriesWhatGitPrinted(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)

	require.NoError(t, r.clones.Run(t.Context(), r.remote, "status", "--porcelain"))

	err := r.clones.Run(t.Context(), r.remote, "no-such-command")
	require.ErrorContains(t, err, "git no-such-command in "+r.remote+" exited with code")
}

func TestGitExit_IsNilForExitCodeZeroAndCarriesTheTextOtherwise(t *testing.T) {
	t.Parallel()

	require.NoError(t, worktree.GitExit("status", "/d", model.CommandResult{}))
	require.EqualError(t, worktree.GitExit("status", "/d", model.CommandResult{ExitCode: 3, Stderr: " bad \n"}), "git status in /d exited with code 3: bad")
}

func TestGitExit_ACallThatReachedItsTimeLimitIsAnErrorOfItsOwn(t *testing.T) {
	t.Parallel()

	err := worktree.GitExit("fetch", "/d", model.CommandResult{ExitCode: 124, TimedOut: true, Stderr: "git: timed out\n"})

	require.ErrorIs(t, err, worktree.ErrTimeLimit)
	require.EqualError(t, err, "git fetch in /d: git reached its time limit: git: timed out")
	require.NotErrorIs(t, worktree.GitExit("fetch", "/d", model.CommandResult{ExitCode: 124}), worktree.ErrTimeLimit, "a git that exits with 124 on its own")
}

func TestClones_GitIsTheLocalRunnerOfTheFolder(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	var asked string
	r.clones.Local = func(dir string) proc.Runner {
		asked = dir

		return failing{dir: dir}
	}

	got := r.clones.Git("/some/tree").Run(t.Context(), []string{"status"})
	assert.Equal(t, "/some/tree", asked)
	assert.Equal(t, 1, got.ExitCode)
}
