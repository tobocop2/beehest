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

func (r realBranches) Holds(ctx context.Context, project, item, base, tip string) (string, bool, error) {
	lane, held, err := r.lanes.Holds(ctx, project, item, base, tip)
	if err != nil {
		*r.failed = append(*r.failed, err)
	}

	return lane, held, err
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

	const call = "load(\"@beehest//claims.star\", \"claim_stop\")\n"

	for name, tc := range map[string]struct {
		command int
		keptAs  string
	}{
		"the_command_that_goes_on_from_the_commits": {command: 0, keptAs: testItem},
		"the_command_that_sets_the_branch_aside":    {command: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			remote, tip := remoteWithABranch(t)
			repos := filepath.Join(t.TempDir(), "the repos")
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

			h, w := readsHarness(t, noPullFake())
			var failed []error

			engine := launchedWith(t, h, func(deps *Deps) {
				deps.Trees = realBranches{fakeTrees: h.trees, lanes: worktree.Lanes{Clones: clones}, failed: &failed}
			})
			file := writeFlow(t, call+bodyFlow(`c = claim_stop(name = "a", `+ownerLogins+`)
item_comment(id = "1", key = "k", text = c.reason)
`))

			first, err := engine.RunFile(testItem, testProject, file, modeOff())
			require.NoError(t, err)
			require.Empty(t, failed, "the branch is read")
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

// noPullLineReason is the reason of the clear result of an item with no pull request.
const noPullLineReason = "OK: the item has no pull request yet."
