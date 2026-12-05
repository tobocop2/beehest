package merge

import (
	"fmt"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

// listLimit is the most pull requests one list asks for. The forge refuses a list that fills it, as it may be cut off.
const listLimit = 1000

// orphans reads the open children of the pull request before the merge and keeps the ones outside its native stack. The merge call then deletes the head branch,
// and the forge moves each kept child onto the base. A child in the same native stack is a note: the forge retargets it when its parent merges.
func (a *attempt) orphans() *refusal {
	if a.replayed() {
		return nil
	}

	kids, stop := a.children()
	a.kids = kids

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

	kids, err := a.openOn(branch)
	if err != nil {
		return nil, refuse("REFUSE: cannot read the open pull requests to check for stacked children").detailed(err.Error())
	}

	if len(kids) > 0 {
		return a.unstacked(kids)
	}

	return nil, nil
}

// openOn returns the numbers of the open pull requests whose base is the branch.
func (a *attempt) openOn(branch string) ([]int, error) {
	rows, err := a.forge.PRList(a.ctx, listLimit, "--state", "open", "--base", branch, "--json", "number,baseRefName")
	if err != nil {
		return nil, err
	}

	return onBranch(rows, branch), nil
}

// leftover stops when a child is still on the branch that the merge deleted. The merge already happened, so the stop leaves the lines of the merge in front of it.
// A run that found no child before the merge reads nothing.
func (a *attempt) leftover() *refusal {
	if len(a.kids) == 0 {
		return nil
	}

	branch := model.Deref(a.view.HeadRefName)

	left, err := a.openOn(branch)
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

// onBranch returns the numbers of the rows whose base is the branch.
func onBranch(rows []model.PullRequest, branch string) []int {
	var kids []int

	for _, row := range rows {
		if model.Deref(row.BaseRefName) == branch {
			kids = append(kids, row.Number)
		}
	}

	return kids
}

// unstacked returns the children that are not in the stack of the pull request itself, and notes the ones that are.
func (a *attempt) unstacked(kids []int) ([]int, *refusal) {
	mine, err := a.forge.StackID(a.ctx, a.req.PR)
	if err != nil {
		return nil, refuse(fmt.Sprintf("REFUSE: cannot read which stack #%d is in", a.req.PR))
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
		return false, refuse(fmt.Sprintf("REFUSE: cannot read which stack #%d is in", kid))
	}

	if theirs == mine {
		a.say(fmt.Sprintf("note: #%d is the next layer of stack %s; the forge retargets it when #%d merges", kid, mine, a.req.PR))
	}

	return theirs == mine, nil
}
