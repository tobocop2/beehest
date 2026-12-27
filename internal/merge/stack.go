package merge

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/model"
)

// listLimit is the most pull requests one list asks for. The forge refuses a list that fills it, as it may be cut off.
const listLimit = 1000

// After the merge call, the read of the children is made at most settleReads times, settleWait apart, while a child is still on the merged branch.
const (
	settleReads = 3
	settleWait  = 2 * time.Second
)

// orphans reads the open children of the pull request before the merge and keeps the ones outside its native stack. The merge call then deletes the head branch,
// and the forge moves each kept child onto the base. A child in the same native stack is a note: the forge retargets it when its parent merges.
func (a *attempt) orphans() *refusal {
	if a.replayed() {
		return nil
	}

	kids, stop := a.children()
	a.kids = kids

	if stop == nil && len(kids) > 0 && a.lander == ownerLands {
		a.note(fmt.Sprintf("open pull requests on the branch of #%d: %s. After the merge, check that the forge moved each one onto %s, or retarget it.", a.req.PR, strings.Join(hashed(kids), " "), a.req.Base))
	}

	return stop
}

// hashed writes each pull request number as #N.
func hashed(numbers []int) []string {
	names := make([]string, len(numbers))

	for i, number := range numbers {
		names[i] = fmt.Sprintf("#%d", number)
	}

	return names
}

// children returns the children that the merge call must move. A read that fails refuses: an unreadable guard is not a passing one.
func (a *attempt) children() ([]int, *refusal) {
	branch := model.Deref(a.view.HeadRefName)
	if branch == "" {
		return nil, refuse(fmt.Sprintf("REFUSE: cannot read #%d's own branch name, so its children cannot be found", a.req.PR))
	}

	kids, others, err := a.openOn(branch)
	if err != nil {
		return nil, refuse("REFUSE: cannot read the open pull requests to check for stacked children").failedRead(err).detailed(err.Error())
	}

	if len(others) > 0 {
		a.say(fmt.Sprintf("note: open pull requests of other repositories on the branch of #%d: %s. The merge does not wait for them.", a.req.PR, strings.Join(hashed(others), " ")))
	}

	if len(kids) > 0 {
		return a.unstacked(kids)
	}

	return nil, nil
}

// openOn returns the numbers of the open pull requests whose base is the branch: the children, whose head is in this repository, and the ones of other repositories.
// An answer that does not say where a head is fails the read.
func (a *attempt) openOn(branch string) (kids, others []int, err error) {
	rows, err := a.forge.PRList(a.ctx, listLimit, "--state", "open", "--base", branch, "--json", "number,baseRefName,isCrossRepository")
	if err != nil {
		return nil, nil, err
	}

	for _, row := range onBranch(rows, branch) {
		here, err := row.HeadHere()
		if err != nil {
			return nil, nil, err
		}

		if here {
			kids = append(kids, row.Number)
		} else {
			others = append(others, row.Number)
		}
	}

	return kids, others, nil
}

// leftover stops when a child is still on the branch that the merge deleted. The merge already happened, so the stop leaves the lines of the merge in front of it.
// A run that merged and found no child before the merge reads nothing. A replay of a merged pull request has no list from before the merge, so it always reads:
// an earlier run may have stopped on a child, and the replay must not end Done while that child is still on the branch.
func (a *attempt) leftover() *refusal {
	if len(a.kids) == 0 && !a.replayed() {
		return nil
	}

	branch := model.Deref(a.view.HeadRefName)

	left, err := a.settled(branch)
	if err != nil {
		return stopped(fmt.Sprintf("cannot read the open pull requests after the merge of #%d, so the move of its children onto %s is not proven", a.req.PR, a.req.Base)).detailed(err.Error())
	}

	if len(left) == 0 {
		return nil
	}

	return stopped(
		fmt.Sprintf("%s still on the merged branch after the merge of #%d. The forge did not move them onto %s.", strings.Join(hashed(left), " "), a.req.PR, a.req.Base),
		indent+"Retarget each one onto "+a.req.Base+".",
	).detailed(indent + "merged branch: " + branch)
}

// settled reads the open pull requests on the merged branch. A forge may move the children a moment after the merge call returns, so a read that still finds some
// is repeated after a pause, at most settleReads reads in all. The last read is the answer.
func (a *attempt) settled(branch string) ([]int, error) {
	pause := a.req.Pause
	if pause == nil {
		pause = sleep
	}

	var left []int

	for read := 1; ; read++ {
		var err error

		if left, _, err = a.openOn(branch); err != nil || len(left) == 0 || read == settleReads {
			return left, err
		}

		if err = pause(a.ctx, settleWait); err != nil {
			return left, err
		}
	}
}

// sleep waits for d, or until the context ends.
func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return fmt.Errorf("wait for the forge to move the children: %w", ctx.Err())
	case <-timer.C:
		return nil
	}
}

// onBranch returns the rows whose base is the branch.
func onBranch(rows []model.PullRequest, branch string) []model.PullRequest {
	var found []model.PullRequest

	for _, row := range rows {
		if model.Deref(row.BaseRefName) == branch {
			found = append(found, row)
		}
	}

	return found
}

// unstacked returns the children that are not in the stack of the pull request itself, and notes the ones that are.
func (a *attempt) unstacked(kids []int) ([]int, *refusal) {
	mine, err := a.forge.StackID(a.ctx, a.req.PR)
	if err != nil {
		return nil, refuse(fmt.Sprintf("REFUSE: cannot read which stack #%d is in", a.req.PR)).failedRead(err)
	}

	var loose []int

	for _, kid := range kids {
		same, stop := a.sameStack(mine, kid)
		if stop != nil {
			return nil, stop
		}

		if !same {
			loose = append(loose, kid)
		}
	}

	return loose, nil
}

// sameStack tells whether a child is in the stack of the parent, and notes it when it is. A parent in no stack has no layer, so it asks nothing.
func (a *attempt) sameStack(mine string, kid int) (bool, *refusal) {
	if mine == "" {
		return false, nil
	}

	theirs, err := a.forge.StackID(a.ctx, kid)
	if err != nil {
		return false, refuse(fmt.Sprintf("REFUSE: cannot read which stack #%d is in", kid)).failedRead(err)
	}

	if theirs == mine {
		a.say(fmt.Sprintf("note: #%d is the next layer of stack %s; the forge retargets it when #%d merges", kid, mine, a.req.PR))
	}

	return theirs == mine, nil
}
