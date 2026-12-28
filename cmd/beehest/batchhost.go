package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/landing"
	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
	"github.com/tobocop2/beehest/internal/review"
)

// batchGitTimeout is the time that one git call of merge may run.
const batchGitTimeout = 10 * time.Minute

// batchIdentity is the author and committer of the union commits. They exist in the object database of the worktree only, and no forge sees them.
func batchIdentity() []string {
	return []string{"-c", "user.name=" + flow.EngineName, "-c", "user.email=" + flow.EngineEmail}
}

// batchHost serves merge: git in the worktree of the item, the base tip on the forge, and the intent of a member merge.
type batchHost struct {
	pulls    pulls
	programs program.Programs
	base     baseFetcher
}

// baseFetcher fetches every branch of the remote of the project, and the tags that git follows from them, into its clone, from the address that the
// engine read.
type baseFetcher interface {
	Fetch(ctx context.Context, project string) error
}

// signed runs git with the identity of the union commits in front of the arguments.
type signed struct {
	run func(ctx context.Context, args []string) model.CommandResult
}

func (s signed) Run(ctx context.Context, args []string) model.CommandResult {
	return s.run(ctx, append(batchIdentity(), args...))
}

// Read is Run for a call that changes nothing.
func (s signed) Read(ctx context.Context, args []string) model.CommandResult {
	return s.Run(proc.WithReadOnly(ctx), args)
}

// reads returns the git reads of merge, over the git of the project programs and the clone that the base fetcher fills.
func (h batchHost) reads() worktree.BatchReads {
	return worktree.BatchReads{
		Git: h.programs.Git, Timeout: batchGitTimeout, Trees: h.programs.Trees,
		Fetch: func(ctx context.Context, project string) error { return h.base.Fetch(ctx, project) },
	}
}

// Git returns git over the worktree of the item.
func (h batchHost) Git(ctx context.Context, project, item string) (landing.GitCLI, error) {
	dir, err := h.reads().Folder(ctx, project, item)
	if err != nil {
		return landing.GitCLI{}, err
	}

	return landing.GitCLI{Exec: signed{run: h.programs.Local(project, "git", dir, batchGitTimeout).Run}}, nil
}

// Tip reads the tip of the base on the forge, fetches the branches of the remote into the clone, and returns the tip with its tree id.
func (h batchHost) Tip(ctx context.Context, project, item, base string) (landing.Tip, error) {
	built, err := h.pulls.forgeOf(project)
	if err != nil {
		return landing.Tip{}, err
	}

	commit, err := worktree.ForgeTip(ctx, built, project, base)
	if err != nil {
		return landing.Tip{}, err
	}

	dir, err := h.reads().Fetched(ctx, project, item, base)
	if err != nil {
		return landing.Tip{}, err
	}

	tree, err := h.reads().Tree(ctx, project, dir, commit)

	return landing.Tip{Commit: commit, Tree: tree}, err
}

// Prove checks on the forge that each landed member is on the base, merged or on the vehicle commit, and returns the item and the reason for each one it cannot prove.
// A forge that cannot compare commits or list trees leaves every member unproven, and the reasons say why.
func (h batchHost) Prove(ctx context.Context, project, base string, start, end landing.Tip, landed []landing.Member) ([]landing.Outcome, error) {
	built, err := h.pulls.forgeOf(project)
	if err != nil {
		return nil, err
	}

	return landing.Prove(ctx, built, base, start, end, landed), nil
}

// Intent reads the pull request of the item once and requires it OPEN. For a draft it reads the checks of the head too. It writes nothing to the forge.
func (h batchHost) Intent(ctx context.Context, project, item, repo, _, tipTree string, now time.Time) (merge.Intent, error) {
	built, number, err := h.pulls.target(ctx, project, item, repo)
	if err != nil {
		return merge.Intent{}, err
	}

	facts, err := model.WithoutListRefusals(built.PullRead(ctx, number))
	if err != nil {
		return merge.Intent{}, fmt.Errorf("read the pull request of item %s: %w", item, err)
	}

	if facts.Number != number {
		return merge.Intent{}, fmt.Errorf("the read of item %s answered for pull request %d, not %d", item, facts.Number, number)
	}

	if state := strings.ToUpper(strings.TrimSpace(facts.State)); state != stateOpen {
		return merge.Intent{}, fmt.Errorf("the pull request of item %s is %s, %w, so a merge cannot be tied to this run", item, state, flow.ErrMemberNotOpen)
	}

	return intentOf(ctx, built, facts, item, tipTree, now)
}

// intentOf makes the intent of the item from the read of its pull request. For a draft it reads the checks first.
func intentOf(ctx context.Context, built forge.Forge, facts model.PullFacts, item, tipTree string, now time.Time) (merge.Intent, error) {
	if !facts.Draft {
		return merge.NewIntent(facts, nil, tipTree, now), nil
	}

	checks, err := built.PRChecks(ctx, facts.Number)
	if err != nil {
		return merge.Intent{}, fmt.Errorf("read the checks of the draft of item %s: %w", item, err)
	}

	return merge.NewIntent(facts, checks, tipTree, now), nil
}

// Pull reads the standing of the pull request of the item through the standing review. A non-empty reviewed is the commit that was marked ready: a head that is another commit
// with the same tree is a rewrite of it. A read that fails goes into Unread, and an item with only a closed pull request is closed.
func (h batchHost) Pull(ctx context.Context, project, item, repo, reviewed string) (review.Standing, error) {
	built, number, err := h.pulls.target(ctx, project, item, repo)
	if errors.Is(err, forge.ErrNoPull) {
		return closedPull(ctx, built, item, err)
	}

	if err != nil {
		return review.Standing{}, err
	}

	standing := review.Pull(ctx, built, number)
	if reviewed != "" {
		standing.Compare(ctx, built, reviewed)
	}

	return standing, nil
}

// stateOpen is the state of a pull request that is open.
const stateOpen = "OPEN"

// Draft makes the pull request of the item a draft.
func (h batchHost) Draft(ctx context.Context, project, item, repo string) error {
	built, number, err := h.pulls.target(ctx, project, item, repo)
	if err != nil {
		return err
	}

	return built.SetDraft(ctx, number, true)
}

// Post posts the statuses on the pull request of the item as the writer role, with the status poster of the merge.
func (h batchHost) Post(ctx context.Context, project, item, repo string, statuses []model.CommitStatus) (string, error) {
	built, _, err := h.pulls.target(ctx, project, item, repo)
	if err != nil {
		return "", err
	}

	return statusPost{project: h.pulls.projects[project].Project, forge: built.Forge, statuses: statuses}.Post(ctx, merge.Approval{})
}

// closedPull is the standing of an item that has no open or merged pull request: closed when the forge lists a closed one, else the error of the lookup.
func closedPull(ctx context.Context, built forge.Forge, item string, missing error) (review.Standing, error) {
	rows, err := itemPulls(ctx, built, item)
	if err != nil {
		return review.Standing{}, err
	}

	number, err := numberIn(rows, item, "closed")
	if err != nil || number == 0 {
		return review.Standing{}, cmp.Or(err, missing)
	}

	return review.Standing{Number: number, Closed: true}, nil
}
