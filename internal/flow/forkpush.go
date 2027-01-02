package flow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/workflow"
)

// recordedPush is one finished push step of a run of an item: the branch that it pushed to and the head that it left there.
type recordedPush struct {
	run, branch, head string
}

// pushesOf lists the pushes that the runs of item recorded, the newest attempt and its newest push first. It is the proof of which commits a fork may replace,
// so a head that is not a full commit id is left out: git resolves any other name in the push repository, and the lease would name another commit.
func pushesOf(v storeView, item string) ([]recordedPush, error) {
	attempts, err := attemptsOf(v, item)
	if err != nil {
		return nil, fmt.Errorf("list the runs of item %s: %w", item, err)
	}

	slices.SortFunc(attempts, func(a, b run) int { return cmp.Compare(b.Attempt, a.Attempt) })

	var pushes []recordedPush

	for _, attempt := range attempts {
		records, err := dbos.GetWorkflowSteps(v.flow, attempt.Status.ID, dbos.WithStepsLoadOutput(true))
		if err != nil {
			return nil, fmt.Errorf("read the steps of %s: %w", attempt.Status.ID, err)
		}

		pushes = append(pushes, recordedPushes(attempt.Status.ID, records)...)
	}

	return pushes, nil
}

// recordedPushes lists the finished push steps in records, the newest first. A push_tag step is no push here: git refuses to move a tag.
func recordedPushes(run string, records []dbos.StepInfo) []recordedPush {
	var pushes []recordedPush

	for _, record := range slices.Backward(records) {
		outputs := recordedOutputs(record)
		branch, head := textOf(outputs[branchKeyword]), textOf(outputs[headKeyword])

		if isPushStep(record.StepName) && branch != "" && workflow.FullCommitID(headKeyword, head) == nil {
			pushes = append(pushes, recordedPush{run: run, branch: branch, head: head})
		}
	}

	return pushes
}

// headsOn returns the heads of pushes on branch, each once: older holds those of every run but the run id, and all holds those of every run.
// A remote on a case-insensitive disk holds two names that differ only by case as one branch, so the names compare without case.
func headsOn(pushes []recordedPush, branch, id string) (older, all []string) {
	for _, push := range pushes {
		if !strings.EqualFold(push.branch, branch) {
			continue
		}

		if !slices.Contains(all, push.head) {
			all = append(all, push.head)
		}

		if push.run != id && !slices.Contains(older, push.head) {
			older = append(older, push.head)
		}
	}

	return older, all
}

// madeByFork reports whether beehest fork made the run id: the store records the run that it was forked from.
func madeByFork(v storeView, id string) (bool, error) {
	rows, err := v.List(dbos.WithFilterWorkflowIDs(id))
	if err != nil {
		return false, fmt.Errorf("read the run %s: %w", id, err)
	}

	return slices.ContainsFunc(rows, func(row dbos.WorkflowStatus) bool { return row.ForkedFrom != "" }), nil
}

// pushHead is the write of a push step.
//
// A run that beehest fork made builds other commits than the runs before it, so a plain push to a branch that one of them pushed is refused. Such a run
// replaces a commit that a run of its item pushed and recorded, and no other. Each try is one push that git checks against the remote: the plain push takes
// only a new branch or a fast forward, and a push with a lease takes only the commit that the lease names. So no read of the remote comes before a write.
func (s *script) pushHead(ctx context.Context, branch, head, expect string) error {
	id := workflowID(s.ctx)
	write := func(lease string) error { return s.writes().Push(ctx, s.in.Project, s.in.Item, branch, head, lease) }

	isFork, err := madeByFork(s.e.store(), id)
	if err != nil {
		return err
	}

	switch {
	case !isFork:
		return write(expect)
	case expect != "":
		return s.forkLease(id, branch, expect, write)
	default:
		return s.forkReplace(id, branch, write)
	}
}

// forkReplace is the push of a fork for a step that names no lease: a plain push, and after a refusal a push with a lease on each head that a run of the
// item pushed to the branch.
func (s *script) forkReplace(id, branch string, write func(string) error) error {
	refused := write("")
	if refused == nil {
		return nil
	}

	pushes, err := pushesOf(s.e.store(), s.in.Item)
	if err != nil {
		return fmt.Errorf("%w. Read the pushes of the item: %w", refused, err)
	}

	older, _ := headsOn(pushes, branch, id)
	if len(older) == 0 {
		return refused
	}

	if err := leasePush(older, write); err != nil {
		return fmt.Errorf("%w. Run %s is a fork: it replaces a commit on branch %s only when a run of item %s pushed that commit. The push with a lease failed: %w",
			refused, id, branch, s.in.Item, err)
	}

	return nil
}

// leasePush pushes with each lease in turn until one passes. When none does, it returns the error of the first, which names the newest commit of the item
// and so tells why a branch that holds it was refused, such as a rule of the remote against a forced push.
func leasePush(leases []string, write func(string) error) (first error) {
	for _, lease := range leases {
		err := write(lease)
		if err == nil {
			return nil
		}

		first = cmp.Or(first, err)
	}

	return first
}

// warnOfBranches tells req.Warn, before the fork makes a run, which branches that a run of the item pushed now hold a commit that no run of it pushed:
// the new run cannot push such a branch unless its own commits hold that commit. It runs outside probe.lock, since it reads the remote. A request that cannot
// fork says nothing here: the fork itself refuses it.
func (c *Client) warnOfBranches(req ForkRequest) {
	if req.Warn == nil || c.give.Trees == nil {
		return
	}

	in, ok := c.pushingInput(req.Run)
	if !ok {
		return
	}

	lines, err := c.branchLines(in)
	if err != nil {
		req.Warn(fmt.Sprintf("cannot tell whether the new run can push the branches of item %s: %v", in.Item, err))

		return
	}

	for _, line := range lines {
		req.Warn(line)
	}
}

// branchLines reads the pushes of the item and, when it has one, the branches of the remote, and gives the warnings of branchWarnings.
func (c *Client) branchLines(in ItemInput) ([]string, error) {
	pushes, err := pushesOf(c.store(), in.Item)
	if err != nil || len(pushes) == 0 {
		return nil, err
	}

	heads, err := c.remoteHeads(in)
	if err != nil {
		return nil, err
	}

	return branchWarnings(in.Item, heads, pushes), nil
}

// pushingInput is the input of the run id. ok is false for a run that cannot be read and for a run of a project with no repository.
func (c *Client) pushingInput(id string) (in ItemInput, ok bool) {
	source, err := c.runWithID(id)
	if err != nil {
		return in, false
	}

	in, err = source.input()

	return in, err == nil && (c.give.Repository == nil || c.give.Repository(in.Project))
}

// branchWarnings gives one line for each branch of pushes whose tip in heads is a commit that no push of pushes left there.
func branchWarnings(item, heads string, pushes []recordedPush) []string {
	var seen, lines []string

	for _, push := range pushes {
		if slices.Contains(seen, push.branch) {
			continue
		}

		seen = append(seen, push.branch)
		_, all := headsOn(pushes, push.branch, "")

		if tip, found := branchTip(heads, push.branch); found && !slices.Contains(all, tip) {
			lines = append(lines, fmt.Sprintf("branch %s holds commit %s, which no run of item %s pushed, so the new run cannot push it unless its own commits hold that commit. "+
				"To let the new run push, first keep that commit on a branch with another name, then run git push <remote> --delete %s, then run beehest run %s",
				push.branch, tip, item, push.branch, item))
		}
	}

	return lines
}

// remoteHeads returns the git ls-remote --heads lines of the remote of the project of the run, under the lock of the clone.
func (c *Client) remoteHeads(in ItemInput) (heads string, err error) {
	ctx, cancel := c.give.limit(context.Background())
	defer cancel()

	locked := c.give.Trees.WithTree(ctx, in.Project, in.Item, func(string) { heads, err = c.give.Trees.Heads(ctx, in.Project) })

	return heads, errors.Join(locked, err)
}

// forkLease is the push of a fork for a step that names a lease. The lease of a fork names only a commit that a run of the item pushed to the branch,
// when a run before this one pushed to it at all.
func (s *script) forkLease(id, branch, expect string, write func(string) error) error {
	pushes, err := pushesOf(s.e.store(), s.in.Item)
	if err != nil {
		return err
	}

	older, all := headsOn(pushes, branch, id)
	if len(older) > 0 && !slices.Contains(all, expect) {
		return fmt.Errorf("%w: run %s is a fork, and no run of item %s pushed commit %s to branch %s, so the fork does not replace it", errBadFork, id, s.in.Item, expect, branch)
	}

	return write(expect)
}
