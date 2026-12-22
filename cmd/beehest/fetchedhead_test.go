package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

// theirFile is a file that only the pull request of the rig holds.
const theirFile = "theirs.txt"

// fetchedRig is the push rig with pull request 7 on its remote, and the agents of the engine over the real worktrees. Only the agent CLI is a fake: it records what its folder holds.
type fetchedRig struct {
	pushRig

	agents agents
	other  string
	// folder, commit and theirs are what the last agent found: its folder, the HEAD there and the text of theirFile.
	folder, commit, theirs string
}

func newFetchedRig(t *testing.T) *fetchedRig {
	t.Helper()

	r := &fetchedRig{pushRig: newPushRig(t), other: filepath.Join(t.TempDir(), "other")}
	runGit(t, t.TempDir(), "clone", "-q", r.remote, r.other)

	fake := newAgentFixture("session=s1\n", agent.Result{Outcome: agent.OutcomeExited}).agents
	cfg := config.Config{Projects: r.pulls.projects, Runners: []model.Runner{{Name: "main", Agent: model.Agent("fake"), ConfigDir: t.TempDir()}}}
	r.agents = newAgents(cfg, r.opts, outerSystem, r.pulls.trees, newAdapters(nil, nil, nil), nil)
	r.agents.adapter, r.agents.checkouts = fake.adapter, filepath.Join(evaluated(t, t.TempDir()), "checkouts")
	r.agents.run = func(ctx context.Context, spec agent.Spec) agent.Result {
		head := proc.NewExecRunner("git", spec.Dir).Run(ctx, []string{"rev-parse", "HEAD"})
		r.folder, r.commit, r.theirs = spec.Dir, strings.TrimSpace(head.Stdout), ""

		if text, err := os.ReadFile(filepath.Join(spec.Dir, theirFile)); err == nil {
			r.theirs = string(text)
		}

		return fake.run(ctx, spec)
	}

	return r
}

// pushPull commits theirFile with the text as pull request 7 of the remote and returns the head.
func (r *fetchedRig) pushPull(t *testing.T, text string) string {
	t.Helper()

	require.NoError(t, os.WriteFile(filepath.Join(r.other, theirFile), []byte(text), 0o600))
	runGit(t, r.other, "add", theirFile)
	head := commitIn(t, r.other, text)
	runGit(t, r.other, "push", "-q", "--force", "origin", "HEAD:refs/pull/7/head")

	return head
}

// fetch runs the fetch of pull request 7 with the pusher of the engine.
func (r *fetchedRig) fetch(t *testing.T) string {
	t.Helper()

	head, err := pushing(r.pulls).FetchPull(t.Context(), "p", pushItem, 7)
	require.NoError(t, err)

	return head
}

// review runs a step with no edits that reads the commit at, or the head of the item for an empty at.
func (r *fetchedRig) review(t *testing.T, at string) {
	t.Helper()

	_, err := r.agents.Run(t.Context(), flow.AgentRequest{Project: "p", Item: pushItem, Call: "agent:review#1", Login: "main", Prompt: "read it", NoEdits: true, At: at})
	require.NoError(t, err)
}

func TestFetchedHead_TheReadOnlyAgentOpensTheFilesOfThePullRequestAndTheItemFolderStays(t *testing.T) {
	t.Parallel()

	r := newFetchedRig(t)
	pull := r.pushPull(t, "one")
	draft := filepath.Join(r.tree, "draft.txt")
	require.NoError(t, os.WriteFile(draft, []byte("not committed"), 0o600))

	head := r.fetch(t)
	r.review(t, head)

	assert.Equal(t, pull, head)
	assert.Equal(t, head, r.commit, "the folder of the agent is at the head that the fetch returned")
	assert.Equal(t, "one", r.theirs, "the agent opens the file of the pull request")
	assert.NoDirExists(t, r.folder, "the checkout is discarded when the step ends")

	assert.Equal(t, r.head, gitOut(t, r.tree, "rev-parse", "HEAD"), "the item folder stays at its commit")
	assert.NoFileExists(t, filepath.Join(r.tree, theirFile))
	assert.FileExists(t, draft, "a file that is not committed stays")
	assert.Equal(t, "main", gitOut(t, worktree.LaneOf(filepath.Join(reposFolder(r.opts.StateDir), "p"), pushItem), "branch", "--show-current"), "the clone of the item is on no foreign commit")
}

func TestFetchedHead_ALaterStepOfTheItemReadsNoCodeOfThePullRequest(t *testing.T) {
	t.Parallel()

	r := newFetchedRig(t)
	r.pushPull(t, "one")
	r.review(t, r.fetch(t))
	r.review(t, "")

	assert.Equal(t, r.head, r.commit)
	assert.Empty(t, r.theirs)

	kept, err := lanesOf(r.pulls.trees).Ensure(t.Context(), "p", pushItem, "", "")
	require.NoError(t, err)
	assert.Equal(t, r.tree, kept, "a later run of the item gets the same folder")
	assert.Equal(t, r.head, gitOut(t, kept, "rev-parse", "HEAD"))
}

func TestFetchedHead_ARerunReadsTheFirstHeadAfterThePullRequestMoved(t *testing.T) {
	t.Parallel()

	r := newFetchedRig(t)
	r.pushPull(t, "one")
	first := r.fetch(t)
	r.review(t, first)
	folder := r.folder

	r.pushPull(t, "two")
	require.NotEqual(t, first, r.fetch(t))
	r.review(t, first)

	assert.Equal(t, folder, r.folder, "the rerun works in the same folder, so its session can resume")
	assert.Equal(t, first, r.commit)
	assert.Equal(t, "one", r.theirs)
}

// A gate judges the head of the item folder, which a fetch does not move. The docs of pr_fetch say so.
func TestFetchedHead_AGateAfterAFetchJudgesTheItemFolderAndNotThePullRequest(t *testing.T) {
	t.Parallel()

	r := newFetchedRig(t)
	pull := r.pushPull(t, "one")
	require.Equal(t, pull, r.fetch(t))

	key, err := realGate(fetchRig{pushRig: r.pushRig}, "file://"+r.remote).Key(t.Context(), "p", pushItem, "", "main", "")

	require.NoError(t, err)
	assert.Equal(t, r.head, key.Head)
	assert.NotEqual(t, pull, key.Head)
}
