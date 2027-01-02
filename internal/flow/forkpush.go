package flow

import (
	"cmp"
	"context"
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

// pushesOf lists the pushes that the runs of the item of project recorded, the newest attempt and its newest push first. Two projects can each have an item
// with the same id, and their runs share the numbers, so a run of another project is left out. It is the proof of which commits a fork may replace,
// so a head that is not a full commit id is left out: git resolves any other name in the push repository, and the lease would name another commit.
func pushesOf(v storeView, project, item string) ([]recordedPush, error) {
	attempts, err := projectAttempts(v, project, item)
	if err != nil {
		return nil, err
	}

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

// projectAttempts lists the runs of the item of project, the newest attempt first.
func projectAttempts(v storeView, project, item string) ([]run, error) {
	attempts, err := attemptsOf(v, item, dbos.WithFilterLoadInput(true))
	if err != nil {
		return nil, fmt.Errorf("list the runs of item %s: %w", item, err)
	}

	kept, err := ofProject(attempts, project)
	slices.SortFunc(kept, func(a, b run) int { return cmp.Compare(b.Attempt, a.Attempt) })

	return kept, err
}

// ofProject keeps the attempts of project. A run whose input cannot be read may be of any project, so it is an error.
func ofProject(attempts []run, project string) ([]run, error) {
	var kept []run

	for _, attempt := range attempts {
		of, err := attempt.project()
		if err != nil {
			return nil, fmt.Errorf("read the project of %s: %w", attempt.Status.ID, err)
		}

		if of == project {
			kept = append(kept, attempt)
		}
	}

	return kept, nil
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

// isBase reports whether branch is one of the base branches bases. Other work builds on such a branch, so a fork replaces no commit on it. An empty base names none.
func isBase(branch string, bases ...string) bool {
	return slices.ContainsFunc(bases, func(base string) bool { return strings.EqualFold(base, branch) })
}

// bases are the base branches of the run: the one of its project, and the one of its item.
func (s *script) bases() []string { return []string{s.Project().BaseBranch, s.in.Base} }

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
// replaces a commit that a run of its item pushed and recorded, and no other, and replaces none on a base branch. Each try is one push that git checks against the remote: the plain push takes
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
// item pushed to the branch. A base branch takes the plain push only.
func (s *script) forkReplace(id, branch string, write func(string) error) error {
	refused := write("")
	if refused == nil {
		return nil
	}

	older, _, err := s.pushedTo(id, branch)

	switch {
	case err != nil:
		return fmt.Errorf("%w. Read the pushes of the item: %w", refused, err)
	case len(older) == 0:
		return refused
	case isBase(branch, s.bases()...):
		return fmt.Errorf("%w. Run %s is a fork, and %s is a base branch: a fork replaces no commit on it", refused, id, branch)
	default:
		return s.forkRetry(id, branch, refused, older, write)
	}
}

// forkRetry pushes with each of the leases after the refusal refused, and says how to free the branch when none passes.
func (s *script) forkRetry(id, branch string, refused error, leases []string, write func(string) error) error {
	if err := leasePush(leases, write); err != nil {
		return fmt.Errorf("%w. Run %s is a fork: it replaces a commit on branch %s only when a run of item %s pushed that commit. The push with a lease failed: %w. "+
			"If the branch holds a commit that you want, %s", refused, id, branch, s.in.Item, err, wayOn(branch, s.in.Item))
	}

	return nil
}

// pushedTo returns the heads that the runs of the item pushed to branch, as headsOn gives them for the run id.
func (s *script) pushedTo(id, branch string) (older, all []string, err error) {
	pushes, err := pushesOf(s.e.store(), s.in.Project, s.in.Item)
	older, all = headsOn(pushes, branch, id)

	return older, all, err
}

// wayOn says how the owner frees branch for the runs of item.
func wayOn(branch, item string) string {
	return fmt.Sprintf("first keep that commit on a branch with another name, then run git push <remote> --delete %s, then run beehest run %s", branch, item)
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
	pushes, err := pushesOf(c.store(), in.Project, in.Item)
	if err != nil || len(pushes) == 0 {
		return nil, err
	}

	ctx, cancel := c.give.limit(context.Background())
	defer cancel()

	heads, err := c.give.Trees.RemoteHeads(ctx, in.Project)
	if err != nil {
		return nil, err
	}

	return branchWarnings(in.Item, heads, pushes, c.give.baseOf(in.Project), in.Base), nil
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

// branchWarnings gives the lines of branchWarning for the branches of pushes, each branch once.
func branchWarnings(item, heads string, pushes []recordedPush, bases ...string) []string {
	var seen, lines []string

	for _, push := range pushes {
		if slices.Contains(seen, push.branch) {
			continue
		}

		seen = append(seen, push.branch)

		if line := branchWarning(item, heads, push.branch, pushes, bases); line != "" {
			lines = append(lines, line)
		}
	}

	return lines
}

// branchWarning gives the line for a branch whose tip in heads is a commit that no push of pushes left there, and for a base branch, since the new run
// replaces no commit there. It gives an empty line for any other branch.
func branchWarning(item, heads, branch string, pushes []recordedPush, bases []string) string {
	_, all := headsOn(pushes, branch, "")
	tip, found := branchTip(heads, branch)

	switch {
	case !found:
		return ""
	case isBase(branch, bases...):
		return fmt.Sprintf("branch %s is a base branch, and a fork replaces no commit on it: the new run can push it only when its own commits hold commit %s", branch, tip)
	case !slices.Contains(all, tip):
		return fmt.Sprintf("branch %s holds commit %s, which no run of item %s pushed, so the new run cannot push it unless its own commits hold that commit. "+
			"To let the new run push, %s", branch, tip, item, wayOn(branch, item))
	default:
		return ""
	}
}

// forkLease is the push of a fork for a step that names a lease. The lease of a fork names only a commit that a run of the item pushed to the branch,
// when a run before this one pushed to it at all, and then names none on a base branch.
func (s *script) forkLease(id, branch, expect string, write func(string) error) error {
	older, all, err := s.pushedTo(id, branch)

	switch {
	case err != nil:
		return err
	case len(older) == 0:
	case isBase(branch, s.bases()...):
		return fmt.Errorf("%w: run %s is a fork, and %s is a base branch, so the fork replaces no commit on it", errBadFork, id, branch)
	case !slices.Contains(all, expect):
		return fmt.Errorf("%w: run %s is a fork, and no run of item %s pushed commit %s to branch %s, so the fork does not replace it", errBadFork, id, s.in.Item, expect, branch)
	}

	return write(expect)
}
