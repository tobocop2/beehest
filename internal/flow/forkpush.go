package flow

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/workflow"
)

// recordedPush is one finished push step of a run of an item: the branch that it pushed to, the head that it left there, and the commits that the run made.
// A push that an older build recorded has no such commits.
type recordedPush struct {
	run, branch, head string
	made              []string
}

// pushesOf lists the pushes that the runs of the item of project recorded, the newest attempt and its newest push first. Two projects can each have an item
// with the same id, and their runs share the numbers, so a run of another project is left out. A head that is not a full commit id is left out: it is a name, which can be another commit now.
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
		done := recordedResult(record)
		branch, head := textOf(done.Outputs[branchKeyword]), textOf(done.Outputs[headKeyword])

		if isPushStep(record.StepName) && branch != "" && workflow.FullCommitID(headKeyword, head) == nil {
			pushes = append(pushes, recordedPush{run: run, branch: branch, head: head, made: done.Made})
		}
	}

	return pushes
}

// pushedBefore reports whether a run other than the run id pushed to branch. A remote on a case-insensitive disk holds two names that differ only by case as
// one branch, so the names compare without case.
func pushedBefore(pushes []recordedPush, branch, id string) bool {
	return slices.ContainsFunc(pushes, func(push recordedPush) bool { return push.run != id && strings.EqualFold(push.branch, branch) })
}

// strangerIn returns the first of commits that no push of pushes records as made by its run, or "" when each one is recorded.
func strangerIn(commits []string, pushes []recordedPush) string {
	for _, commit := range commits {
		if !slices.ContainsFunc(pushes, func(push recordedPush) bool { return slices.Contains(push.made, commit) }) {
			return commit
		}
	}

	return ""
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

// headPush is one call of push: the run, the branch, the lease of the step, what the push changes on the remote, and the pushes that the runs of the item recorded.
type headPush struct {
	run, branch, expect string
	change              model.PushChange
	pushes              []recordedPush
	write               func(lease string) error
}

// pushHead is the write of a push step. It returns the commits of head that the run made, for the record of the step.
//
// A run that beehest fork made builds other commits than the runs before it, so git refuses its plain push to a branch that one of them pushed. Such a run
// replaces the tip of the branch only when a run of its item made each commit that the branch loses, and never on a base branch. The push then has a lease on
// the tip that was compared, so git refuses it when another commit reached the branch after that.
func (s *script) pushHead(ctx context.Context, branch, head, expect string) ([]string, error) {
	p := headPush{run: workflowID(s.ctx), branch: branch, expect: expect}
	p.write = func(lease string) error { return s.writes().Push(ctx, s.in.Project, s.in.Item, branch, head, lease) }

	isFork, err := madeByFork(s.e.store(), p.run)
	if err != nil {
		return nil, err
	}

	ask := model.PushAsk{Branch: branch, Head: head, Expect: expect, Bases: s.bases()}
	if p.change, err = s.e.deps.Forge.PushChange(ctx, s.in.Project, s.in.Item, ask); err != nil {
		return nil, err
	}

	if p.pushes, err = s.pushesFor(isFork, p.change); err != nil {
		return nil, err
	}

	return p.recorded(), s.replace(isFork, p)
}

// pushesFor reads the pushes of the item for a push that needs them: one of a fork, and one that takes a commit from the branch.
func (s *script) pushesFor(isFork bool, change model.PushChange) ([]recordedPush, error) {
	if !isFork && len(change.Lost) == 0 {
		return nil, nil
	}

	return pushesOf(s.e.store(), s.in.Project, s.in.Item)
}

// recorded returns the commits that the record of the push names as made by the run. A push that takes away a commit that no run made names none: its own commits
// can hold that work in another form, as after a rebase or a squash, and a fork must not replace them.
func (p headPush) recorded() []string {
	if strangerIn(p.change.Lost, p.pushes) != "" {
		return nil
	}

	return p.change.Made
}

// replace writes the push. A run that is no fork pushes with the lease of its step.
func (s *script) replace(isFork bool, p headPush) error {
	switch {
	case !isFork:
		return p.write(p.expect)
	case p.expect != "":
		return s.forkLease(p)
	default:
		return s.forkReplace(p)
	}
}

// forkReplace is the push of a fork for a step that names no lease: a plain push, and after a refusal a push with a lease on the tip that the branch had.
// A base branch takes the plain push only.
func (s *script) forkReplace(p headPush) error {
	refused := p.write("")
	if refused == nil || !pushedBefore(p.pushes, p.branch, p.run) || p.change.Old == "" {
		return refused
	}

	if isBase(p.branch, s.bases()...) {
		return fmt.Errorf("%w. Run %s is a fork, and %s is a base branch: a fork replaces no commit on it", refused, p.run, p.branch)
	}

	if stranger := strangerIn(p.change.Lost, p.pushes); stranger != "" {
		return fmt.Errorf("%w. %s", refused, s.keeps(p, stranger))
	}

	if err := p.write(p.change.Old); err != nil {
		return fmt.Errorf("%w. Run %s is a fork, and its push with a lease on commit %s failed: %w. If the branch holds a commit that you want, %s",
			refused, p.run, p.change.Old, err, wayOnAfterFailure(p.run, p.branch, s.in.Item, s.in.Project))
	}

	return nil
}

// keeps says why the fork leaves the branch as it is, and how to free the branch.
func (s *script) keeps(p headPush, stranger string) string {
	return fmt.Sprintf("Run %s is a fork: it replaces a commit on branch %s only when a run of item %s is recorded as the maker of that commit, and none is for commit %s. To let the run push, %s",
		p.run, p.branch, s.in.Item, stranger, wayOnAfterFailure(p.run, p.branch, s.in.Item, s.in.Project))
}

// warnOfBranches tells req.Warn, before the fork makes a run, which branches that a run of the item pushed now have a tip that no run of it is recorded to have made:
// the new run cannot push such a branch unless its own commits hold that commit. It runs outside probe.lock, since it reads the remote. A request that cannot
// fork says nothing here: the fork itself refuses it.
func (c *Client) warnOfBranches(req ForkRequest) {
	if req.Warn == nil || c.give.Trees == nil {
		return
	}

	in, ok := c.pushingInput(req)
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

	return branchWarnings(in, heads, pushes, c.give.baseOf(in.Project), in.Base), nil
}

// pushingInput is the input of the source run of req. ok is false for a request that the fork refuses and for a run of a project with no repository.
func (c *Client) pushingInput(req ForkRequest) (in ItemInput, ok bool) {
	in, _, err := c.forkSource(req.Run)
	if err != nil {
		return in, false
	}

	records, err := c.records(req.Run)
	if err != nil {
		return in, false
	}

	_, err = forkStart(c.registry.Names(), records, req)

	return in, err == nil && (c.give.Repository == nil || c.give.Repository(in.Project))
}

// branchWarnings gives the lines of branchWarning for the branches of pushes, each branch once.
func branchWarnings(in ItemInput, heads string, pushes []recordedPush, bases ...string) []string {
	var seen, lines []string

	for _, push := range pushes {
		if slices.Contains(seen, push.branch) {
			continue
		}

		seen = append(seen, push.branch)

		if line := branchWarning(in, heads, push.branch, pushes, bases); line != "" {
			lines = append(lines, line)
		}
	}

	return lines
}

// branchWarning gives the line for a branch whose tip in heads is a commit that no push of pushes records as made by its run, and for a base branch, since the
// new run replaces no commit there. It gives an empty line for any other branch.
func branchWarning(in ItemInput, heads, branch string, pushes []recordedPush, bases []string) string {
	tip, found := branchTip(heads, branch)

	switch {
	case !found:
		return ""
	case isBase(branch, bases...):
		return fmt.Sprintf("branch %s is a base branch, and a fork replaces no commit on it: the new run can push it only when its own commits hold commit %s", branch, tip)
	case strangerIn([]string{tip}, pushes) != "":
		return fmt.Sprintf("branch %s holds commit %s, and no run of item %s is recorded as its maker, so the new run cannot push the branch unless its own commits hold that commit. "+
			"To let the new run push, %s", branch, tip, in.Item, wayOn(branch, in.Item, in.Project))
	default:
		return ""
	}
}

// forkLease is the push of a fork for a step that names a lease. When a run before this one pushed to the branch, the push takes away only commits that a run
// of the item made, and none on a base branch. A branch that no run of the item pushed takes the lease of the step, as in a run that is no fork.
func (s *script) forkLease(p headPush) error {
	stranger := strangerIn(p.change.Lost, p.pushes)

	switch {
	case !pushedBefore(p.pushes, p.branch, p.run):
	case isBase(p.branch, s.bases()...):
		return fmt.Errorf("%w: run %s is a fork, and %s is a base branch, so the fork replaces no commit on it", errBadFork, p.run, p.branch)
	case stranger != "":
		return fmt.Errorf("%w. %s", errBadFork, s.keeps(p, stranger))
	}

	return p.write(p.expect)
}
