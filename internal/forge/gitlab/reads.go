package gitlab

import (
	"context"
	"fmt"
	"strings"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// approval is one account that approved a merge request. ApprovedAt is empty when GitLab sends no time.
type approval struct {
	User       user   `json:"user"`
	ApprovedAt string `json:"approved_at"`
}

// approvals is the answer of the approvals read.
type approvals struct {
	ApprovedBy []approval `json:"approved_by"`
}

// Reviews returns the approvals of a merge request as approved reviews. GitLab does not say which commit an approval was made on, so CommitID is empty.
func (f *Forge) Reviews(ctx context.Context, pr int) ([]model.Review, error) {
	answer, err := read[approvals](ctx, f, f.mergeRequestPath(pr, "/approvals"))
	if err != nil {
		return nil, refuse(err, "could not read the reviews of pull request %d", pr)
	}

	reviews := []model.Review{}

	for _, one := range answer.ApprovedBy {
		reviews = append(reviews, model.Review{User: model.Account{Login: one.User.Username}, State: model.ReviewApproved, SubmittedAt: nonEmpty(one.ApprovedAt)})
	}

	return reviews, nil
}

// getMergeRequest reads one merge request.
func (f *Forge) getMergeRequest(ctx context.Context, pr int) (mergeRequest, error) {
	got, err := read[mergeRequest](ctx, f, f.mergeRequestPath(pr, ""))
	if err != nil {
		return mergeRequest{}, err
	}

	return *got, nil
}

// PRBody returns the description text of a merge request.
func (f *Forge) PRBody(ctx context.Context, pr int) (string, error) {
	mr, err := f.getMergeRequest(ctx, pr)
	if err != nil {
		return "", refuse(err, "cannot read the body of pull request %d in %s, so the Closes lines at the first review are unknown.", pr, f.repo)
	}

	return mr.Description, nil
}

// PRView returns the named fields of one merge request, in the names of the callers. A field that GitLab cannot give is refused.
func (f *Forge) PRView(ctx context.Context, pr int, fields ...string) (model.PullRequest, error) {
	kinds, err := kindsOf(fields)
	if err != nil {
		return model.PullRequest{}, err
	}

	mr, err := f.getMergeRequest(ctx, pr)
	if err != nil {
		return model.PullRequest{}, refuse(err, "cannot read pull request %d (%s)", pr, strings.Join(fields, ","))
	}

	view := mr.view()

	for _, kind := range kinds {
		if err := f.addField(ctx, pr, kind, &view); err != nil {
			return model.PullRequest{}, err
		}
	}

	return view.pullRequest()
}

// addField fills the field of the kind that the merge request does not hold itself.
func (f *Forge) addField(ctx context.Context, pr int, kind fieldKind, view *pullView) error {
	switch kind {
	case kindReviews:
		return f.addReviews(ctx, pr, view)
	case kindComments:
		return f.addComments(ctx, pr, view)
	case kindCommits:
		return f.addCommits(ctx, pr, view)
	case kindFiles:
		return f.addFiles(ctx, pr, view)
	case kindNone, kindInline:
	}

	return nil
}

func (f *Forge) addReviews(ctx context.Context, pr int, view *pullView) error {
	reviews, err := f.Reviews(ctx, pr)
	if err != nil {
		return err
	}

	view.Reviews = []reviewView{}
	for _, one := range reviews {
		view.Reviews = append(view.Reviews, reviewView{Author: login{Login: one.User.Login}, State: one.State, SubmittedAt: one.SubmittedAt})
	}

	return nil
}

func (f *Forge) addComments(ctx context.Context, pr int, view *pullView) error {
	comments, err := f.Comments(ctx, pr)
	if err != nil {
		return err
	}

	view.Comments = []commentView{}
	for _, one := range comments {
		view.Comments = append(view.Comments, commentView{Author: login{Login: one.User.Login}, Body: one.Body, CreatedAt: nonEmpty(one.CreatedAt)})
	}

	return nil
}

// commitRow is one commit of a merge request.
type commitRow struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	Message        string `json:"message"`
	CommittedDate  string `json:"committed_date"`
	AuthorEmail    string `json:"author_email"`
	CommitterEmail string `json:"committer_email"`
}

func (f *Forge) commitRows(ctx context.Context, pr int) ([]commitRow, error) {
	rows, err := readAll[commitRow](ctx, f, f.mergeRequestPath(pr, "/commits"))
	if err != nil {
		return nil, refuse(err, "cannot read the commits of pull request %d", pr)
	}

	return rows, nil
}

func (f *Forge) addCommits(ctx context.Context, pr int, view *pullView) error {
	rows, err := f.commitRows(ctx, pr)
	if err != nil {
		return err
	}

	view.Commits = []commitView{}

	for _, row := range rows {
		body := strings.TrimSpace(strings.TrimPrefix(row.Message, row.Title))
		view.Commits = append(view.Commits, commitView{Oid: row.ID, MessageHeadline: row.Title, MessageBody: body, CommittedDate: row.CommittedDate, Authors: []authorRef{{Email: row.AuthorEmail}}})
	}

	return nil
}

// diffRow is one changed file of a merge request.
type diffRow struct {
	NewPath string `json:"new_path"`
}

func (f *Forge) addFiles(ctx context.Context, pr int, view *pullView) error {
	rows, err := readAll[diffRow](ctx, f, f.mergeRequestPath(pr, "/diffs"))
	if err != nil {
		return refuse(err, "cannot read the files of pull request %d", pr)
	}

	view.Files = []fileView{}
	for _, row := range rows {
		view.Files = append(view.Files, fileView{Path: row.NewPath})
	}

	return nil
}

// PullRead returns the state, head commit, base branch, author, assignees, draft flag, labels, linked issues and reviewers of one merge request.
// A read with no state, head, base, draft flag, label list or assignee list is refused.
func (f *Forge) PullRead(ctx context.Context, pr int) (model.PullFacts, error) {
	view, err := f.PRView(ctx, pr, "number", fieldState, "headRefOid", "baseRefName", fieldAuthor, "assignees", "isDraft", "labels", "body", "reviewRequests")
	if err != nil {
		return model.PullFacts{}, err
	}

	return view.Read(pr)
}

// PRList lists merge requests. The flags are the closed set of translateList, and the fields are the ones that a row holds.
// An answer that fills the limit may be cut off and is refused.
func (f *Forge) PRList(ctx context.Context, limit int, args ...string) ([]model.PullRequest, error) {
	params, err := translateList(args)
	if err != nil {
		return nil, err
	}

	rows, err := readAll[mergeRequest](ctx, f, f.projectPath("/merge_requests?"+params.query.Encode()))
	if err != nil {
		return nil, refuse(err, "cannot list pull requests (%s)", strings.Join(args, " "))
	}

	if len(rows) >= limit {
		return nil, forge.Refuse("the pull request list returned %d of a limit of %d, so it may be cut off (%s). Raise the limit.", len(rows), limit, strings.Join(args, " "))
	}

	return pullsOf(rows)
}

func pullsOf(rows []mergeRequest) ([]model.PullRequest, error) {
	pulls := make([]model.PullRequest, len(rows))

	for i, row := range rows {
		var err error

		if pulls[i], err = row.view().pullRequest(); err != nil {
			return nil, err
		}
	}

	return pulls, nil
}

// PRChecks returns the jobs of the head pipeline of a merge request as checks. A merge request with no pipeline has no checks.
func (f *Forge) PRChecks(ctx context.Context, pr int) ([]model.Check, error) {
	mr, err := f.getMergeRequest(ctx, pr)
	if err != nil {
		return nil, refuse(err, "cannot read the checks of pull request %d", pr)
	}

	if mr.HeadPipeline == nil {
		return []model.Check{}, nil
	}

	jobs, err := readAll[job](ctx, f, f.projectPath(fmt.Sprintf("/pipelines/%d/jobs", mr.HeadPipeline.ID)))
	if err != nil {
		return nil, refuse(err, "cannot read the checks of pull request %d", pr)
	}

	checks := make([]model.Check, len(jobs))
	for i, one := range jobs {
		checks[i] = model.Check{Name: one.Name, Bucket: one.bucket(), Workflow: one.Stage, Link: one.WebURL}
	}

	return checks, nil
}

// job is one job of a pipeline.
type job struct {
	Name         string `json:"name"`
	Stage        string `json:"stage"`
	Status       string `json:"status"`
	AllowFailure bool   `json:"allow_failure"`
	WebURL       string `json:"web_url"`
}

// bucket judges a job as a check. A job that failed and may fail is skipped. A status that is not named is pending, so it never reads as a pass.
func (j job) bucket() model.CheckBucket {
	switch j.Status {
	case "success":
		return model.CheckPass
	case "failed":
		if j.AllowFailure {
			return model.CheckSkipping
		}

		return model.CheckFail
	case "canceled":
		return model.CheckCancel
	case "skipped", "manual":
		return model.CheckSkipping
	}

	return model.CheckPending
}

// requestedChanges is the merge status of a merge request with a standing request for changes.
const requestedChanges = "requested_changes"

// OpenChangeRequests returns the change request that stands on a merge request. GitLab gives no reviewer for it, only the merge status, so the login is a placeholder.
func (f *Forge) OpenChangeRequests(ctx context.Context, pr int) ([]model.ChangeRequest, error) {
	mr, err := f.getMergeRequest(ctx, pr)
	if err != nil {
		return nil, refuse(err, "could not read the reviews of pull request %d", pr)
	}

	return changeRequestsOf(mr), nil
}

// changeRequestsOf is the one standing request of a merge request with the merge status requested_changes, and none for any other status.
func changeRequestsOf(mr mergeRequest) []model.ChangeRequest {
	if mr.MergeStatus != requestedChanges {
		return []model.ChangeRequest{}
	}

	return []model.ChangeRequest{{Login: "a reviewer", Commit: mr.SHA}}
}
