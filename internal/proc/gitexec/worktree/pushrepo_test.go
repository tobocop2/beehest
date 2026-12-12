package worktree_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

// uploadPack is the program that git runs as upload-pack in the contract tests: the real one, which serves any commit of the folder by its id.
const uploadPack = "git -c uploadpack.allowAnySHA1InWant=true upload-pack"

// recorder is a git runner that records the arguments of each call and exits with code 0.
type recorder struct{ calls *[][]string }

func (r recorder) Run(_ context.Context, args []string) model.CommandResult {
	*r.calls = append(*r.calls, args)

	return model.CommandResult{}
}

// envGit puts a fake git first on PATH. A call appends one line to the file that the function returns: the repository, the prompt setting and the transport
// allow list as the call sees them.
func envGit(t *testing.T) string {
	t.Helper()

	bin := t.TempDir()
	log := filepath.Join(bin, "calls")
	script := "#!/bin/sh\necho \"dir=${GIT_DIR-unset} prompt=${GIT_TERMINAL_PROMPT-unset} allow=${GIT_ALLOW_PROTOCOL-unset}\" >> " + log + "\n"
	require.NoError(t, exectest.Write(filepath.Join(bin, "git"), script))
	t.Setenv("PATH", strings.Join([]string{bin, "/usr/bin", "/bin"}, string(os.PathListSeparator)))

	return log
}

// plantSetting adds a git setting outside the allow list to the config of the bare repository dir.
func plantSetting(t *testing.T, dir string) {
	t.Helper()

	file, err := os.OpenFile(filepath.Join(dir, "config"), os.O_APPEND|os.O_WRONLY, 0o600) //nolint:gosec // a file of this test
	require.NoError(t, err)

	_, err = file.WriteString("[core]\n\tsshCommand = planted\n")
	require.NoError(t, err)
	require.NoError(t, file.Close())
}

func TestPushRepository_IsInTheFolderBesideTheReposAndNamedForTheProject(t *testing.T) {
	t.Parallel()

	root, dir := worktree.PushRepository("/state/repos", "p")
	assert.Equal(t, "/state/push", root)
	assert.Equal(t, "/state/push/p.git", dir)

	_, other := worktree.PushRepository("/state/repos", "o/r x")
	assert.Equal(t, filepath.Join("/state/push", model.SafeName("o/r x")+".git"), other, "the name of the project goes through the safe name")
}

func TestOpenPushRepository_MakesABareRepositoryWithNoHooksAndKeepsAnExistingOne(t *testing.T) {
	t.Parallel()

	root := filepath.Join(t.TempDir(), "push")
	require.NoError(t, os.Mkdir(root, 0o700))
	dir := filepath.Join(root, "p.git")

	require.NoError(t, worktree.OpenPushRepository(t.Context(), worktree.PushLocal(dir), root, dir))
	assert.Equal(t, "true", out(t, dir, "rev-parse", "--is-bare-repository"))

	hooks, err := filepath.Glob(filepath.Join(dir, "hooks", "*"))
	require.NoError(t, err)
	assert.Empty(t, hooks, "the repository is made with no template, so it holds no hook")

	marker := filepath.Join(dir, "marker")
	require.NoError(t, os.WriteFile(marker, nil, 0o600))
	require.NoError(t, worktree.OpenPushRepository(t.Context(), worktree.PushLocal(dir), root, dir))
	assert.FileExists(t, marker, "an open repository is kept")
}

func TestOpenPushRepository_IsAnErrorWhenAStepFails(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		plant func(t *testing.T, root string)
		git   func(dir string) proc.Runner
		want  string
	}{
		"the folder is a file": {func(t *testing.T, root string) {
			t.Helper()
			require.NoError(t, os.WriteFile(root, nil, 0o600))
		}, func(dir string) proc.Runner { return failing{dir: dir} }, "make the push repository"},
		"another user can write the folder": {func(t *testing.T, root string) {
			t.Helper()
			require.NoError(t, os.MkdirAll(root, 0o700))
			require.NoError(t, exectest.ChmodFolder(root, 0o777))
		}, func(dir string) proc.Runner { return failing{dir: dir} }, "can be written by another user"},
		"git cannot make the repository": {func(t *testing.T, root string) {
			t.Helper()
			require.NoError(t, os.MkdirAll(root, 0o700))
		}, func(dir string) proc.Runner { return failing{dir: dir} }, "git init in %DIR% exited with code 1: boom"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := filepath.Join(t.TempDir(), "push")
			dir := filepath.Join(root, "p.git")
			test.plant(t, root)

			err := worktree.OpenPushRepository(t.Context(), test.git(dir), root, dir)

			require.ErrorContains(t, err, strings.ReplaceAll(test.want, "%DIR%", dir))
		})
	}
}

func TestFetchHead_CopiesTheHeadOfTheFolderOntoTheBranchOfThePushRepository(t *testing.T) {
	t.Parallel()

	source := t.TempDir()
	git(t, source, "init", "-q", "-b", "main")
	git(t, source, "commit", "-q", "--allow-empty", "-m", "head")
	head := out(t, source, "rev-parse", "HEAD")
	root := filepath.Join(t.TempDir(), "push")
	require.NoError(t, os.Mkdir(root, 0o700))
	dir := filepath.Join(root, "p.git")

	require.NoError(t, worktree.FetchHead(t.Context(), root, dir, source, uploadPack, "fix-7", head))
	assert.Equal(t, head, out(t, dir, "rev-parse", "refs/heads/fix-7"))
}

func TestFetchHead_IsAnErrorWhenAStepFails(t *testing.T) {
	t.Parallel()

	source := t.TempDir()
	git(t, source, "init", "-q", "-b", "main")
	root := filepath.Join(t.TempDir(), "push")
	require.NoError(t, os.Mkdir(root, 0o700))
	missing := strings.Repeat("a", 40)

	err := worktree.FetchHead(t.Context(), root, filepath.Join(root, "p.git"), source, uploadPack, "fix-7", missing)
	require.ErrorContains(t, err, "copy "+missing+" from the clone: git exited with code")

	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	err = worktree.FetchHead(t.Context(), file, filepath.Join(file, "p.git"), source, uploadPack, "fix-7", missing)
	require.ErrorContains(t, err, "make the push repository", "a repository that cannot be made copies nothing")
}

func TestFetchHead_EveryGitCallOfTheCopyHasTheFileTransportOnlyAndNoPrompt(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	log := envGit(t)
	root := filepath.Join(t.TempDir(), "push")
	require.NoError(t, os.Mkdir(root, 0o700))
	dir := filepath.Join(root, "p.git")

	require.NoError(t, worktree.FetchHead(t.Context(), root, dir, "/clone", "/program", "fix-7", "abc"))

	data, err := os.ReadFile(log) //nolint:gosec // a file of this test
	require.NoError(t, err)

	want := "dir=" + dir + " prompt=0 allow=file"
	assert.Equal(t, []string{want, want}, strings.Split(strings.TrimSpace(string(data)), "\n"), "the init of the push repository and the fetch of the head")
}

func TestPushLocal_RunsGitInTheNamedRepositoryWithTheFileTransportOnlyAndNoPrompt(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	log := envGit(t)
	dir := t.TempDir()

	worktree.PushLocal(dir).Run(t.Context(), []string{"fetch"})

	got, err := os.ReadFile(log) //nolint:gosec // a file of this test
	require.NoError(t, err)
	assert.Equal(t, "dir="+dir+" prompt=0 allow=file", strings.TrimSpace(string(got)))
}

func TestPushEnv_NamesTheRepositoryAndAsksForNoPassword(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"GIT_TERMINAL_PROMPT=0", "GIT_DIR=/p.git"}, worktree.PushEnv("/p.git"))
	assert.Equal(t, "GIT_TERMINAL_PROMPT=0", worktree.NoPromptEnv)
}

func TestPushArgs_CarryTheLeaseWhenThereIsOneAndNoForceWhenThereIsNone(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"push", "--no-verify", "--force-with-lease=refs/heads/b:old", "/r", "new:refs/heads/b"}, worktree.PushArgs("/r", "b", "new", "old"))
	assert.Equal(t, []string{"push", "--no-verify", "/r", "new:refs/heads/b"}, worktree.PushArgs("/r", "b", "new", ""))
}

func TestCheckedPush_RunsTheCallOnlyWhenTheConfigOfTheRepositoryPasses(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "p.git")
	git(t, filepath.Dir(dir), "init", "-q", "--bare", dir)

	var calls [][]string

	push := worktree.CheckedPush{Git: recorder{calls: &calls}, Dir: dir}

	got := push.Run(t.Context(), []string{"push"})
	assert.Zero(t, got.ExitCode, "a repository with the settings of git init passes the default check")
	assert.Equal(t, [][]string{{"push"}}, calls)

	plantSetting(t, dir)

	got = push.Run(t.Context(), []string{"fetch"})
	assert.Equal(t, 1, got.ExitCode)
	assert.Contains(t, got.Stderr, "core.sshcommand, which beehest does not allow")
	require.Error(t, got.SetupErr)
	assert.Len(t, calls, 1, "the call of a refused repository never runs")
}

func TestCheckedPush_ACheckOfTheCallerReplacesTheDefaultCheck(t *testing.T) {
	t.Parallel()

	var calls [][]string

	dir := t.TempDir()
	accept := worktree.CheckedPush{Git: recorder{calls: &calls}, Dir: dir, Check: func(context.Context, string) error { return nil }}
	refuse := worktree.CheckedPush{Git: recorder{calls: &calls}, Dir: dir, Check: func(_ context.Context, asked string) error {
		assert.Equal(t, dir, asked, "the check reads the push repository")

		return errNoLane
	}}

	assert.Zero(t, accept.Run(t.Context(), []string{"push"}).ExitCode)

	got := refuse.Run(t.Context(), []string{"push"})
	assert.Equal(t, 1, got.ExitCode)
	assert.Equal(t, errNoLane.Error(), got.Stderr)
	require.ErrorIs(t, got.SetupErr, errNoLane)
	assert.Len(t, calls, 1)
}

func TestClones_OpenMakesTheBareRepositoryOnceAndRunsGitInIt(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)

	repo, err := r.clones.Open(t.Context(), "p", r.remote)
	require.NoError(t, err)
	assert.Equal(t, r.push, repo.Dir)

	got, err := repo.Run(t.Context(), "rev-parse", "--is-bare-repository")
	require.NoError(t, err)
	assert.Equal(t, "true", strings.TrimSpace(got))

	marker := filepath.Join(repo.Dir, "marker")
	require.NoError(t, os.WriteFile(marker, nil, 0o600))

	again, err := r.clones.Open(t.Context(), "p", r.remote)
	require.NoError(t, err)
	assert.Equal(t, repo.Dir, again.Dir)
	assert.FileExists(t, marker, "an open repository is kept")

	_, err = again.Run(t.Context(), "no-such-command")
	require.ErrorContains(t, err, "git no-such-command in "+r.push+" exited with code")
}

func TestClones_OpenRunsEveryCallWithTheGitFolderOfThePushRepositoryFirst(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)

	var calls [][]string

	r.clones.Reach = func(string, string, string) proc.Runner { return recorder{calls: &calls} }
	r.clones.PushCheck = func(context.Context, string) error { return nil }

	repo, err := r.clones.Open(t.Context(), "p", r.remote)
	require.NoError(t, err)

	_, err = repo.Run(t.Context(), "status", "-s")
	require.NoError(t, err)
	assert.Equal(t, []string{"--git-dir=" + r.push, "status", "-s"}, calls[len(calls)-1])
}

func TestClones_OpenRefusesARepositoryWhoseConfigHoldsASettingOutsideTheAllowList(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	_, err := r.clones.Open(t.Context(), "p", r.remote)
	require.NoError(t, err)

	plantSetting(t, r.push)

	_, err = r.clones.Open(t.Context(), "p", r.remote)
	require.ErrorContains(t, err, "core.sshcommand, which beehest does not allow")
	require.NotContains(t, err.Error(), "is damaged", "a refused setting is not a damaged repository, so the advice to remove the folder is wrong")

	r.clones.PushCheck = func(context.Context, string) error { return nil }
	_, err = r.clones.Open(t.Context(), "p", r.remote)
	require.NoError(t, err, "the check of the caller replaces the allow list")

	r.clones.PushCheck = func(context.Context, string) error { return errNoLane }
	_, err = r.clones.Open(t.Context(), "p", r.remote)
	require.ErrorContains(t, err, errNoLane.Error())
	require.NotContains(t, err.Error(), "is damaged", "a check of the caller that refuses is not a damaged repository")
}

func TestClones_OpenIsAnErrorWhenTheRepositoryCannotBeMade(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	r.blockPushRepository()

	_, err := r.clones.Open(t.Context(), "p", r.remote)

	require.ErrorContains(t, err, "make the push repository")
}

// holding wraps the lock and the runner of the clones so that a test can read whether the lock was held when the runner of the push repository was made.
func holding(r *cloneRig) (held, during *bool) {
	held, during = new(bool), new(bool)
	hold, reach := r.clones.Hold, r.clones.Reach

	r.clones.Hold = func(ctx context.Context, project string, fn func(clone string) error) error {
		*held = true
		defer func() { *held = false }()

		return hold(ctx, project, fn)
	}
	r.clones.Reach = func(project, dir, remote string) proc.Runner {
		*during = *held

		return reach(project, dir, remote)
	}

	return held, during
}

func TestClones_OpenLockedHoldsTheLockOnlyWhileItMakesTheRepository(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	held, during := holding(r)

	repo, err := r.clones.OpenLocked(t.Context(), "p", r.remote)

	require.NoError(t, err)
	assert.Equal(t, r.push, repo.Dir)
	assert.True(t, *during, "the repository is made under the lock of the clone")
	assert.False(t, *held, "the lock is back before the caller reaches the remote")
	assert.Equal(t, []string{"p"}, r.held)
}

func TestClones_OpenLockedIsAnErrorWhenTheRepositoryCannotBeMade(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	r.blockPushRepository()

	_, err := r.clones.OpenLocked(t.Context(), "p", r.remote)

	require.ErrorContains(t, err, "make the push repository")
}

func TestClones_InPushRunsTheFunctionWithTheCloneAndThePushRepositoryUnderTheLock(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	held, _ := holding(r)

	var (
		gotClone, gotDir string
		heldInside       bool
	)

	err := r.clones.InPush(t.Context(), "p", r.remote, func(clone string, repo worktree.Push) error {
		gotClone, gotDir, heldInside = clone, repo.Dir, *held

		return nil
	})

	require.NoError(t, err)
	assert.Equal(t, r.clone, gotClone)
	assert.Equal(t, r.push, gotDir)
	assert.True(t, heldInside, "the function runs under the lock of the clone")
	assert.False(t, *held)

	err = r.clones.InPush(t.Context(), "p", r.remote, func(string, worktree.Push) error { return errNoLane })
	require.ErrorIs(t, err, errNoLane, "the error of the function is the error of the call")
}

func TestClones_InPushRunsNoFunctionWhenTheRepositoryCannotBeMade(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	r.blockPushRepository()
	ran := false

	err := r.clones.InPush(t.Context(), "p", r.remote, func(string, worktree.Push) error {
		ran = true

		return nil
	})

	require.ErrorContains(t, err, "make the push repository")
	assert.False(t, ran)
}

// pushRig is the clone rig with a commit in its lane and a Pusher that copies it with the real upload-pack and pushes it to the remote of the project.
type pushRig struct {
	*cloneRig
	head   string
	pusher worktree.Pusher
}

func newPushRig(t *testing.T) *pushRig {
	t.Helper()

	c := newCloneRig(t)
	git(t, c.lane, "commit", "-q", "--allow-empty", "-m", "head")
	r := &pushRig{cloneRig: c, head: out(t, c.lane, "rev-parse", "HEAD")}
	r.pusher = worktree.Pusher{
		Clones: c.clones,
		Writer: func(_, dir, _ string) proc.Runner {
			runner := gitexec.New(dir, 0)
			runner.Env = worktree.PushEnv(dir)

			return runner
		},
		Enforcer: func(string) (string, error) { return "fake", nil },
		Program:  func(string, string) (string, error) { return uploadPack, nil },
		Lane: func(_, item string) string {
			if item == "nolane" {
				return filepath.Join(c.repos, "absent")
			}

			return c.lane
		},
	}

	return r
}

func TestPusher_PushLandsTheHeadOfTheLaneOnTheBranchOfTheRemoteWithAndWithoutALease(t *testing.T) {
	t.Parallel()

	r := newPushRig(t)

	require.NoError(t, r.pusher.Push(t.Context(), "p", "fix-7", "fix-7", r.head, ""))
	assert.Equal(t, r.head, out(t, r.remote, "rev-parse", "refs/heads/fix-7"), "the first push of a new branch lands")
	assert.Equal(t, []string{"p"}, r.held, "the copy runs under the lock of the clone")

	git(t, r.lane, "commit", "-q", "--allow-empty", "-m", "two")
	second := out(t, r.lane, "rev-parse", "HEAD")
	require.NoError(t, r.pusher.Push(t.Context(), "p", "fix-7", "fix-7", second, r.head))
	assert.Equal(t, second, out(t, r.remote, "rev-parse", "refs/heads/fix-7"), "a push with the head of the last push as the lease lands")

	git(t, r.lane, "commit", "-q", "--allow-empty", "-m", "three")
	third := out(t, r.lane, "rev-parse", "HEAD")
	require.NoError(t, r.pusher.Push(t.Context(), "p", "fix-7", "fix-7", third, ""), "a fast forward lands with no lease")
	assert.Equal(t, third, out(t, r.remote, "rev-parse", "refs/heads/fix-7"))
}

func TestPusher_PushToABranchThatMovedIsRefusedAndNamesTheBranch(t *testing.T) {
	t.Parallel()

	r := newPushRig(t)
	require.NoError(t, r.pusher.Push(t.Context(), "p", "fix-7", "fix-7", r.head, ""))

	git(t, r.lane, "commit", "-q", "--allow-empty", "-m", "moved")
	git(t, r.lane, "push", "-q", r.remote, "HEAD:refs/heads/fix-7")
	moved := out(t, r.remote, "rev-parse", "refs/heads/fix-7")
	require.NotEqual(t, r.head, moved)

	// The head to push descends from the moved head, so only the lease refuses it: with no lease it is a fast forward.
	git(t, r.lane, "commit", "-q", "--allow-empty", "-m", "two")

	err := r.pusher.Push(t.Context(), "p", "fix-7", "fix-7", out(t, r.lane, "rev-parse", "HEAD"), r.head)

	require.ErrorContains(t, err, "the branch fix-7")
	require.ErrorContains(t, err, "git exited with code")
	assert.Equal(t, moved, out(t, r.remote, "rev-parse", "refs/heads/fix-7"), "the lease kept the commit that moved the branch")
}

func TestPusher_AStaleWorkerWithALeaseIsRefused(t *testing.T) {
	t.Parallel()

	r := newPushRig(t)
	require.NoError(t, r.pusher.Push(t.Context(), "p", "fix-7", "fix-7", r.head, ""))

	git(t, r.lane, "commit", "-q", "--allow-empty", "-m", "new owner")
	newOwner := out(t, r.lane, "rev-parse", "HEAD")
	require.NoError(t, r.pusher.Push(t.Context(), "p", "fix-7", "fix-7", newOwner, r.head))

	// The stale head descends from the head of the new owner, so only the lease refuses it: with no lease it is a fast forward.
	git(t, r.lane, "commit", "-q", "--allow-empty", "-m", "stale")

	err := r.pusher.Push(t.Context(), "p", "fix-7", "fix-7", out(t, r.lane, "rev-parse", "HEAD"), r.head)

	require.ErrorContains(t, err, "rejected")
	assert.Equal(t, newOwner, out(t, r.remote, "rev-parse", "refs/heads/fix-7"), "the push of the stale worker did not land")
}

func TestPusher_ASecondWorkerOfOneItemIsRefusedAtItsPush(t *testing.T) {
	t.Parallel()

	r := newPushRig(t)
	require.NoError(t, r.pusher.Push(t.Context(), "p", "fix-7", "fix-7", r.head, ""))

	git(t, r.lane, "commit", "-q", "--amend", "--allow-empty", "-m", "second worker")

	err := r.pusher.Push(t.Context(), "p", "fix-7", "fix-7", out(t, r.lane, "rev-parse", "HEAD"), "")

	require.ErrorContains(t, err, "rejected")
	assert.Equal(t, r.head, out(t, r.remote, "rev-parse", "refs/heads/fix-7"), "the push of the second worker did not land")
}

func TestPusher_AFastForwardWithNoLeaseLands(t *testing.T) {
	t.Parallel()

	r := newPushRig(t)
	require.NoError(t, r.pusher.Push(t.Context(), "p", "fix-7", "fix-7", r.head, ""))

	git(t, r.lane, "commit", "-q", "--allow-empty", "-m", "descendant")
	next := out(t, r.lane, "rev-parse", "HEAD")

	require.NoError(t, r.pusher.Push(t.Context(), "p", "fix-7", "fix-7", next, ""))
	assert.Equal(t, next, out(t, r.remote, "rev-parse", "refs/heads/fix-7"))
}

func TestPusher_PushIsAnErrorAndPushesNothingWhenAStepFails(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		change func(r *pushRig)
		item   string
		is     error
		want   string
	}{
		"the project is unknown": {func(r *pushRig) {
			r.pusher.Clones.Project = func(string) (config.Project, error) { return config.Project{}, errNoProject }
		}, "fix-7", errNoProject, errNoProject.Error()},
		"the project has no source and no forge": {func(r *pushRig) { r.project.Source = "" }, "fix-7", errNoForge, errNoForge.Error()},
		"no enforcer runs on this machine": {func(r *pushRig) {
			r.pusher.Enforcer = func(string) (string, error) { return "", errNoLane }
		}, "fix-7", errNoLane, "sandbox_enforcer"},
		"the item has no lane": {func(*pushRig) {}, "nolane", worktree.ErrNoCloneToPush, "item nolane of project p"},
		"the program path is unknown": {func(r *pushRig) {
			r.pusher.Program = func(string, string) (string, error) { return "", errNoLane }
		}, "fix-7", errNoLane, "find the beehest program"},
		"the lock is refused": {func(r *pushRig) {
			r.pusher.Clones.Hold = func(context.Context, string, func(string) error) error { return errNoLane }
		}, "fix-7", errNoLane, "for item fix-7: " + errNoLane.Error()},
		"the head is not in the lane": {func(r *pushRig) { r.head = strings.Repeat("a", 40) }, "fix-7", nil, "copy " + strings.Repeat("a", 40) + " from the clone"},
		"the remote is gone":          {func(r *pushRig) { r.project.Source = filepath.Join(r.repos, "absent") }, "fix-7", nil, "Read the branch on the remote"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newPushRig(t)
			test.change(r)

			err := r.pusher.Push(t.Context(), "p", test.item, "fix-7", r.head, "")

			require.ErrorContains(t, err, test.want)

			if test.is != nil {
				require.ErrorIs(t, err, test.is)
			}

			assert.Empty(t, out(t, r.remote, "branch", "--list", "fix-7"), "the remote has no branch of the item")
		})
	}
}

func TestPusher_PushRefusesAPushRepositoryWhoseConfigHoldsASettingOutsideTheAllowList(t *testing.T) {
	t.Parallel()

	r := newPushRig(t)
	require.NoError(t, r.pusher.Push(t.Context(), "p", "fix-7", "fix-7", r.head, ""))

	plantSetting(t, r.push)
	git(t, r.lane, "commit", "-q", "--allow-empty", "-m", "two")

	err := r.pusher.Push(t.Context(), "p", "fix-7", "fix-7", out(t, r.lane, "rev-parse", "HEAD"), r.head)

	require.ErrorContains(t, err, "core.sshcommand, which beehest does not allow")
	require.NotContains(t, err.Error(), "is damaged")
	assert.Equal(t, r.head, out(t, r.remote, "rev-parse", "refs/heads/fix-7"), "the push of a refused repository never reaches the remote")
}

func TestPusher_CopyHeadFetchesTheHeadOfTheLaneIntoThePushRepository(t *testing.T) {
	t.Parallel()

	r := newPushRig(t)

	dir, err := r.pusher.CopyHead(t.Context(), "p", "fix-7", "fix-7", r.head)

	require.NoError(t, err)
	assert.Equal(t, r.push, dir)
	assert.Equal(t, r.head, out(t, dir, "rev-parse", "refs/heads/fix-7"))
	assert.Equal(t, []string{"p"}, r.held, "the copy runs under the lock of the clone")
}

func TestPusher_CopySourceIsTheLaneFolderWithItsLinksResolvedAndTheProgramThatReadsIt(t *testing.T) {
	t.Parallel()

	r := newPushRig(t)
	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(r.lane, link))
	resolved, err := filepath.EvalSymlinks(r.lane)
	require.NoError(t, err)

	var asked []string

	r.pusher.Lane = func(clone, item string) string {
		asked = []string{clone, item}

		return link
	}
	r.pusher.Enforcer = func(project string) (string, error) { return "enforcer-of-" + project, nil }
	r.pusher.Program = func(enforcer, folder string) (string, error) { return enforcer + " reads " + folder, nil }

	folder, program, err := r.pusher.CopySource("p", "fix-7")

	require.NoError(t, err)
	assert.Equal(t, resolved, folder, "the read folder is the lane folder with its links resolved")
	assert.Equal(t, "enforcer-of-p reads "+resolved, program)
	assert.Equal(t, []string{r.clone, "fix-7"}, asked, "the lane is looked up in the clone of the project")
}

// holdConfig makes the repository dir look as if another git call writes its config: it plants config.lock, which git init of that repository cannot take.
func holdConfig(t *testing.T, dir string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.lock"), nil, 0o600))
}

func TestOpenPushRepository_LeavesAnExistingRepositoryAloneWhileAnotherCallHoldsItsConfigLock(t *testing.T) {
	t.Parallel()

	root := filepath.Join(t.TempDir(), "push")
	require.NoError(t, os.Mkdir(root, 0o700))
	dir := filepath.Join(root, "p.git")
	require.NoError(t, worktree.OpenPushRepository(t.Context(), worktree.PushLocal(dir), root, dir))

	holdConfig(t, dir)

	require.NoError(t, worktree.OpenPushRepository(t.Context(), worktree.PushLocal(dir), root, dir))
}

func TestFetchHead_CopiesOntoAnExistingRepositoryWhileAnotherCallHoldsItsConfigLock(t *testing.T) {
	t.Parallel()

	source := t.TempDir()
	git(t, source, "init", "-q", "-b", "main")
	git(t, source, "commit", "-q", "--allow-empty", "-m", "one")
	first := out(t, source, "rev-parse", "HEAD")
	root := filepath.Join(t.TempDir(), "push")
	require.NoError(t, os.Mkdir(root, 0o700))
	dir := filepath.Join(root, "p.git")
	require.NoError(t, worktree.FetchHead(t.Context(), root, dir, source, uploadPack, "fix-7", first))

	holdConfig(t, dir)
	git(t, source, "commit", "-q", "--allow-empty", "-m", "two")
	second := out(t, source, "rev-parse", "HEAD")

	require.NoError(t, worktree.FetchHead(t.Context(), root, dir, source, uploadPack, "fix-7", second))
	assert.Equal(t, second, out(t, dir, "rev-parse", "refs/heads/fix-7"))
}

func TestClones_OpenFindsTheRepositoryWhileAnotherCallHoldsItsConfigLock(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	_, err := r.clones.Open(t.Context(), "p", r.remote)
	require.NoError(t, err)

	holdConfig(t, r.push)

	repo, err := r.clones.Open(t.Context(), "p", r.remote)
	require.NoError(t, err)
	assert.Equal(t, r.push, repo.Dir)
}

func TestOpenPushRepository_ManyCallsAtOnceOnOneRepositoryAllSucceed(t *testing.T) {
	t.Parallel()

	root := filepath.Join(t.TempDir(), "push")
	require.NoError(t, os.Mkdir(root, 0o700))
	dir := filepath.Join(root, "p.git")
	require.NoError(t, worktree.OpenPushRepository(t.Context(), worktree.PushLocal(dir), root, dir))

	const callers = 16

	failed := make(chan error, callers)

	var group sync.WaitGroup

	for range callers {
		group.Go(func() { failed <- worktree.OpenPushRepository(t.Context(), worktree.PushLocal(dir), root, dir) })
	}

	group.Wait()
	close(failed)

	for err := range failed {
		require.NoError(t, err)
	}
}

func TestClones_OpenRefusesAnExistingPushRepositoryThatIsDamaged(t *testing.T) {
	t.Parallel()

	for name, damage := range map[string]func(t *testing.T, dir string){
		"it has no HEAD": func(t *testing.T, dir string) {
			t.Helper()
			require.NoError(t, os.Remove(filepath.Join(dir, "HEAD")))
		},
		"it has no objects": func(t *testing.T, dir string) {
			t.Helper()
			require.NoError(t, os.RemoveAll(filepath.Join(dir, "objects")))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newCloneRig(t)
			_, err := r.clones.Open(t.Context(), "p", r.remote)
			require.NoError(t, err)

			damage(t, r.push)

			_, err = r.clones.Open(t.Context(), "p", r.remote)
			require.ErrorContains(t, err, "the push repository "+r.push+" is damaged")
			require.ErrorContains(t, err, "Remove the folder "+r.push+", and the next open creates it again")
		})
	}
}

func TestOpenPushRepository_RefusesAConfigThatItCannotRead(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root can read every folder")
	}

	root := filepath.Join(t.TempDir(), "push")
	require.NoError(t, os.Mkdir(root, 0o700))
	dir := filepath.Join(root, "p.git")
	require.NoError(t, worktree.OpenPushRepository(t.Context(), worktree.PushLocal(dir), root, dir))
	require.NoError(t, exectest.ChmodFolder(dir, 0o000))
	t.Cleanup(func() { assert.NoError(t, exectest.ChmodFolder(dir, 0o700)) })

	err := worktree.OpenPushRepository(t.Context(), failing{dir: dir}, root, dir)

	require.ErrorContains(t, err, "read the config of the push repository "+dir)
	require.NotContains(t, err.Error(), "git init", "a config that cannot be read is not a missing config, so git init does not run")
}
