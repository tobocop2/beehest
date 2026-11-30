package forgejo

import (
	"context"
	"net/url"
	"regexp"
	"slices"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// maxStatusDescription is the longest description of a commit status that this adapter sends.
const maxStatusDescription = 140

// commitID matches a full commit id: 40 lower-case hexadecimal digits.
var commitID = regexp.MustCompile(`^[0-9a-f]{40}$`)

// statusBody is the body of the call that posts a commit status.
type statusBody struct {
	State       string `json:"state"`
	Context     string `json:"context"`
	Description string `json:"description,omitempty"`
}

// PostStatus sets a commit status on the commit that status.SHA names. The commit id must be the full 40 characters, and the context, a known state
// and a description of at most 140 characters are checked before any call.
// https://codeberg.org/swagger.v1.json, operation repoCreateStatus
func (f *Forge) PostStatus(ctx context.Context, status model.CommitStatus) error {
	if err := checkStatus(status); err != nil {
		return err
	}

	body := statusBody{State: string(status.State), Context: status.Context, Description: status.Description}

	if _, err := f.call(ctx, methodPost, f.repoPath("statuses/"+status.SHA), nil, body); err != nil {
		return forge.Refusal("cannot post the status "+status.Context+" on commit "+status.SHA, err)
	}

	return nil
}

// statusAnswer is one status of a commit, as the statuses list of the instance gives it.
type statusAnswer struct {
	Status      model.StatusState `json:"status"`
	Context     string            `json:"context"`
	Description string            `json:"description"`
	Creator     struct {
		Login string `json:"login"`
	} `json:"creator"`
}

// ReadStatuses returns the statuses with the context that the commit sha has, newest first, each with the login of the account that posted it.
// The commit id must be the full 40 characters, which is checked before any call. The call asks for the most recently updated first.
// https://codeberg.org/swagger.v1.json, operation repoListStatusesByRef
func (f *Forge) ReadStatuses(ctx context.Context, sha, statusContext string) ([]model.PostedStatus, error) {
	if !commitID.MatchString(sha) {
		return nil, forge.Refuse("cannot read the status %q without the full commit id", statusContext)
	}

	query := url.Values{"sort": {"recentupdate"}}

	rows, err := getPages[statusAnswer](ctx, f, f.repoPath("commits/"+sha+"/statuses"), query, "the status "+statusContext+" on commit "+sha)
	if err != nil {
		return nil, err
	}

	return postedOf(rows, sha, statusContext), nil
}

// postedOf keeps the statuses with the context, in the order of the rows, each with the login of its creator.
func postedOf(rows []statusAnswer, sha, statusContext string) []model.PostedStatus {
	found := []model.PostedStatus{}

	for _, row := range rows {
		if row.Context == statusContext {
			found = append(found, model.PostedStatus{
				CommitStatus: model.CommitStatus{SHA: sha, Context: row.Context, State: row.Status, Description: row.Description}, Creator: row.Creator.Login,
			})
		}
	}

	return found
}

// checkStatus refuses a status that the instance would refuse, or that would stand for no commit.
func checkStatus(status model.CommitStatus) error {
	switch {
	case !commitID.MatchString(status.SHA):
		return forge.Refuse("cannot post the status %q without the full commit id", status.Context)
	case status.Context == "":
		return forge.Refuse("cannot post a status with no context on commit %s", status.SHA)
	case !slices.Contains([]model.StatusState{model.StatusSuccess, model.StatusFailure, model.StatusPending, model.StatusError}, status.State):
		return forge.Refuse("cannot post the status %q on commit %s: %q is not a state of a status", status.Context, status.SHA, status.State)
	case len(status.Description) > maxStatusDescription:
		return forge.Refuse("cannot post the status %q on commit %s: the description is longer than %d characters", status.Context, status.SHA, maxStatusDescription)
	}

	return nil
}

// branchAnswer is the branch read. EffectiveRule is the name of the protection rule that applies to the branch.
type branchAnswer struct {
	Protected     bool   `json:"protected"`
	EffectiveRule string `json:"effective_branch_protection_name"`
	Commit        struct {
		ID string `json:"id"`
	} `json:"commit"`
}

// ruleAnswer is the protection rule read. A pull request is required when a push is not allowed.
type ruleAnswer struct {
	RuleName          string   `json:"rule_name"`
	EnablePush        bool     `json:"enable_push"`
	EnableStatusCheck bool     `json:"enable_status_check"`
	Contexts          []string `json:"status_check_contexts"`
	Approvals         int      `json:"required_approvals"`
	DismissStale      bool     `json:"dismiss_stale_approvals"`
}

// Protection reads the rule that applies to a branch: whether a pull request is required, the contexts of the required statuses, the approval count and whether
// a push dismisses stale approvals. The instance has no rule for resolved threads, so ThreadResolution is always false.
// A context is returned as the rule writes it, so a pattern is not expanded. A branch with no rule has an empty protection.
// https://codeberg.org/swagger.v1.json, operations repoGetBranch and repoGetBranchProtection
func (f *Forge) Protection(ctx context.Context, branch string) (model.Protection, error) {
	var found branchAnswer
	if err := getJSON(ctx, f, f.repoPath("branches/"+escapePath(branch)), nil, "the branch "+branch, &found); err != nil {
		return model.Protection{}, err
	}

	if !found.Protected {
		return model.Protection{RequiredStatuses: []string{}}, nil
	}

	rule, err := f.ruleOf(ctx, branch, found.EffectiveRule)
	if err != nil {
		return model.Protection{}, err
	}

	protection := model.Protection{PullRequest: !rule.EnablePush, RequiredStatuses: []string{}, Approvals: rule.Approvals, DismissStale: rule.DismissStale}
	if rule.EnableStatusCheck {
		protection.RequiredStatuses = append(protection.RequiredStatuses, rule.Contexts...)
	}

	return protection, nil
}

// ruleOf reads the protection rule with the name that the branch answer gave.
func (f *Forge) ruleOf(ctx context.Context, branch, name string) (ruleAnswer, error) {
	var rule ruleAnswer

	if name == "" {
		return rule, forge.Refuse("cannot read the rule of the branch %s: the answer names no rule. The instance names the rule of a branch only to an account with admin rights on the repository", branch)
	}

	// The rule is found in the list by its name. The name is a pattern that may hold a slash, which no path of the instance takes.
	rules, err := getPages[ruleAnswer](ctx, f, f.repoPath("branch_protections"), nil, "the rule of the branch "+branch)
	if err != nil {
		return rule, err
	}

	for _, listed := range rules {
		if listed.RuleName == name {
			return listed, nil
		}
	}

	return rule, forge.Refuse("cannot read the rule of the branch %s: the instance lists no rule named %q", branch, name)
}
