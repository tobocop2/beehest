package flow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/workflow"
)

// readiedEvery is the time between two reads of the checks of a pull request that a merge marked ready. The first read comes after one such time, so the forge can list the new runs.
// CI has startReads reads to start, and the wait ends after readiedReads reads: about 10 minutes and about 2 hours. They are constants, not settings.
const (
	readiedEvery = time.Minute
	startReads   = 10
	readiedReads = 120
)

// stageOf is the stage of the wait at a round.
func stageOf(round int) merge.Stage {
	switch {
	case round >= readiedReads:
		return merge.StageLast
	case round >= startReads:
		return merge.StageRun
	}

	return merge.StageStart
}

// mergeIntended merges the member with the intent in its settings. A draft that is not merged leaves the call as a draft when its checks were not judged,
// so a later merge never takes the checks of the draft for the checks of a ready pull request.
func (b *batchBase) mergeIntended(ctx context.Context, m workflow.PullRequest, expect string, settings MergeSettings) (memberOutcome, error) {
	out, err := b.mergeReads(ctx, m, settings)

	switch {
	case !settings.Intent.Draft || err == nil && out.Status == memberMerged:
		return out, err
	case err != nil:
		return out, b.givenUp(m, err) //nolint:contextcheck // the batch session holds the context of the run in a field, and the call must outlive a cancel of it
	case out.Status == memberReadied:
		return b.mergeReadied(ctx, m, expect, settings)
	}

	return out, b.redraft(m)
}

// mergeReadied waits for the checks of the draft that the merge marked ready, and then merges it with a new intent.
func (b *batchBase) mergeReadied(ctx context.Context, m workflow.PullRequest, expect string, settings MergeSettings) (memberOutcome, error) {
	next, out, err := b.afterChecks(m, expect, settings) //nolint:contextcheck // the batch session holds the context of the run in a field
	if err != nil {
		return out, b.givenUp(m, err) //nolint:contextcheck // the batch session holds the context of the run in a field, and the call must outlive a cancel of it
	}

	if next == nil {
		return out, b.redraft(m)
	}

	settings.Intent, settings.OwnDraft = next, 0

	return b.mergeReads(ctx, m, settings)
}

// afterChecks waits for the checks of the ready pull request and then records the intent of its merge. A nil intent ends the member with the outcome and no merge.
func (b *batchBase) afterChecks(m workflow.PullRequest, expect string, settings MergeSettings) (*merge.Intent, memberOutcome, error) {
	got, err := b.awaitChecks(m, settings)
	if err != nil {
		return nil, memberOutcome{}, err
	}

	if got.Stop != merge.Done {
		out, _, err := verdictOf(got)

		return nil, out, err
	}

	read, err := b.recordedIntent("again", m, expect)
	if out, stopped := read.stop(); err != nil || stopped {
		return nil, out, err
	}

	// The checks of the ready pull request are judged. If it is a draft again, the merge refuses it.
	read.Intent.Draft, read.Intent.Checks = false, nil

	return &read.Intent, memberOutcome{}, nil
}

// redraft is the step that puts the pull request of the member back to draft. It writes nothing for one that is a draft, merged or closed.
func (b *batchBase) redraft(m workflow.PullRequest) error {
	_, err := runStep(b.s.e, b.s.ctx, b.stepName("redraft", m.Item), func(c context.Context) (bool, error) {
		_, err := b.s.e.draftOpen(c, b.s.in.Project, b.call.settings.Repo, m.Item)

		return err == nil, err
	}, dbos.WithStepMaxRetries(stepRetries))

	return err
}

// awaitChecks waits for the checks of a pull request that the merge marked ready. Each round is a durable sleep, then a recorded read, so a restart goes on at the round it reached.
// The forge lists a job that needs another one only when that one ends, so the wait ends for a merge only when two reads in a row say so. The round after the last one is for the second.
// The run holds no place on the exclusive queue in the wait, so another merge or gate of the repository can run.
func (b *batchBase) awaitChecks(m workflow.PullRequest, settings MergeSettings) (merge.Result, error) {
	settled := false

	for round := 1; round <= readiedReads+1; round++ {
		if _, err := b.s.e.sleep(b.s.ctx, cmp.Or(b.s.e.deps.Clock.Queued, readiedEvery)); err != nil {
			return merge.Result{}, err
		}

		read, err := runStep(b.s.e, b.s.ctx, fmt.Sprintf("%s@%d", b.stepName("checks", m.Item), round), func(c context.Context) (merge.Result, error) {
			return b.s.e.deps.Merge.Await(c, b.s.in.Project, m.Item, m.Head, settings, stageOf(round))
		})
		if err != nil || read.Reason != merge.Readied && (settled || read.Stop != merge.Done) {
			return read, err
		}

		settled = read.Stop == merge.Done
	}

	return merge.Result{}, fmt.Errorf("%w: the checks of item %s had no verdict at the last read", errMergeRefused, m.Item)
}

// givenUp puts the pull request back to draft when the wait ends with an error that ends the run, and returns the error. An engine stop leaves it ready: the run goes on later.
// The call is not a recorded step, because a canceled run cannot start one.
func (b *batchBase) givenUp(m workflow.PullRequest, err error) error {
	if !endsTheMerge(b.s.ctx) {
		return err
	}

	return errors.Join(err, b.s.draftMember(b.call.settings.Repo, m.Item))
}
