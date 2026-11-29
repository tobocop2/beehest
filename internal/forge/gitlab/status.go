package gitlab

import (
	"context"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	statusChecksReason = "external status checks need GitLab Ultimate"
	checkPassed        = "passed"
	checkFailed        = "failed"
	checkPending       = "pending"
	noOne              = 0
)

// statusCheck is an external status check of a project, with the protected branches it applies to. No branch means every branch.
type statusCheck struct {
	ID                int    `json:"id"`
	Name              string `json:"name"`
	ProtectedBranches []struct {
		Name string `json:"name"`
	} `json:"protected_branches"`
}

// mergeRequestCheck is the state of one external status check on one merge request.
type mergeRequestCheck struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// Probe asks the instance whether an ability that depends on its plan works: the statuses and the alerts need GitLab Ultimate. Any other ability needs no probe.
func (f *Forge) Probe(ctx context.Context, a forge.Ability) error {
	if a == forge.AbilityStatuses {
		return f.probeStatuses(ctx)
	}

	if a == forge.AbilityAlerts {
		return f.probeAlerts(ctx)
	}

	return nil
}

// probeStatuses reads the external status checks. A route that GitLab lacks or a token that GitLab refuses is a plan without the ability.
// The project is read first, because a missing project answers the same 404.
func (f *Forge) probeStatuses(ctx context.Context) error {
	if _, err := f.getProject(ctx); err != nil {
		return refuse(err, "cannot read the project %s", f.repo)
	}

	_, err := f.do(ctx, call{path: f.projectPath("/external_status_checks")})
	if isStatus(err, httpGone) || isStatus(err, httpForbidden) {
		return forge.NoCapability(forge.AbilityStatuses, statusChecksReason)
	}

	if err != nil {
		return refuse(err, "cannot read the external status checks of %s", f.repo)
	}

	return nil
}

// checkWord maps the state of a commit status to the state of an external status check.
func checkWord(state model.StatusState) string {
	switch state {
	case model.StatusSuccess:
		return checkPassed
	case model.StatusFailure, model.StatusError:
		return checkFailed
	case model.StatusPending:
		return checkPending
	}

	return ""
}

// PostStatus answers the external status check that carries the context, on each open merge request whose head is the commit. The description is dropped: a response has none.
// It never sets a plain status of a commit, because that could not be required for a merge.
func (f *Forge) PostStatus(ctx context.Context, status model.CommitStatus) error {
	word := checkWord(status.State)
	if !commitID.MatchString(status.SHA) || status.Context == "" || word == "" {
		return forge.Refuse("cannot post the status %q on commit %q: it needs the full commit id, a context and a state", status.Context, status.SHA)
	}

	pulls, err := f.openAt(ctx, status.SHA)
	if err != nil {
		return err
	}

	for _, pull := range pulls {
		if err := f.answerCheck(ctx, pull, status, word); err != nil {
			return err
		}
	}

	return nil
}

// openAt returns the open merge requests whose head is the commit. None is a refusal, because the check belongs to a merge request.
func (f *Forge) openAt(ctx context.Context, sha string) ([]int, error) {
	rows, err := readAll[mergeRequest](ctx, f, f.projectPath("/repository/commits/"+sha+"/merge_requests?state=opened"))
	if err != nil {
		return nil, refuse(err, "cannot read the merge requests of commit %s", sha)
	}

	var numbers []int

	for _, row := range rows {
		if row.SHA == sha {
			numbers = append(numbers, row.IID)
		}
	}

	if len(numbers) == 0 {
		return nil, forge.Refuse("commit %s is the head of no open pull request, so no status check can answer for it.", sha)
	}

	return numbers, nil
}

// answerCheck posts the answer of the check named by the context on one merge request.
func (f *Forge) answerCheck(ctx context.Context, pr int, status model.CommitStatus, word string) error {
	checks, err := readAll[mergeRequestCheck](ctx, f, f.mergeRequestPath(pr, "/status_checks"))
	if err != nil {
		return refuse(err, "cannot read the status checks of pull request %d", pr)
	}

	for _, one := range checks {
		if one.Name != status.Context {
			continue
		}

		fields := []string{"sha=" + status.SHA, "external_status_check_id=" + strconv.Itoa(one.ID), "status=" + word}
		if err := f.send(ctx, methodPost, f.mergeRequestPath(pr, "/status_check_responses"), fields...); err != nil {
			return refuse(err, "cannot post the status %s on pull request %d", status.Context, pr)
		}

		return nil
	}

	return forge.Refuse("pull request %d has no status check named %s. Create it in the project settings, as an external status check.", pr, status.Context)
}

// protectedRule is a protected branch rule. The name can hold the wildcard *.
type protectedRule struct {
	Name       string        `json:"name"`
	PushAccess []accessLevel `json:"push_access_levels"`
}

// matches is true when the rule name is the branch, or holds a * that stands for any run of characters.
func matches(rule, branch string) bool {
	pattern := "^" + strings.ReplaceAll(regexp.QuoteMeta(rule), `\*`, ".*") + "$"

	return regexp.MustCompile(pattern).MatchString(branch)
}

// Protection reads what a merge into the branch requires. A branch that is not protected has an empty protection.
// The checks are required only where the project makes a merge wait for them: with the setting off they would only advise, so the list is empty.
func (f *Forge) Protection(ctx context.Context, name string) (model.Protection, error) {
	none := model.Protection{RequiredStatuses: []string{}}

	protected, err := f.isProtected(ctx, name)
	if err != nil || !protected {
		return none, err
	}

	rules, err := readAll[protectedRule](ctx, f, f.projectPath("/protected_branches"))
	if err != nil {
		return none, refuse(err, "cannot read the protection of the branch %s", name)
	}

	required, err := f.requiredChecks(ctx, name)
	if err != nil {
		return none, err
	}

	return model.Protection{PullRequest: needsPull(rules, name), RequiredStatuses: required}, nil
}

// isProtected reads whether a rule protects the branch.
func (f *Forge) isProtected(ctx context.Context, name string) (bool, error) {
	info, err := read[protectedFlag](ctx, f, f.projectPath("/repository/branches/"+url.PathEscape(name)))
	if err != nil {
		return false, refuse(err, "cannot read the protection of the branch %s", name)
	}

	return info.Protected, nil
}

// protectedFlag is the part of the branch read that tells whether a rule protects it.
type protectedFlag struct {
	Protected bool `json:"protected"`
}

// needsPull is true when a rule that matches the branch lets no account push: only a merge request changes it.
func needsPull(rules []protectedRule, name string) bool {
	for _, rule := range rules {
		if matches(rule.Name, name) && onlyNoOne(rule.PushAccess) {
			return true
		}
	}

	return false
}

func onlyNoOne(levels []accessLevel) bool {
	for _, level := range levels {
		if level.AccessLevel != noOne {
			return false
		}
	}

	return len(levels) > 0
}

// requiredChecks lists the names of the external status checks that apply to the branch, once the project makes a merge wait for them.
// The project setting only_allow_merge_if_all_status_checks_passed says so. With it off the checks only advise, so the list is empty.
func (f *Forge) requiredChecks(ctx context.Context, name string) ([]string, error) {
	answer, err := f.getProject(ctx)
	if err != nil {
		return nil, refuse(err, "cannot read the project %s", f.repo)
	}

	if !answer.StatusesNeeded {
		return []string{}, nil
	}

	checks, err := readAll[statusCheck](ctx, f, f.projectPath("/external_status_checks"))
	if err != nil {
		return nil, refuse(err, "cannot read the external status checks of %s", f.repo)
	}

	return namesFor(checks, name), nil
}

// namesFor lists the names of the checks that apply to the branch.
func namesFor(checks []statusCheck, name string) []string {
	names := []string{}

	for _, one := range checks {
		if one.appliesTo(name) {
			names = append(names, one.Name)
		}
	}

	return names
}

// appliesTo is true when the check has no branch list, or a branch of the list matches.
func (c statusCheck) appliesTo(name string) bool {
	if len(c.ProtectedBranches) == 0 {
		return true
	}

	for _, one := range c.ProtectedBranches {
		if matches(one.Name, name) {
			return true
		}
	}

	return false
}
