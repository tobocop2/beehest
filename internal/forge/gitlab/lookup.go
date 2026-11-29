package gitlab

import (
	"context"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/closing"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// accessLevel is a role of an account in a project or a group.
type accessLevel struct {
	AccessLevel int `json:"access_level"`
}

// permissions are the roles of the token account in a project.
type permissions struct {
	Project *accessLevel `json:"project_access"`
	Group   *accessLevel `json:"group_access"`
}

// project is the project read. The status check setting is true only where GitLab serves it.
type project struct {
	DefaultBranch  string      `json:"default_branch"`
	CIConfigPath   string      `json:"ci_config_path"`
	Permissions    permissions `json:"permissions"`
	StatusesNeeded bool        `json:"only_allow_merge_if_all_status_checks_passed"`
}

func (f *Forge) getProject(ctx context.Context) (project, error) {
	got, err := read[project](ctx, f, f.projectPath(""))
	if err != nil {
		return project{}, err
	}

	return *got, nil
}

// DefaultBranch returns the name of the default branch of the project. A project that names none is a refusal.
func (f *Forge) DefaultBranch(ctx context.Context) (string, error) {
	answer, err := f.getProject(ctx)
	if err != nil {
		return "", refuse(err, "cannot read the default branch of %s", f.repo)
	}

	if answer.DefaultBranch == "" {
		return "", forge.Refuse("cannot read the default branch: %s names none", f.repo)
	}

	return answer.DefaultBranch, nil
}

// branch is the answer of the branch read.
type branch struct {
	Commit struct {
		ID string `json:"id"`
	} `json:"commit"`
}

// BranchRef returns the tip of a branch. A branch that does not exist is found false with no error; any other failed read is an error.
func (f *Forge) BranchRef(ctx context.Context, name string) (sha string, found bool, err error) {
	answer, err := read[branch](ctx, f, f.projectPath("/repository/branches/"+url.PathEscape(name)))
	if isStatus(err, httpGone) {
		if _, projectErr := f.getProject(ctx); projectErr == nil {
			return "", false, nil
		}
	}

	if err != nil {
		return "", false, refuse(err, "cannot read the branch %s", name)
	}

	if answer.Commit.ID == "" {
		return "", false, forge.Refuse("cannot read the branch %s: the answer holds no commit", name)
	}

	return answer.Commit.ID, true, nil
}

// Title returns the title of a merge request.
func (f *Forge) Title(ctx context.Context, number int) (string, error) {
	mr, err := f.getMergeRequest(ctx, number)
	if err != nil {
		return "", refuse(err, "cannot read the title of #%d", number)
	}

	return mr.Title, nil
}

// Search returns the numbers of the open merge requests or issues that involve a user and changed since a date. It reads every page, so no answer is cut off.
func (f *Forge) Search(ctx context.Context, req model.SearchRequest) ([]int, error) {
	kind := "/merge_requests"
	if req.Kind == model.SearchIssues {
		kind = "/issues"
	}

	query := url.Values{queryScope: {stateAll}, queryState: {stateOpened}, "updated_after": {req.Since}}

	rows, err := readAll[mergeRequest](ctx, f, f.projectPath(kind+"?"+query.Encode()))
	if err != nil {
		return nil, refuse(err, "cannot search %s", req.Kind)
	}

	return involving(rows, req.Involves), nil
}

// involving returns the numbers of the items that involve the account.
func involving(rows []mergeRequest, account string) []int {
	numbers := []int{}

	for _, row := range rows {
		if row.involves(account) {
			numbers = append(numbers, row.IID)
		}
	}

	return numbers
}

// involves is true when the account wrote the item, holds it or was asked to review it.
func (m mergeRequest) involves(account string) bool {
	named := func(one user) bool { return one.Username == account }

	return named(m.Author) || slices.ContainsFunc(m.Assignees, named) || slices.ContainsFunc(m.Reviewers, named)
}

// PullCounts returns the count of the commits and of the changed files of a merge request. A count of files that is not a number, such as 1000+, is an error.
func (f *Forge) PullCounts(ctx context.Context, pr int) (commits, files int, err error) {
	mr, err := f.getMergeRequest(ctx, pr)
	if err != nil {
		return 0, 0, refuse(err, "cannot read the counts of pull request %d", pr)
	}

	files, err = strconv.Atoi(mr.ChangesCount)
	if err != nil {
		return 0, 0, forge.Refuse("cannot read the counts of pull request %d: the count of files is %q, not a number", pr, mr.ChangesCount)
	}

	rows, err := f.commitRows(ctx, pr)
	if err != nil {
		return 0, 0, err
	}

	return len(rows), files, nil
}

// Committers returns the committer of each commit of a merge request, in the order of the commits. GitLab names the email only.
func (f *Forge) Committers(ctx context.Context, pr int) ([]model.Committer, error) {
	rows, err := f.commitRows(ctx, pr)
	if err != nil {
		return nil, err
	}

	committers := make([]model.Committer, len(rows))
	for i, row := range rows {
		committers[i] = model.Committer{Email: row.CommitterEmail}
	}

	return committers, nil
}

// trailingNumber finds the number that ends a link, such as the id of a job.
var trailingNumber = regexp.MustCompile(`/(\d+)/?$`)

// jobPath is the path of the job that a check link names.
func (f *Forge) jobPath(link, tail string) (string, error) {
	found := trailingNumber.FindStringSubmatch(link)
	if found == nil {
		return "", forge.Refuse("the check link %q names no job", link)
	}

	return f.projectPath("/jobs/" + found[1] + tail), nil
}

// CheckNotStarted reports whether the job that the link names has not started: it is created or pending.
func (f *Forge) CheckNotStarted(ctx context.Context, link string) (bool, error) {
	path, err := f.jobPath(link, "")
	if err != nil {
		return false, err
	}

	answer, err := read[job](ctx, f, path)
	if err != nil {
		return false, refuse(err, "cannot read the check at %s", link)
	}

	return answer.Status == "created" || answer.Status == "pending", nil
}

// issue is the answer of an issue read.
type issue struct {
	State     string `json:"state"`
	Assignees []user `json:"assignees"`
}

// IssueState returns the state of an issue: OPEN or CLOSED.
func (f *Forge) IssueState(ctx context.Context, number int) (string, error) {
	answer, err := read[issue](ctx, f, f.projectPath("/issues/"+strconv.Itoa(number)))
	if err != nil {
		return "", refuse(err, "cannot read the state of issue %d", number)
	}

	state := stateOf(answer.State)
	if state == nil || *state == "MERGED" {
		return "", forge.Refuse("cannot read the state of issue %d: GitLab says %q", number, answer.State)
	}

	return *state, nil
}

// closingRow is one issue that a merge request closes.
type closingRow struct {
	References struct {
		Full string `json:"full"`
	} `json:"references"`
}

// ClosingRefs reads the issues that merging a merge request closes. For the default branch GitLab lists them. For another base GitLab lists none,
// so the closing keywords of the description and of the commit messages stand in.
func (f *Forge) ClosingRefs(ctx context.Context, pr int) (model.ClosingRefs, error) {
	base := "cannot read the issues that pull request " + strconv.Itoa(pr) + " closes"

	mr, err := f.getMergeRequest(ctx, pr)
	if err != nil {
		return model.ClosingRefs{}, refuse(err, "%s", base)
	}

	answer, err := f.getProject(ctx)
	if err != nil {
		return model.ClosingRefs{}, refuse(err, "%s", base)
	}

	refs, err := f.closingTexts(ctx, pr, mr, answer.DefaultBranch)
	if err != nil {
		return model.ClosingRefs{}, refuse(err, "%s", base)
	}

	own, elsewhere := splitRefs(refs, f.repo)

	return model.ClosingRefs{BaseBranch: mr.TargetBranch, DefaultBranch: answer.DefaultBranch, Issues: own, Elsewhere: elsewhere}, nil
}

// closingTexts returns the references of the issues that the merge request closes, as "#N" or "group/project#N".
func (f *Forge) closingTexts(ctx context.Context, pr int, mr mergeRequest, defaultBranch string) ([]string, error) {
	if mr.TargetBranch != defaultBranch {
		return f.keywordRefs(ctx, pr, mr)
	}

	rows, err := readAll[closingRow](ctx, f, f.mergeRequestPath(pr, "/closes_issues"))
	if err != nil {
		return nil, err
	}

	refs := make([]string, len(rows))
	for i, row := range rows {
		refs[i] = row.References.Full
	}

	return refs, nil
}

func (f *Forge) keywordRefs(ctx context.Context, pr int, mr mergeRequest) ([]string, error) {
	rows, err := f.commitRows(ctx, pr)
	if err != nil {
		return nil, err
	}

	texts := []string{mr.Description}
	for _, row := range rows {
		texts = append(texts, row.Message)
	}

	return closing.References(strings.Join(texts, "\n")), nil
}

// issueParts splits a parsed issue reference into its project and its number. A number that is not one is an error.
func issueParts(parsed model.IssueRef) (string, int, error) {
	where, digits, _ := strings.Cut(string(parsed), "#")
	number, err := strconv.Atoi(digits)

	return where, number, err
}

// splitRefs splits references into the issues of the project, as numbers, and the issues of other projects. Both are sorted, without a repeat, and never nil.
// A reference that names no issue is left out.
func splitRefs(refs []string, repo string) ([]int, []model.IssueRef) {
	own, elsewhere := []int{}, []model.IssueRef{}

	for _, ref := range refs {
		parsed, _ := model.ParseIssue(ref) // a reference that names no issue gives an empty parse, which issueParts rejects
		where, number, err := issueParts(parsed)

		switch {
		case err != nil:
			continue
		case where == "" || where == strings.ToLower(repo):
			own = append(own, number)
		default:
			elsewhere = append(elsewhere, parsed)
		}
	}

	slices.Sort(own)
	slices.SortFunc(elsewhere, model.CompareIssues)

	return slices.Compact(own), slices.Compact(elsewhere)
}
