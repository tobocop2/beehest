package merge

import (
	"fmt"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

// checks refuses a head whose checks are not a pass. A skipped check is not a pass. Zero passes refuse unless the owner allowed it, or the owner lands: then they are a note.
func (a *attempt) checks() *refusal {
	rows, err := a.forge.PRChecks(a.ctx, a.req.PR)
	if err != nil {
		return transient(fmt.Sprintf("REFUSE: cannot read the checks for #%d", a.req.PR)).detailed(err.Error())
	}

	if a.req.LaneOfCIOnce {
		a.say("checks: the Actions checks do not count, because Actions runs once on the integration pull request.")
		rows = slices.DeleteFunc(rows, fromActions)
	}

	own, _ := model.SplitChecks(rows)
	a.saveLogs(own)

	return a.judged(rows)
}

// fromActions says whether a check is a job of a workflow. A commit status and the check of another app name no workflow.
func fromActions(check model.Check) bool { return check.Workflow != "" }

// judged says the outcome of the checks, or returns the refusal of the checks that are not a pass.
func (a *attempt) judged(rows []model.Check) *refusal {
	lines, stop := a.judge(rows)
	if stop != nil {
		stop.lines = append(stop.lines, fmt.Sprintf("       (above refers to #%d)", a.req.PR))

		return stop
	}

	a.say(lines...)

	return nil
}

// namesOf lists the name of each check.
func namesOf(checks []model.Check) []string {
	out := make([]string, len(checks))
	for i, check := range checks {
		out[i] = check.Name
	}

	return out
}

// checkOutcomes lists each check as its name and its bucket. With owned true it lists only the checks that the owner names: a context of the ruleset.
func checkOutcomes(checks []model.Check, owned bool) []string {
	var out []string

	for _, check := range checks {
		if !owned || slices.Contains(model.RequiredContexts(), check.Name) {
			out = append(out, check.Name+"="+string(check.Bucket))
		}
	}

	return out
}

// judge applies the rules of the checks. It returns the lines of a pass, or the refusal.
func (a *attempt) judge(rows []model.Check) ([]string, *refusal) {
	found := model.TallyChecks(rows, nil)
	// A lane of ci_once may have no other check: the merge posts the statuses of the gate and of the review after this read.
	none := found.Passed == 0 && !a.req.LaneOfCIOnce

	switch {
	case len(found.Failed) > 0:
		return nil, refuse(notGreen(found)).detailed("REFUSE: checks are not green: " + strings.Join(checkOutcomes(found.Failed, false), ","))
	case len(found.Pending) > 0:
		return nil, transient(fmt.Sprintf("REFUSE: checks still running: %d. Wait for them.", len(found.Pending))).detailed("checks running: " + strings.Join(namesOf(found.Pending), ","))
	case none && a.lander == ownerLands:
		a.note(fmt.Sprintf("no check passed on #%d (%d reported). CI did not run on this head.", a.req.PR, len(rows)))
	case none && !a.req.AllowNoChecks:
		return nil, refuse(
			fmt.Sprintf("REFUSE: no check passed (%d reported, 0 passed). CI did not run on this head.", len(rows)),
			"        If every workflow skipped for a legitimate reason, run the merge again with --allow-no-checks",
			"        and state that reason in the verdict.",
		)
	}

	return passSummary(found), nil
}

// notGreen is the line of a refusal for checks that are not green. It names the count and the checks that the owner names, and no other check.
func notGreen(found model.CheckTally) string {
	line := fmt.Sprintf("REFUSE: checks are not green: %d not passing", len(found.Failed))
	if owned := checkOutcomes(found.Failed, true); len(owned) > 0 {
		line += " (" + strings.Join(owned, ",") + ")"
	}

	return line
}

// passSummary says what was skipped, then how many of the checks passed.
func passSummary(found model.CheckTally) []string {
	var lines []string
	if len(found.Aside) > 0 {
		lines = append(lines, "checks: not counted, a run of another event than the pull request: "+strings.Join(asideNames(found.Aside), ","))
	}

	if len(found.Skipped) > 0 {
		lines = append(lines, "checks: skipped and not counted as a pass: "+strings.Join(namesOf(found.Skipped), ","))
	}

	return append(lines, fmt.Sprintf("checks: %d of %d passed", found.Passed, found.Total()))
}

// asideNames lists each check that is set aside as its name, its event and its bucket.
func asideNames(checks []model.Check) []string {
	out := make([]string, len(checks))
	for i, check := range checks {
		out[i] = check.Name + " (" + check.Event + ")=" + string(check.Bucket)
	}

	return out
}

// workflowScope refuses a change to a workflow file that the token cannot land. A project with credentials holds it for the owner and reads nothing,
// because its writer cannot change CI. A project with no credentials reads whether the token can change CI, only for such a change.
func (a *attempt) workflowScope() *refusal {
	path := a.ciPath()
	if path == "" {
		return nil
	}

	if a.req.Credentialed {
		return &refusal{stop: NoWorkflowScope, lines: []string{
			fmt.Sprintf("REFUSE: #%d changes a file in %s: the writer token cannot change CI, so the owner lands this change by hand.", a.req.PR, path),
		}}
	}

	answer, err := a.forge.CanWriteCI(a.ctx)
	if err != nil {
		return refuse("REFUSE: cannot read whether the token can change workflow files, so a workflow change cannot be merged").failedRead(err)
	}

	return a.ciRefusal(answer, path)
}

// ciRefusal is the refusal of a workflow change for the answer of the forge: none for yes, stop 3 with the fix for no, and a refusal for unknown.
// The fix line is the command of the request, and a request with none shows no line.
func (a *attempt) ciRefusal(answer model.CIWrite, path string) *refusal {
	switch answer {
	case model.CIWriteYes:
		return nil
	case model.CIWriteNo:
		lines := []string{fmt.Sprintf("REFUSE: #%d touches %s and the token has no workflow scope.", a.req.PR, path)}
		if a.req.CIFix != "" {
			lines = append(lines, "        Run: "+a.req.CIFix)
		}

		return &refusal{stop: NoWorkflowScope, lines: lines}
	case model.CIWriteUnknown:
	}

	return refuse(fmt.Sprintf("REFUSE: #%d changes a file in %s, and the forge cannot tell whether the token can change workflow files.", a.req.PR, path))
}

// wholeFileList is the guard before the scope guard. It refuses a list of changed files that is absent or shorter than the forge's count, because a workflow file could hide in the rest.
func (a *attempt) wholeFileList() *refusal {
	if a.view.Files == nil {
		return refuse(fmt.Sprintf("REFUSE: the changed files cannot be read for #%d, so a workflow change cannot be ruled out.", a.req.PR))
	}

	if a.files > len(a.view.Files) {
		return refuse(fmt.Sprintf("REFUSE: the list of changed files is incomplete for #%d (%d read, %d in the forge), so a workflow change cannot be ruled out.",
			a.req.PR, len(a.view.Files), a.files))
	}

	return nil
}

// ciPath returns the first CI path of the request that a changed file is in, or empty when no changed file is. A path that ends in a slash is a folder,
// and any other path is one file.
func (a *attempt) ciPath() string {
	for _, file := range a.view.Files {
		for _, path := range a.req.CIPaths {
			if file.Path == path || strings.HasSuffix(path, "/") && strings.HasPrefix(file.Path, path) {
				return path
			}
		}
	}

	return ""
}

// reviews refuses a standing change request and an unresolved thread. An approval or a dismissal lifts a request; a comment does not.
func (a *attempt) reviews() *refusal {
	if stop := a.requests(); stop != nil {
		return stop
	}

	open, err := a.forge.UnresolvedThreads(a.ctx, a.req.PR)
	if err != nil {
		return refuse(fmt.Sprintf("REFUSE: the review threads of #%d could not all be read, so an unresolved one cannot be ruled out.", a.req.PR)).failedRead(err).detailed(err.Error())
	}

	return a.unresolved(open)
}

// unresolved is the refusal for open threads, or nil for none. It names each thread by line and link, and the path and the author go to the detail.
func (a *attempt) unresolved(open []model.ReviewThread) *refusal {
	if len(open) == 0 {
		return nil
	}

	stop := refuse(fmt.Sprintf("REFUSE: unresolved review threads on #%d (address each, then resolve the thread):", a.req.PR))

	for _, thread := range open {
		stop.lines = append(stop.lines, thread.Locator())
		stop.detailed(thread.Where())
	}

	return stop
}

// reviewed refuses a pull request whose approvals all name a commit other than the head that merges. The forge records the commit that each review saw.
// A pull request with no approval is not judged here: the own-work rule and the change-request guard own that case.
func (a *attempt) reviewed() *refusal {
	all, err := a.forge.Reviews(a.ctx, a.req.PR)
	if err != nil {
		return refuse(fmt.Sprintf("REFUSE: the reviews of #%d could not be read, so the commit that was approved cannot be checked.", a.req.PR)).failedRead(err).detailed(err.Error())
	}

	seen, onHead := approvedCommits(all, a.req.Gated)
	if onHead || len(seen) == 0 {
		return nil
	}

	return refuse(fmt.Sprintf("REFUSE: #%d was approved %s, and the head that merges is %s. Get the head reviewed.", a.req.PR, strings.Join(seen, ", "), a.req.Gated))
}

// approvedCommits lists the commit of each approving review, and says whether one of them is the head.
func approvedCommits(all []model.Review, head string) (seen []string, onHead bool) {
	for _, review := range all {
		if review.State != model.ReviewApproved {
			continue
		}

		if review.CommitID == head {
			onHead = true
		}

		seen = append(seen, review.CommitID)
	}

	return seen, onHead
}

func (a *attempt) requests() *refusal {
	standing, err := a.forge.OpenChangeRequests(a.ctx, a.req.PR)
	if err != nil {
		return refuse(fmt.Sprintf("REFUSE: the reviews of #%d could not be read, so a standing change request cannot be ruled out.", a.req.PR)).failedRead(err).detailed(err.Error())
	}

	if len(standing) == 0 {
		return nil
	}

	return refuse(fmt.Sprintf("REFUSE: changes requested and still standing (an approval or a dismissal lifts one, a comment does not): %d. Fix what the review asks for, or get the review dismissed.",
		len(standing))).detailed("change requests: " + model.JoinChangeRequests(standing))
}
