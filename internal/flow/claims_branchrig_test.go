package flow

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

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

func (r realBranches) RemoteHeads(ctx context.Context, project string) (string, error) {
	heads, err := r.lanes.Clones.RemoteHeads(ctx, project)
	if err != nil {
		*r.failed = append(*r.failed, err)
	}

	return heads, err
}

func (r realBranches) Holds(ctx context.Context, project, item, base, tip string) (bool, error) {
	held, err := r.lanes.Holds(ctx, project, item, base, tip)
	if err != nil {
		*r.failed = append(*r.failed, err)
	}

	return held, err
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
	lanes := worktree.Lanes{Clones: clones, Disk: func(context.Context, string) error { return nil }}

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

	_, err := r.lanes.Holds(t.Context(), testProject, testItem, "", r.tip)
	require.NoError(t, err)

	clone := filepath.Join(r.lanes.Clones.Repos, testProject)
	lane := worktree.LaneOf(clone, testItem)
	runGit(t, "", "clone", "-q", "--no-hardlinks", "--no-checkout", clone, lane)

	tree := filepath.Join(t.TempDir(), "the owner's tree")
	runGit(t, lane, "worktree", "add", "-q", "-b", testItem, tree, "origin/main")

	return tree
}
