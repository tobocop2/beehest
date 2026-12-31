package flow

import (
	"context"

	"github.com/tobocop2/beehest/internal/ciruns"
	"github.com/tobocop2/beehest/internal/merge"
	trackerstore "github.com/tobocop2/beehest/internal/store"
)

// runWrites is the write handle of one item run: every write of the run to the forge, the tracker or a program goes through it.
type runWrites struct {
	e       *Engine
	run     string
	item    string
	project string
}

// writes returns the write handle of the run of the script.
func (s *script) writes() runWrites {
	return runWrites{e: s.e, run: workflowID(s.ctx), item: s.in.Item, project: s.in.Project}
}

// trusted is the claim read of an item run: the context of its claim when the run holds a trusted claim now.
func (w runWrites) trusted(context.Context) (context.Context, error) {
	return w.e.claimed(w.run, w.item, w.project)
}

// claimedCall reads the claim with read, then runs call under ctx, which the end of the claim also ends.
func claimedCall(ctx context.Context, read func(context.Context) (context.Context, error), call func(context.Context) error) error {
	claim, err := read(ctx)
	if err != nil {
		return err
	}

	bound, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	defer context.AfterFunc(claim, func() { cancel(context.Cause(claim)) })()

	return call(bound)
}

// PRComment writes a comment on the pull request pr, or on the pull request of an item when pr is 0.
func (w runWrites) PRComment(ctx context.Context, project, item string, pr int, key, text string) (number int, err error) {
	err = claimedCall(ctx, w.trusted, func(c context.Context) error {
		number, err = w.e.deps.Forge.Comment(c, project, item, pr, key, text)

		return err
	})

	return number, err
}

// PRReview posts a review on the pull request pr, or on the pull request of an item when pr is 0.
func (w runWrites) PRReview(ctx context.Context, project, item string, pr int, req ReviewRequest) (number int, err error) {
	err = claimedCall(ctx, w.trusted, func(c context.Context) error {
		number, err = w.e.deps.Forge.Review(c, project, item, pr, req)

		return err
	})

	return number, err
}

// ResolveThread resolves a review thread of the pull request pr, or of the pull request of an item when pr is 0.
func (w runWrites) ResolveThread(ctx context.Context, project, item string, pr int, thread string) (number int, changed bool, err error) {
	err = claimedCall(ctx, w.trusted, func(c context.Context) error {
		number, changed, err = w.e.deps.Forge.ResolveThread(c, project, item, pr, thread)

		return err
	})

	return number, changed, err
}

// Edit writes the title and the body of the open pull request of an item.
func (w runWrites) Edit(ctx context.Context, project, item string, req EditRequest) (edited EditResult, err error) {
	err = claimedCall(ctx, w.trusted, func(c context.Context) error {
		edited, err = w.e.deps.Forge.Edit(c, project, item, req)

		return err
	})

	return edited, err
}

// Tag changes the labels and the milestone of an issue or a pull request, or of the open pull request of an item.
func (w runWrites) Tag(ctx context.Context, project, item string, req TagRequest) (tagged TagResult, err error) {
	err = claimedCall(ctx, w.trusted, func(c context.Context) error {
		tagged, err = w.e.deps.Forge.Tag(c, project, item, req)

		return err
	})

	return tagged, err
}

// Open opens the pull request of an item.
func (w runWrites) Open(ctx context.Context, project, item string, req OpenRequest) (opened OpenResult, err error) {
	err = claimedCall(ctx, w.trusted, func(c context.Context) error {
		opened, err = w.e.deps.Forge.Open(c, project, item, req)

		return err
	})

	return opened, err
}

// Push pushes a head of the clone of the project to a branch. A pending merge that pins another head on the branch refuses the push.
func (w runWrites) Push(ctx context.Context, project, item, branch, head, expect string) error {
	return claimedCall(ctx, w.trusted, func(c context.Context) error {
		if err := w.mayPush(c, branch, head); err != nil {
			return err
		}

		return w.e.deps.Forge.Push(c, project, item, branch, head, expect)
	})
}

// PushTag pushes a head of the clone of the project to a lightweight tag. A pin of a pending merge is about a branch, so it does not refuse a tag.
func (w runWrites) PushTag(ctx context.Context, project, item, tag, head string) error {
	return claimedCall(ctx, w.trusted, func(c context.Context) error { return w.e.deps.Forge.PushTag(c, project, item, tag, head) })
}

// FetchPull fetches the head of the admitted pull request into the lane of the item, as a run that holds a trusted claim. The lane is made first, since a foreign run has run no step in it yet.
func (w runWrites) FetchPull(ctx context.Context, project, item string, pull admittedPull) (head string, err error) {
	err = claimedCall(ctx, w.trusted, func(c context.Context) error {
		if _, ensured := w.e.deps.Trees.Ensure(c, project, item, "", ""); ensured != nil {
			return ensured
		}

		head, err = w.e.deps.Forge.FetchPull(c, project, item, pull.number)

		return err
	})

	return head, err
}

// HandOver marks the pull request of an item ready for review at head, through the guards of the merge.
func (w runWrites) HandOver(ctx context.Context, project, item, head string, settings MergeSettings) (result merge.Result, err error) {
	err = claimedCall(ctx, w.trusted, func(c context.Context) error {
		result, err = w.e.deps.Merge.HandOver(c, project, item, head, settings)

		return err
	})

	return result, err
}

// Create files a tracker item under the key.
func (w runWrites) Create(ctx context.Context, project, key string, item trackerstore.NewItem) (id string, created bool, err error) {
	err = claimedCall(ctx, w.trusted, func(c context.Context) error {
		id, created, err = w.e.deps.Writer.Create(c, project, key, item)

		return err
	})

	return id, created, err
}

// SetStatus sets the status of a tracker item.
func (w runWrites) SetStatus(ctx context.Context, project, id string, status trackerstore.Status) error {
	return claimedCall(ctx, w.trusted, func(c context.Context) error { return w.e.deps.Writer.SetStatus(c, project, id, status) })
}

// ItemComment writes a comment on a tracker item under the key.
func (w runWrites) ItemComment(ctx context.Context, project, id, key, text string) error {
	return claimedCall(ctx, w.trusted, func(c context.Context) error { return w.e.deps.Writer.Comment(c, project, id, key, text) })
}

// Run starts the program of a command or a write and waits for it.
func (w runWrites) Run(ctx context.Context, request CommandRequest) (out CommandOutput, err error) {
	err = claimedCall(ctx, w.trusted, func(c context.Context) error {
		out, err = w.e.deps.Commands.Run(c, request)

		return err
	})

	return out, err
}

// SweepRuns cancels and reruns the Actions runs of a branch of the project, as a run that holds a trusted claim.
func (w runWrites) SweepRuns(ctx context.Context, project string, req ciruns.Request) (done ciruns.Result, err error) {
	err = claimedCall(ctx, w.trusted, func(c context.Context) error {
		runs, err := w.e.deps.Forge.Runs(c, project)
		if err != nil {
			return err
		}

		done, err = ciruns.Sweep(c, runs, req)
		if err != nil && c.Err() == nil { // a sweep that the forge failed is told in the result, and a lost claim or a canceled run still ends the step
			done.Failure, err = err.Error(), nil
		}

		return err
	})

	return done, err
}
