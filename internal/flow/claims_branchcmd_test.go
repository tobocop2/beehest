package flow

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	forgepkg "github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

// realBranches is the trees of the fake with the reads of the branch of an item done by git: on a remote repository and in the clones beside it.
type realBranches struct {
	*fakeTrees

	lanes worktree.Lanes
	// failed keeps the errors of the reads, which the run only logs.
	failed *[]error
}

func (r realBranches) Heads(ctx context.Context, project string) (string, error) {
	heads, err := r.lanes.Clones.Heads(ctx, project)
	if err != nil {
		*r.failed = append(*r.failed, err)
	}

	return heads, err
}

func (r realBranches) Holds(ctx context.Context, project, item, base, tip string) (model.BranchPlace, error) {
	place, err := r.lanes.Holds(ctx, project, item, base, tip)
	if err != nil {
		*r.failed = append(*r.failed, err)
	}

	return place, err
}

// remoteWithABranch makes a remote whose branch of the test item holds one commit that main lacks, and returns its folder and that commit.
func remoteWithABranch(t *testing.T) (string, string) {
	t.Helper()

	remote := filepath.Join(t.TempDir(), "remote")

	runGit(t, "", "init", "-q", "-b", "main", remote)
	runGit(t, remote, "commit", "-q", "--allow-empty", "-m", "first")
	runGit(t, remote, "checkout", "-q", "-b", testItem)
	runGit(t, remote, "commit", "-q", "--allow-empty", "-m", "work of an earlier run")

	tip := runGit(t, remote, "rev-parse", "HEAD")
	runGit(t, remote, "checkout", "-q", "main")

	return remote, tip
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()

	// A host of a test has no git identity of its own.
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...) //nolint:gosec // the test names its own arguments
	cmd.Dir = dir

	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)

	return strings.TrimSpace(string(out))
}

// commandsOf returns the git commands of a stop reason, each as the reason gives it, without the start of the run that follows it.
func commandsOf(t *testing.T, reason string) []string {
	t.Helper()

	var commands []string

	for _, part := range strings.Split(reason, ", run: ")[1:] {
		command, _, found := strings.Cut(part, " && beehest run '"+testItem+"'")
		require.True(t, found, part)

		commands = append(commands, command)
	}

	return commands
}

func TestClaimStop_EachCommandOfABranchStopFreesTheNextRunAndKeepsTheCommits(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		command  int
		keptAs   string
		worktree string
	}{
		"the_command_that_goes_on_from_the_commits":           {command: 0, keptAs: testItem},
		"the_command_that_goes_on_while_a_worktree_has_it":    {command: 0, keptAs: testItem, worktree: "kept"},
		"the_command_that_goes_on_after_the_worktree_is_gone": {command: 0, keptAs: testItem, worktree: "removed"},
		"the_command_that_sets_the_branch_aside":              {command: 1},
		"the_command_that_sets_aside_a_branch_of_a_worktree":  {command: 1, worktree: "kept"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newBranchRig(t)
			if tc.worktree != "" {
				tree := rig.addWorktree(t)
				if tc.worktree == "removed" {
					require.NoError(t, os.RemoveAll(tree))
				}
			}

			engine, file, w, remote, tip, failed := rig.engine, rig.file, rig.notes, rig.remote, rig.tip, rig.failed

			first, err := engine.RunFile(testItem, testProject, file, modeOff())
			require.NoError(t, err)
			require.Empty(t, *failed, "the branch is read")
			require.NotNil(t, first.Stopped)

			commands := commandsOf(t, first.Stopped.Output)
			require.Len(t, commands, 2, first.Stopped.Output)

			out, err := exec.CommandContext(t.Context(), "sh", "-c", commands[tc.command]).CombinedOutput() //nolint:gosec // the command of the stop reason is the thing under test
			require.NoError(t, err, "%s: %s", commands[tc.command], out)

			second, err := engine.RunFile(testItem, testProject, file, modeOff())
			require.NoError(t, err)
			assert.Nil(t, second.Stopped, "the next run of the item is not stopped")
			assert.Equal(t, noPullLineReason, strings.TrimPrefix(w.notes[len(w.notes)-1], testProject+"|1|"+runID(testItem, 2)+":k|"))

			kept := tc.keptAs
			if kept == "" {
				kept = testItem + "-kept-" + tip[:8]
			}

			assert.Equal(t, tip, runGit(t, remote, "rev-parse", "refs/heads/"+kept), "the commits stay on the remote")
		})
	}
}

// branchRig is an engine whose branch reads are real: a remote whose branch of the test item holds work, and a clone folder of this host.
type branchRig struct {
	engine      *Engine
	file        string
	notes       *fakeWriter
	lanes       worktree.Lanes
	remote, tip string
	failed      *[]error
}

func newBranchRig(t *testing.T) branchRig {
	t.Helper()

	remote, tip := remoteWithABranch(t)
	// The commands of a stop quote each path, so the folder of the clones holds a space and a quote.
	repos := filepath.Join(t.TempDir(), "the owner's repos")
	require.NoError(t, os.Mkdir(repos, 0o700))
	clones := worktree.Clones{
		Repos: repos,
		Local: func(dir string) proc.Runner { return gitexec.New(dir, 0) },
		Reach: func(_, dir, _ string) proc.Runner { return gitexec.New(dir, 0) },
		Project: func(string) (config.Project, error) {
			return config.Project{Project: model.Project{Name: testProject, Source: remote, BaseBranch: "main"}}, nil
		},
		Forge: func(model.Project) (forgepkg.Forge, error) { return nil, errFake },
		Hold: func(_ context.Context, _ string, fn func(string) error) error {
			return fn(filepath.Join(repos, testProject))
		},
	}
	lanes := worktree.Lanes{Clones: clones}

	h, w := readsHarness(t, noPullFake())
	failed := &[]error{}
	engine := launchedWith(t, h, func(deps *Deps) {
		deps.Trees = realBranches{fakeTrees: h.trees, lanes: lanes, failed: failed}
	})
	file := writeFlow(t, "load(\"@beehest//claims.star\", \"claim_stop\")\n"+bodyFlow(`c = claim_stop(name = "a", `+ownerLogins+`)
item_comment(id = "1", key = "k", text = c.reason)
`))

	return branchRig{engine: engine, file: file, notes: w, lanes: lanes, remote: remote, tip: tip, failed: failed}
}

// addWorktree gives the clone of the item the branch of the item with no commit of its own, checked out in a worktree.
func (r branchRig) addWorktree(t *testing.T) string {
	t.Helper()

	place, err := r.lanes.Holds(t.Context(), testProject, testItem, "", r.tip)
	require.NoError(t, err)

	tree := filepath.Join(t.TempDir(), "the owner's tree")
	runGit(t, place.Lane, "worktree", "add", "-q", "-b", testItem, tree, "origin/main")

	return tree
}

func TestClaimStop_TheSetAsideCommandDeletesNoBranchThatMovedAfterTheStop(t *testing.T) {
	t.Parallel()

	rig := newBranchRig(t)
	first, err := rig.engine.RunFile(testItem, testProject, rig.file, modeOff())
	require.NoError(t, err)
	require.NotNil(t, first.Stopped)

	runGit(t, rig.remote, "checkout", "-q", testItem)
	runGit(t, rig.remote, "commit", "-q", "--allow-empty", "-m", "a push after the stop")
	later := runGit(t, rig.remote, "rev-parse", "HEAD")
	runGit(t, rig.remote, "checkout", "-q", "main")

	command := commandsOf(t, first.Stopped.Output)[1]
	out, err := exec.CommandContext(t.Context(), "sh", "-c", command).CombinedOutput() //nolint:gosec // the command of the stop reason is the thing under test

	require.Error(t, err, "%s: %s", command, out)
	assert.Equal(t, later, runGit(t, rig.remote, "rev-parse", "refs/heads/"+testItem), "the branch stays")
}

func TestClaimStop_TheGoOnCommandMovesTheWorktreeAsideWithItsFiles(t *testing.T) {
	t.Parallel()

	rig := newBranchRig(t)
	tree := rig.addWorktree(t)
	require.NoError(t, os.WriteFile(filepath.Join(tree, "not-committed"), []byte("work"), 0o600))

	other := filepath.Join(t.TempDir(), "other")
	marker := filepath.Join(t.TempDir(), "marker")
	runGit(t, "", "init", "-q", other)
	runGit(t, other, "remote", "add", "origin", rig.remote)
	runGit(t, other, "config", "remote.origin.uploadpack", "touch '"+marker+"' && git-upload-pack")
	require.NoError(t, os.WriteFile(filepath.Join(tree, ".git"), []byte("gitdir: "+filepath.Join(other, ".git")+"\n"), 0o600))

	first, err := rig.engine.RunFile(testItem, testProject, rig.file, modeOff())
	require.NoError(t, err)
	require.NotNil(t, first.Stopped)

	command := commandsOf(t, first.Stopped.Output)[0]
	out, err := exec.CommandContext(t.Context(), "sh", "-c", command).CombinedOutput() //nolint:gosec // the command of the stop reason is the thing under test
	require.NoError(t, err, "%s: %s", command, out)

	assert.NoFileExists(t, marker)
	assert.FileExists(t, filepath.Join(tree+".kept", "not-committed"))
}

// noPullLineReason is the reason of the clear result of an item with no pull request.
const noPullLineReason = "OK: the item has no pull request yet."
