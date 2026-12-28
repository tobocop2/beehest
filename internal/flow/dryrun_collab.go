package flow

import (
	"context"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/landing"
	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/review"
)

// dryQueue answers every queue read of a dry run with an empty queue: no open item, no open pull request, no closing issue. A pull request and an issue read as OPEN.
type dryQueue struct{}

func (dryQueue) ItemList(context.Context, string, string) ([]model.Item, error) { return nil, nil }

func (dryQueue) OpenPulls(context.Context, string, string) ([]model.OpenPull, error) { return nil, nil }

func (dryQueue) PullState(context.Context, string, int) (string, error) { return issueOpen, nil }

func (dryQueue) IssueState(context.Context, string, int) (state string, found bool, err error) {
	return issueOpen, true, nil
}

func (dryQueue) PullClosing(context.Context, string, int) ([]model.IssueRef, error) { return nil, nil }

func (dryQueue) MergedPulls(context.Context, string, string) ([]model.MergedPull, error) {
	return nil, nil
}

// dryHosts starts and stops no host. A start reports the host as started, so the stop of the same run walks, and a stop succeeds.
// A lost job has no proof, as in a build with no host keeper. No host is absent and no host is sized, so the start of a gate host is not walked: a dry run has no host to start and no size table to count the gates that wait.
type dryHosts struct{}

func (dryHosts) Up(_ context.Context, _, cluster string, _ func(string) (int, error)) (started bool, chosen string, err error) {
	return true, cluster, nil
}

func (dryHosts) Absent(context.Context, string, string) (bool, error) { return false, nil }

func (dryHosts) Sized(string, string) (bool, error) { return false, nil }

func (dryHosts) Defer(_ context.Context, _, cluster string) (deferred bool, chosen string, err error) {
	return false, cluster, nil
}

func (dryHosts) Teardown(context.Context, string, string) error { return nil }

func (dryHosts) LostProof(context.Context, string, string, string) (model.LostProof, error) {
	return model.LostProof{Note: noHostReader}, nil
}

func (dryHosts) Candidates(_ context.Context, _ string, clusters []string) []host.Candidate {
	return allReady(clusters)
}

// allReady is a ready candidate for each cluster, with no load reading.
func allReady(clusters []string) []host.Candidate {
	ready := make([]host.Candidate, len(clusters))
	for i, cluster := range clusters {
		ready[i] = host.Candidate{Name: cluster, Ready: true}
	}

	return ready
}

func (dryHosts) StartCleanup(context.Context, string, string) error { return nil }

func (dryHosts) CheckCredentials(context.Context, string) error { return nil }

// dryMerger merges every pull request and hands every one over: each call of a dry run is done and reaches no forge. Its one line says so.
type dryMerger struct{}

const (
	dryMergeLine = "a dry run merges no pull request on the forge"
	dryReadyLine = "a dry run marks no pull request ready on the forge"
)

func (dryMerger) Merge(context.Context, string, string, string, MergeSettings) (merge.Result, error) {
	return merge.Result{Stop: merge.Done, Lines: []string{dryMergeLine}}, nil
}

func (dryMerger) HandOver(context.Context, string, string, string, MergeSettings) (merge.Result, error) {
	return merge.Result{Stop: merge.Done, Lines: []string{dryReadyLine}}, nil
}

func (dryMerger) Poll(context.Context, string, string, string, MergeSettings, bool) (merge.Result, error) {
	return merge.Result{Stop: merge.Done, Lines: []string{dryMergeLine}}, nil
}

func (dryMerger) Await(context.Context, string, string, string, MergeSettings, merge.Stage) (merge.Result, error) {
	return merge.Result{Stop: merge.Done, Lines: []string{dryMergeLine}}, nil
}

func (dryMerger) Disarm(context.Context, string, string, string, MergeSettings) error { return nil }

// drySigned runs git with an identity in front of the arguments, as the batch host does for the union commits. The dry git ignores the config of the user, so a commit has no author without it.
type drySigned struct{ run gitexec.Runner }

func (s drySigned) Run(ctx context.Context, args []string) model.CommandResult {
	identity := []string{"-c", "user.name=dry", "-c", "user.email=dry@example.com", "-c", "commit.gpgsign=false"}

	return s.run.Run(ctx, append(identity, args...))
}

// Read is Run for a call that changes nothing.
func (s drySigned) Read(ctx context.Context, args []string) model.CommandResult {
	return s.Run(proc.WithReadOnly(ctx), args)
}

// dryBatch is the batch host of a dry run. Its git is the git of the dry worktree and its base tip is the base commit of that worktree, with the tree of that commit.
// The base commit is the parent of the dry head, so a member that holds the dry head differs from the tip. The dry pull request reads as merged, so the watch of a hand-off ends at its first read.
// A status post writes nothing and says why.
type dryBatch struct{ tree, head string }

func (b dryBatch) Prove(context.Context, string, string, landing.Tip, landing.Tip, []landing.Member) ([]landing.Outcome, error) {
	return nil, nil
}

func (b dryBatch) Git(context.Context, string, string) (landing.GitCLI, error) {
	return landing.GitCLI{Exec: drySigned{run: dryRunner(b.tree)}}, nil
}

func (b dryBatch) Tip(ctx context.Context, _, _, _ string) (landing.Tip, error) {
	out, err := dryGit(ctx, b.tree, []string{"rev-parse", b.head + "~1", b.head + "~1^{tree}"})
	if err != nil {
		return landing.Tip{}, err
	}

	base, tree, _ := strings.Cut(out, "\n")

	return landing.Tip{Commit: base, Tree: tree}, nil
}

func (b dryBatch) Intent(_ context.Context, _, _, _, base, tipTree string, now time.Time) (merge.Intent, error) {
	return merge.Intent{PR: dryPull, Head: b.head, Base: base, BaseTipTree: tipTree, State: issueOpen, Time: now}, nil
}

func (b dryBatch) Pull(context.Context, string, string, string, string) (review.Standing, error) {
	return review.Standing{Number: dryPull, Head: b.head, Merged: true}, nil
}

func (b dryBatch) Draft(context.Context, string, string, string) error { return nil }

func (b dryBatch) Post(context.Context, string, string, string, []model.CommitStatus) (skipped string, err error) {
	return "a dry run posts no status", nil
}
