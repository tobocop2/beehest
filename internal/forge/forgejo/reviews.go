package forgejo

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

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

// Reviews returns the reviews of a pull request in the order of the instance. An approving review that is not dismissed carries the association of its reviewer.
// The instance has no such field on a review, so each distinct reviewer costs the reads of associationOf. A failed read is an error, never none.
func (f *Forge) Reviews(ctx context.Context, pr int) ([]model.Review, error) {
	rows, err := f.reviewList(ctx, pr)
	if err != nil {
		return nil, err
	}

	reviews := reviewsOf(rows)
	if err = f.associate(ctx, reviews); err != nil {
		return nil, err
	}

	listed, err := f.listable(ctx)
	if err != nil {
		return nil, err
	}

	for i := range reviews {
		reviews[i].Listed = listed.Lists(reviews[i].User)
	}

	return reviews, nil
}

// associate sets the association of each approving review, with one answer for each login.
func (f *Forge) associate(ctx context.Context, reviews []model.Review) error {
	known := map[string]model.Association{}

	for i := range reviews {
		if reviews[i].State != model.ReviewApproved {
			continue
		}

		standing, err := f.known(ctx, known, reviews[i].User.Login)
		if err != nil {
			return err
		}

		reviews[i].AuthorAssociation = standing
	}

	return nil
}

// known returns the association of the login from the answers already read, else reads it and keeps it.
func (f *Forge) known(ctx context.Context, answers map[string]model.Association, login string) (model.Association, error) {
	if standing, done := answers[login]; done {
		return standing, nil
	}

	standing, err := f.associationOf(ctx, login)
	if err != nil {
		return "", err
	}

	answers[login] = standing

	return standing, nil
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
// Position is the line of the new side and OriginalPosition the line of the old side. The instance prints one of them and 0 for the other.
// The review is the id of the review whose list holds the comment, and the answer does not carry it.
type codeComment struct {
	ID               int64         `json:"id"`
	User             userAnswer    `json:"user"`
	Path             string        `json:"path"`
	Position         *int          `json:"position"`
	OriginalPosition *int          `json:"original_position"`
	Body             string        `json:"body"`
	CreatedAt        string        `json:"created_at"`
	HTMLURL          string        `json:"html_url"`
	Resolver         resolverField `json:"resolver"`
	review           int64
}

// reviewComments reads the code comments of each review of a pull request. A review with no comments adds none.
func (f *Forge) reviewComments(ctx context.Context, pr int) ([]codeComment, error) {
	reviews, err := f.reviewList(ctx, pr)
	if err != nil {
		return nil, err
	}

	var all []codeComment

	for _, review := range reviews {
		rows, err := f.commentsOfReview(ctx, pr, review.ID)
		if err != nil {
			return nil, err
		}

		all = append(all, rows...)
	}

	return all, nil
}

// commentsOfReview reads the code comments of one review and marks each with the id of the review.
func (f *Forge) commentsOfReview(ctx context.Context, pr int, review int64) ([]codeComment, error) {
	id := strconv.FormatInt(review, 10)

	rows, err := getPages[codeComment](ctx, f, f.repoPath("pulls/"+strconv.Itoa(pr)+"/reviews/"+id+"/comments"), nil, "the comments of review "+id)
	if err != nil {
		return nil, err
	}

	for i := range rows {
		rows[i].review = review
	}

	return rows, nil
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

// UnresolvedThreads returns the threads that nobody resolved: the open part of ReviewThreads.
func (f *Forge) UnresolvedThreads(ctx context.Context, pr int) ([]model.ReviewThread, error) {
	threads, err := f.ReviewThreads(ctx, pr)
	if err != nil {
		return nil, err
	}

	return forge.OpenThreads(threads), nil
}

// maxThreads is the most threads that one read gives. A pull request with more is refused, never cut.
const maxThreads = 100

// threadKey is the conversation of the instance: the code comments of one review, one path, one side and one line. The side is the field that holds the line: newLine for the new side, oldLine for the old side.
type threadKey struct {
	review  int64
	path    string
	newLine int
	oldLine int
}

// line is the line of the conversation on its side.
func (k threadKey) line() int {
	return cmp.Or(k.newLine, k.oldLine)
}

// key is the conversation that the comment belongs to. The old side is the side of a comment with no line on the new side.
func (c codeComment) key() threadKey {
	if line := positive(c.Position); line > 0 {
		return threadKey{review: c.review, path: c.Path, newLine: line}
	}

	return threadKey{review: c.review, path: c.Path, oldLine: positive(c.OriginalPosition)}
}

// positive is the number, or 0 for a null.
func positive(number *int) int {
	if number == nil {
		return 0
	}

	return *number
}

// ReviewThreads returns the review threads of a pull request, each as the instance defines a conversation: the code comments with one review, one path, one side and one line.
// The first comment by time and id is the root, the id of the thread is the id of the root, and the thread is resolved when its root has a resolver.
// An answer with a comment that has no resolver field is an error: the instance does not say what is resolved. More than 100 threads is an error.
func (f *Forge) ReviewThreads(ctx context.Context, pr int) ([]model.Thread, error) {
	rows, err := f.reviewComments(ctx, pr)
	if err != nil {
		return nil, err
	}

	order, groups, err := conversations(rows, pr)
	if err != nil {
		return nil, err
	}

	listed, err := f.listable(ctx)
	if err != nil {
		return nil, err
	}

	return threadsOf(order, groups, listed)
}

// threadsOf builds the thread of each conversation, in the order of the keys.
func threadsOf(order []threadKey, groups map[threadKey][]codeComment, listed model.TrustedAuthors) ([]model.Thread, error) {
	threads := make([]model.Thread, 0, len(order))

	for _, key := range order {
		built, err := threadOf(key, groups[key], listed)
		if err != nil {
			return nil, err
		}

		threads = append(threads, built)
	}

	return threads, nil
}

// conversations groups the code comments by conversation. It returns the keys in the order of the first comment of each, and refuses a comment with no resolver field and more than maxThreads conversations.
func conversations(rows []codeComment, pr int) ([]threadKey, map[threadKey][]codeComment, error) {
	order, groups := []threadKey{}, map[threadKey][]codeComment{}

	for _, row := range rows {
		if !row.Resolver.Present {
			return nil, nil, forge.Refuse("cannot read the review threads of pull request %d: the instance does not say which comments are resolved", pr)
		}

		key := row.key()
		if _, known := groups[key]; !known {
			order = append(order, key)
		}

		groups[key] = append(groups[key], row)
	}

	if len(order) > maxThreads {
		return nil, nil, forge.Refuse("cannot read the review threads of pull request %d: it has %d threads, more than %d; the rest are unknown", pr, len(order), maxThreads)
	}

	return order, groups, nil
}

// stamped is a comment with its parsed time.
type stamped struct {
	row codeComment
	at  time.Time
}

// byTime puts the comments of a conversation in the order of the instance: time, then id. The first one is the root.
func byTime(group []codeComment) ([]codeComment, error) {
	ordered := make([]stamped, len(group))

	for i, row := range group {
		at, err := commentTime(row.CreatedAt)
		if err != nil {
			return nil, err
		}

		ordered[i] = stamped{row: row, at: at}
	}

	slices.SortStableFunc(ordered, func(a, b stamped) int { return cmp.Or(a.at.Compare(b.at), cmp.Compare(a.row.ID, b.row.ID)) })

	rows := make([]codeComment, len(ordered))
	for i, one := range ordered {
		rows[i] = one.row
	}

	return rows, nil
}

// threadOf builds the thread of one conversation. The root is the first comment by time and id.
func threadOf(key threadKey, group []codeComment, listed model.TrustedAuthors) (model.Thread, error) {
	rows, err := byTime(group)
	if err != nil {
		return model.Thread{}, err
	}

	thread := model.Thread{ID: strconv.FormatInt(rows[0].ID, 10), Resolved: rows[0].Resolver.Login != "", Path: key.path, Line: key.line()}

	for _, row := range rows {
		thread.Comments = append(thread.Comments, model.ThreadNote{Author: row.User.Login, Bot: model.IsBotLogin(row.User.Login), Listed: listed.Lists(model.Account(row.User)), Text: row.Body, URL: row.HTMLURL, CreatedAt: row.CreatedAt})
	}

	return thread, nil
}

// commentTime parses the time of a comment. A comment with no time sorts first, and the id decides among them. A time that is no time is a refusal.
func commentTime(text string) (time.Time, error) {
	if text == "" {
		return time.Time{}, nil
	}

	at, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return time.Time{}, forge.Refusal("cannot read the time of a review comment", err)
	}

	return at, nil
}

// Comments returns the conversation comments of a pull request or an issue.
func (f *Forge) Comments(ctx context.Context, number int) ([]model.Comment, error) {
	rows, err := getPages[talkAnswer](ctx, f, f.repoPath("issues/"+strconv.Itoa(number)+"/comments"), nil, "the comments of #"+strconv.Itoa(number))
	if err != nil {
		return nil, err
	}

	comments := make([]model.Comment, len(rows))
	for i, row := range rows {
		comments[i] = row.Comment
		comments[i].User = model.Account(row.User)
		comments[i].Listed = row.OriginalAuthor == "" && f.trusted.Lists(comments[i].User)
	}

	return comments, nil
}

// talkAnswer is one conversation comment with the number of its account. OriginalAuthor is set on an imported comment, which is never of a listed account.
type talkAnswer struct {
	model.Comment

	User           userAnswer `json:"user"`
	OriginalAuthor string     `json:"original_author"`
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
	About     string `json:"description"`
}

// skippedText is the description of the status of a skipped job. Forgejo 15 and older, and Gitea, send the state success with it.
const skippedText = "Has been skipped"

// combinedAnswer is the combined status of a commit: the latest status of each context.
type combinedAnswer struct {
	Statuses []statusRow `json:"statuses"`
}

// bucketOf maps a status to the bucket of gh. Warning and an unknown state fail the check, so a gate never reads them as a pass.
func bucketOf(row statusRow) model.CheckBucket {
	switch {
	case row.State == "skipped", row.State == "success" && row.About == skippedText:
		return model.CheckSkipping
	case row.State == "success":
		return model.CheckPass
	case row.State == "pending":
		return model.CheckPending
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
			checks = append(checks, model.Check{Name: row.Context, Bucket: bucketOf(row), Link: row.TargetURL, State: row.State})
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
