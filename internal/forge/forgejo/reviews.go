package forgejo

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// The review states of Forgejo that need a name.
const (
	reviewRequestChanges = "REQUEST_CHANGES"
	reviewComment        = "COMMENT"
	reviewApproved       = "APPROVED"
	reviewRequested      = "REQUEST_REVIEW"
)

// reviewAnswer is one review of a pull request.
type reviewAnswer struct {
	ID          int64      `json:"id"`
	User        userAnswer `json:"user"`
	Body        string     `json:"body"`
	State       string     `json:"state"`
	SubmittedAt *string    `json:"submitted_at"`
	CommitID    string     `json:"commit_id"`
	Dismissed   bool       `json:"dismissed"`
}

// state is the state as gh names it. A dismissed review is DISMISSED, REQUEST_CHANGES is CHANGES_REQUESTED and COMMENT is COMMENTED.
func (r reviewAnswer) state() model.ReviewState {
	switch {
	case r.Dismissed:
		return model.ReviewDismissed
	case r.State == reviewRequestChanges:
		return model.ReviewChangesRequested
	case r.State == reviewComment:
		return model.ReviewCommented
	default:
		return model.ReviewState(r.State)
	}
}

// reviewList reads every review of a pull request. The instance also lists a request for a review in the same list: it is not a review.
func (f *Forge) reviewList(ctx context.Context, pr int) ([]reviewAnswer, error) {
	rows, err := getPages[reviewAnswer](ctx, f, f.repoPath("pulls/"+strconv.Itoa(pr)+"/reviews"), nil, "the reviews of pull request "+strconv.Itoa(pr))

	return slices.DeleteFunc(rows, func(row reviewAnswer) bool { return row.State == reviewRequested }), err
}

// Reviews returns the reviews of a pull request in the order of the instance.
func (f *Forge) Reviews(ctx context.Context, pr int) ([]model.Review, error) {
	rows, err := f.reviewList(ctx, pr)
	if err != nil {
		return nil, err
	}

	return reviewsOf(rows), nil
}

// reviewsOf turns the reviews of the instance into the reviews of the model.
func reviewsOf(rows []reviewAnswer) []model.Review {
	reviews := make([]model.Review, len(rows))
	for i, row := range rows {
		reviews[i] = model.Review{User: model.Account(row.User), State: row.state(), SubmittedAt: row.SubmittedAt, CommitID: row.CommitID, Body: &rows[i].Body}
	}

	return reviews
}

// reviewRows is the list of reviews in the shape of the view of gh.
func (f *Forge) reviewRows(ctx context.Context, pr int) ([]viewReview, error) {
	rows, err := f.reviewList(ctx, pr)
	if err != nil {
		return nil, err
	}

	out := make([]viewReview, len(rows))
	for i, row := range rows {
		out[i] = viewReview{Author: row.User, Body: row.Body, State: string(row.state()), SubmittedAt: row.SubmittedAt}
	}

	return out, nil
}

// conversation is the conversation comments of a pull request in the shape of the view of gh.
func (f *Forge) conversation(ctx context.Context, pr int) ([]viewComment, error) {
	rows, err := f.Comments(ctx, pr)
	if err != nil {
		return nil, err
	}

	out := make([]viewComment, len(rows))
	for i, row := range rows {
		out[i] = viewComment{Author: userAnswer(row.User), Body: row.Body, CreatedAt: some(row.CreatedAt)}
	}

	return out, nil
}

// OpenChangeRequests returns the change requests that still stand: the latest review of each account that approves or asks for changes,
// when that review asks for changes and is not dismissed. A comment does not replace a request.
func (f *Forge) OpenChangeRequests(ctx context.Context, pr int) ([]model.ChangeRequest, error) {
	rows, err := f.reviewList(ctx, pr)
	if err != nil {
		return nil, err
	}

	return standingOf(rows), nil
}

// standingOf returns the change requests that stand in the reviews, sorted by login.
func standingOf(rows []reviewAnswer) []model.ChangeRequest {
	latest := map[string]reviewAnswer{}

	for _, row := range rows {
		if row.State == reviewRequestChanges || row.State == reviewApproved {
			latest[row.User.Login] = row
		}
	}

	standing := []model.ChangeRequest{}

	for login, row := range latest {
		if row.State == reviewRequestChanges && !row.Dismissed {
			standing = append(standing, model.ChangeRequest{Login: login, Commit: row.CommitID})
		}
	}

	slices.SortFunc(standing, func(a, b model.ChangeRequest) int { return strings.Compare(a.Login, b.Login) })

	return standing
}

// resolverField is the field that names the account that resolved a comment. Present is false when the answer has no such field.
type resolverField struct {
	Present bool
	Login   string
}

// UnmarshalJSON marks the field present, also for null, and keeps the login of the account.
func (r *resolverField) UnmarshalJSON(data []byte) error {
	r.Present = true

	var who *userAnswer
	if err := json.Unmarshal(data, &who); err != nil {
		return fmt.Errorf("cannot read the resolver: %w", err)
	}

	if who != nil {
		r.Login = who.Login
	}

	return nil
}

// codeComment is a comment on the code, as the comments of a review list it.
type codeComment struct {
	User      userAnswer    `json:"user"`
	Path      string        `json:"path"`
	Position  *int          `json:"position"`
	Body      string        `json:"body"`
	CreatedAt string        `json:"created_at"`
	HTMLURL   string        `json:"html_url"`
	Resolver  resolverField `json:"resolver"`
}

// reviewComments reads the code comments of each review of a pull request. A review with no comments adds none.
func (f *Forge) reviewComments(ctx context.Context, pr int) ([]codeComment, error) {
	reviews, err := f.reviewList(ctx, pr)
	if err != nil {
		return nil, err
	}

	var all []codeComment

	for _, review := range reviews {
		path := f.repoPath("pulls/" + strconv.Itoa(pr) + "/reviews/" + strconv.FormatInt(review.ID, 10) + "/comments")

		rows, err := getPages[codeComment](ctx, f, path, nil, "the comments of review "+strconv.FormatInt(review.ID, 10))
		if err != nil {
			return nil, err
		}

		all = append(all, rows...)
	}

	return all, nil
}

// ReviewComments returns the code comments of a pull request, taken from each review.
func (f *Forge) ReviewComments(ctx context.Context, pr int) ([]model.Comment, error) {
	rows, err := f.reviewComments(ctx, pr)
	if err != nil {
		return nil, err
	}

	out := make([]model.Comment, len(rows))
	for i, row := range rows {
		out[i] = model.Comment{User: model.Account(row.User), Path: row.Path, Line: row.Position, CreatedAt: row.CreatedAt, Body: row.Body}
	}

	return out, nil
}

// UnresolvedThreads returns the code comments that nobody resolved. An answer with a comment that has no resolver field is an error: the instance does not say what is resolved.
func (f *Forge) UnresolvedThreads(ctx context.Context, pr int) ([]model.ReviewThread, error) {
	rows, err := f.reviewComments(ctx, pr)
	if err != nil {
		return nil, err
	}

	threads := []model.ReviewThread{}

	for _, row := range rows {
		if !row.Resolver.Present {
			return nil, forge.Refuse("cannot read the review threads of pull request %d: the instance does not say which comments are resolved", pr)
		}

		if row.Resolver.Login == "" {
			threads = append(threads, model.ReviewThread{Path: some(row.Path), Line: row.Position, First: &model.ThreadComment{Author: model.Account(row.User), URL: row.HTMLURL}})
		}
	}

	return threads, nil
}

// Comments returns the conversation comments of a pull request or an issue.
func (f *Forge) Comments(ctx context.Context, number int) ([]model.Comment, error) {
	return getPages[model.Comment](ctx, f, f.repoPath("issues/"+strconv.Itoa(number)+"/comments"), nil, "the comments of #"+strconv.Itoa(number))
}

// PRBody returns the description text of a pull request.
func (f *Forge) PRBody(ctx context.Context, pr int) (string, error) {
	answer, err := f.readPull(ctx, pr)

	return answer.Body, err
}

// ExistingReview returns the report of everything said on a pull request, one entry for each output line.
func (f *Forge) ExistingReview(ctx context.Context, pr int) ([]string, error) {
	rows, err := f.reviewList(ctx, pr)
	if err != nil {
		return nil, err
	}

	inline, err := f.ReviewComments(ctx, pr)
	if err != nil {
		return nil, err
	}

	talk, err := f.Comments(ctx, pr)
	if err != nil {
		return nil, err
	}

	return reportOf(pr, reviewsOf(rows), inline, talk, standingOf(rows)), nil
}

// reportOf is the report of everything said on a pull request, one entry for each output line.
func reportOf(pr int, reviews []model.Review, inline, talk []model.Comment, standing []model.ChangeRequest) []string {
	lines := []string{fmt.Sprintf("# existing review on #%d: %d reviews, %d inline, %d conversation", pr, len(reviews), len(inline), len(talk))}
	if len(reviews)+len(inline)+len(talk) == 0 {
		lines = append(lines, "# nothing has been said yet: every finding you return is NEW by definition.")
	}

	lines = append(lines, reviewLines(reviews)...)
	lines = append(lines, commentLines("INLINE", inline)...)
	lines = append(lines, commentLines("CONVERSATION", talk)...)

	joined := model.JoinChangeRequests(standing)
	if joined == "" {
		joined = "none"
	}

	return append(lines, "\n# standing change requests: "+joined)
}

// reviewLines is one entry for each review.
func reviewLines(reviews []model.Review) []string {
	lines := make([]string, len(reviews))
	for i, review := range reviews {
		lines[i] = fmt.Sprintf("\n## REVIEW [%s] %s %s\n%s", model.OrNull(string(review.State)), model.OrNull(review.User.Login), model.Deref(review.SubmittedAt), model.Deref(review.Body))
	}

	return lines
}

// commentLines is one entry for each comment, under the kind.
func commentLines(kind string, comments []model.Comment) []string {
	lines := make([]string, len(comments))
	for i, comment := range comments {
		lines[i] = fmt.Sprintf("\n## %s %s %s %s\n%s", kind, model.OrNull(comment.Path), model.OrNull(comment.User.Login), model.OrNull(comment.CreatedAt), comment.Body)
	}

	return lines
}

// statusRow is one commit status in the combined read.
type statusRow struct {
	Context   string `json:"context"`
	State     string `json:"status"`
	TargetURL string `json:"target_url"`
}

// combinedAnswer is the combined status of a commit: the latest status of each context.
type combinedAnswer struct {
	Statuses []statusRow `json:"statuses"`
}

// bucketOf maps the state of a status to the bucket of gh. Warning and an unknown state fail the check, so a gate never reads them as a pass.
func bucketOf(state string) model.CheckBucket {
	switch state {
	case "success":
		return model.CheckPass
	case "pending":
		return model.CheckPending
	case "skipped":
		return model.CheckSkipping
	default:
		return model.CheckFail
	}
}

// PRChecks returns the latest status of each context on the head of a pull request. A pull request with no statuses gives an empty list.
func (f *Forge) PRChecks(ctx context.Context, pr int) ([]model.Check, error) {
	answer, err := f.readPull(ctx, pr)
	if err != nil {
		return nil, err
	}

	if answer.Head.SHA == "" {
		return nil, forge.Refuse("cannot read the checks of pull request %d: the answer holds no head", pr)
	}

	return f.statusPages(ctx, answer.Head.SHA, "the checks of pull request "+strconv.Itoa(pr))
}

// statusPages reads every page of the combined status of a commit.
func (f *Forge) statusPages(ctx context.Context, sha, what string) ([]model.Check, error) {
	checks := []model.Check{}

	for page := 1; page <= maxPages; page++ {
		var combined combinedAnswer
		if err := getJSON(ctx, f, f.repoPath("commits/"+sha+"/status"), pageQuery(nil, page), what, &combined); err != nil {
			return nil, err
		}

		for _, row := range combined.Statuses {
			checks = append(checks, model.Check{Name: row.Context, Bucket: bucketOf(row.State), Link: row.TargetURL})
		}

		if len(combined.Statuses) < pageSize {
			return checks, nil
		}
	}

	return nil, forge.Refusal("cannot read "+what, model.ErrMorePages)
}

// runLink matches the part of the link of a check that names the run of Actions.
var runLink = regexp.MustCompile(`/actions/runs/(\d+)(?:/|$)`)

// runRead is the answer of the read of a run of Actions.
type runRead struct {
	Status string `json:"status"`
}

// CheckNotStarted reports whether the run of Actions that the link of a check names is still waiting or queued.
// A link that names no run is an error, never false.
func (f *Forge) CheckNotStarted(ctx context.Context, link string) (bool, error) {
	found := runLink.FindStringSubmatch(link)
	if found == nil {
		return false, forge.Refuse("the link %q does not name a run of Actions", link)
	}

	var run runRead
	if err := getJSON(ctx, f, f.repoPath("actions/runs/"+found[1]), nil, "the run "+found[1], &run); err != nil {
		return false, err
	}

	return run.Status == "waiting" || run.Status == "queued", nil
}

// timelineRow is one entry of the timeline of a pull request.
type timelineRow struct {
	Type     string     `json:"type"`
	OldTitle string     `json:"old_title"`
	NewTitle string     `json:"new_title"`
	User     userAnswer `json:"user"`
}

// isWIP is true when the title starts with a prefix of a draft.
func isWIP(title string) bool { return wipHead.MatchString(title) }

// ReadyMarks returns the login of each account that took the draft prefix off the title, in order. The instance has no ready event, so the title change is the mark.
func (f *Forge) ReadyMarks(ctx context.Context, pr int) ([]string, error) {
	rows, err := getPages[timelineRow](ctx, f, f.repoPath("issues/"+strconv.Itoa(pr)+"/timeline"), nil, "the ready marks of pull request "+strconv.Itoa(pr))
	if err != nil {
		return nil, err
	}

	marks := []string{}

	for _, row := range rows {
		if row.Type == "change_title" && isWIP(row.OldTitle) && !isWIP(row.NewTitle) {
			marks = append(marks, row.User.Login)
		}
	}

	return marks, nil
}
