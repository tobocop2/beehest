package forgejo

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	// wipPrefix is the prefix that makes the title of a pull request a draft.
	wipPrefix = "WIP: "
	// statusConflict is the status of a merge that the instance refuses because the head moved.
	statusConflict = 409
	// labelColor is the color of a label that this adapter creates.
	labelColor = "#ededed"
)

// wipHead matches the prefix of a draft in a title, with the space after it.
var wipHead = regexp.MustCompile(`(?i)^(?:wip:|\[wip\])\s*`)

// mergeBody is the body of the call that merges a pull request.
type mergeBody struct {
	Do                     string `json:"Do"`
	HeadCommitID           string `json:"head_commit_id"`
	DeleteBranchAfterMerge bool   `json:"delete_branch_after_merge,omitempty"`
}

// MergePR merges a pull request with a merge commit, only if its head is still sha, a full 40-character commit id.
// The instance answers 409 when the head moved, and merges nothing.
func (f *Forge) MergePR(ctx context.Context, pr int, sha string) error {
	return f.merge(ctx, pr, mergeBody{Do: "merge", HeadCommitID: sha})
}

// MergeAndDeleteBranch merges a pull request as MergePR does, with delete_branch_after_merge set. Before the instance deletes the branch,
// it moves each open child onto the base, when its setting RETARGET_CHILDREN_ON_MERGE is on and the head repository of the pull request is its base repository.
// The instance selects the children by base repository and base branch, so a child from a fork moves too. A pull request with a head in a fork moves no child.
func (f *Forge) MergeAndDeleteBranch(ctx context.Context, pr int, sha string) error {
	return f.merge(ctx, pr, mergeBody{Do: "merge", HeadCommitID: sha, DeleteBranchAfterMerge: true})
}

// merge sends the merge call. It refuses a pin that is not a full commit id before any call.
func (f *Forge) merge(ctx context.Context, pr int, body mergeBody) error {
	sha := body.HeadCommitID
	if !commitID.MatchString(sha) {
		return forge.Refuse("cannot merge pull request %d without the full commit id of its head", pr)
	}

	_, err := f.call(ctx, methodPost, f.repoPath("pulls/"+strconv.Itoa(pr)+"/merge"), nil, body)
	if answered(err, statusConflict) {
		return forge.Refusal(fmt.Sprintf("cannot merge pull request %d: its head is no longer %s", pr, sha), err)
	}

	return refuseWrite(err, "cannot merge pull request "+strconv.Itoa(pr))
}

// refuseWrite wraps the failure of a write as a refusal. A write that worked is nil. An answer 403 also has the cause forge.ErrNoPermission.
func refuseWrite(err error, message string) error {
	if err == nil {
		return nil
	}

	if answered(err, statusForbidden) {
		err = errors.Join(forge.ErrNoPermission, err)
	}

	return forge.Refusal(message, err)
}

// textBody is the body of a call that sends one text.
type textBody struct {
	Body string `json:"body"`
}

// PostComment adds a comment to the conversation of a pull request.
func (f *Forge) PostComment(ctx context.Context, pr int, body string) error {
	_, err := f.call(ctx, methodPost, f.repoPath("issues/"+strconv.Itoa(pr)+"/comments"), nil, textBody{Body: body})

	return refuseWrite(err, "cannot comment on pull request "+strconv.Itoa(pr))
}

// reviewCallBody is the body of the call that posts a review. CommitID attaches the review to the commit that the caller read.
type reviewCallBody struct {
	Body     string `json:"body"`
	CommitID string `json:"commit_id"`
	Event    string `json:"event"`
}

// reviewEvents maps the events of a review to the words of the instance.
func reviewEvents() map[model.ReviewEvent]string {
	return map[model.ReviewEvent]string{
		model.ReviewEventApprove:        reviewApproved,
		model.ReviewEventRequestChanges: reviewRequestChanges,
		model.ReviewEventComment:        reviewComment,
	}
}

// PostReview posts a review on a pull request and attaches it to the commit that review.SHA names, a full 40-character commit id. A short commit id and an event of no review are refused before any call.
// https://codeberg.org/swagger.v1.json, operation repoCreatePullReview
func (f *Forge) PostReview(ctx context.Context, review model.NewReview) error {
	event, known := reviewEvents()[review.Event]

	switch {
	case !commitID.MatchString(review.SHA):
		return forge.Refuse("cannot review pull request %d without the full commit id of its head", review.PR)
	case !known:
		return forge.Refuse("cannot review pull request %d: %q is not an event of a review", review.PR, review.Event)
	}

	_, err := f.call(ctx, methodPost, f.repoPath("pulls/"+strconv.Itoa(review.PR)+"/reviews"), nil, reviewCallBody{Body: review.Body, CommitID: review.SHA, Event: event})

	return refuseWrite(err, "cannot review pull request "+strconv.Itoa(review.PR))
}

// edit changes fields of a pull request. A key of the map is the name of a field of the call.
func (f *Forge) edit(ctx context.Context, pr int, fields map[string]string, message string) error {
	_, err := f.call(ctx, methodPatch, f.repoPath("pulls/"+strconv.Itoa(pr)), nil, fields)

	return refuseWrite(err, message)
}

// SetDraft makes a pull request a draft, or ready for review. The instance has no draft flag, so a draft is a title that starts with the prefix WIP.
func (f *Forge) SetDraft(ctx context.Context, pr int, draft bool) error {
	answer, err := f.readPull(ctx, pr)
	if err != nil {
		return err
	}

	title := wipHead.ReplaceAllString(answer.Title, "")
	if draft {
		title = wipPrefix + title
	}

	if title == answer.Title {
		return nil
	}

	return f.edit(ctx, pr, map[string]string{fieldTitle: title}, "cannot change the draft state of pull request "+strconv.Itoa(pr))
}

// SetBase retargets a pull request.
func (f *Forge) SetBase(ctx context.Context, pr int, base string) error {
	return f.edit(ctx, pr, map[string]string{"base": base}, "cannot retarget pull request "+strconv.Itoa(pr))
}

// SetBody replaces the body of a pull request that the owner wrote: it is the only write of a body, so no caller can skip the author check.
func (f *Forge) SetBody(ctx context.Context, pr int, body string) error {
	if err := f.requireAuthor(ctx, pr); err != nil {
		return err
	}

	return f.edit(ctx, pr, map[string]string{fieldBody: body}, "cannot set the body of pull request "+strconv.Itoa(pr))
}

// SetTitle replaces the title of a pull request that the owner wrote: it is the only write of a title, so no caller can skip the author check.
func (f *Forge) SetTitle(ctx context.Context, pr int, title string) error {
	if err := f.requireAuthor(ctx, pr); err != nil {
		return err
	}

	return f.edit(ctx, pr, map[string]string{fieldTitle: title}, "cannot set the title of pull request "+strconv.Itoa(pr))
}

// requireAuthor refuses unless the author of the pull request is the account of the token. An author or a login that cannot be read refuses too.
func (f *Forge) requireAuthor(ctx context.Context, pr int) error {
	answer, err := f.readPull(ctx, pr)
	if err != nil {
		return &model.NotAuthorError{Reason: fmt.Sprintf("cannot read its author: %v", err)}
	}

	login, err := f.Login(ctx)
	if err != nil {
		return &model.NotAuthorError{Reason: fmt.Sprintf("cannot read the login of the token, so its author %q cannot be compared", answer.User.Login)}
	}

	if !strings.EqualFold(answer.User.Login, login) {
		return &model.NotAuthorError{Reason: fmt.Sprintf("its author is %q, not the owner", answer.User.Login)}
	}

	return nil
}

// branchBody is the body of the call that makes a branch.
type branchBody struct {
	Name string `json:"new_branch_name"`
	From string `json:"old_ref_name"`
}

// CreateBranch makes a branch at sha. The instance answers 409 when the branch exists, and that is an error.
func (f *Forge) CreateBranch(ctx context.Context, branch, sha string) error {
	_, err := f.call(ctx, methodPost, f.repoPath("branches"), nil, branchBody{Name: branch, From: sha})

	return refuseWrite(err, "cannot create the branch "+branch)
}

// labelRow is a label of the repository.
type labelRow struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// labelID returns the id of the label with the name, and makes the label when the repository has none.
func (f *Forge) labelID(ctx context.Context, name string) (int64, error) {
	rows, err := getPages[labelRow](ctx, f, f.repoPath("labels"), nil, "the labels")
	if err != nil {
		return 0, err
	}

	for _, row := range rows {
		if row.Name == name {
			return row.ID, nil
		}
	}

	return f.makeLabel(ctx, name)
}

// makeLabel makes a label and returns its id.
func (f *Forge) makeLabel(ctx context.Context, name string) (int64, error) {
	got, err := f.call(ctx, methodPost, f.repoPath("labels"), nil, map[string]string{"name": name, "color": labelColor})
	if err != nil {
		return 0, forge.Refusal("cannot create the label "+name, err)
	}

	var made labelRow
	if err := decodeAnswer(got, "the label "+name, &made); err != nil {
		return 0, err
	}

	return made.ID, nil
}

// newPullBody is the body of the call that opens a pull request.
type newPullBody struct {
	Head   string  `json:"head"`
	Base   string  `json:"base"`
	Title  string  `json:"title"`
	Body   string  `json:"body"`
	Labels []int64 `json:"labels,omitempty"`
}

// CreatePR opens a draft pull request and returns its number. The instance has no draft flag, so the title starts with the prefix WIP.
func (f *Forge) CreatePR(ctx context.Context, req model.NewPull) (int, error) {
	body := newPullBody{Head: req.Head, Base: req.Base, Title: wipPrefix + wipHead.ReplaceAllString(req.Title, ""), Body: req.Body}

	if req.Label != "" {
		id, err := f.labelID(ctx, req.Label)
		if err != nil {
			return 0, err
		}

		body.Labels = []int64{id}
	}

	return f.openPull(ctx, body)
}

// openPull sends the new pull request and returns its number.
func (f *Forge) openPull(ctx context.Context, body newPullBody) (int, error) {
	got, err := f.call(ctx, methodPost, f.repoPath("pulls"), nil, body)
	if err != nil {
		return 0, forge.Refusal("cannot open a pull request from "+body.Head, err)
	}

	var made pullAnswer
	if err := decodeAnswer(got, "the new pull request", &made); err != nil {
		return 0, err
	}

	if made.Number < 1 {
		return 0, forge.Refuse("cannot open a pull request from %s: the answer holds no number", body.Head)
	}

	return made.Number, nil
}

// CanWriteCI answers from the Actions switch of the repository: yes when Actions are on and no when they are off. An answer with no switch is an error.
func (f *Forge) CanWriteCI(ctx context.Context) (model.CIWrite, error) {
	repo, err := f.readRepo(ctx)
	if err != nil {
		return model.CIWriteUnknown, err
	}

	if repo.HasActions == nil {
		return model.CIWriteUnknown, forge.Refuse("cannot read whether the Actions of %s are on: the answer holds no has_actions field", f.repo)
	}

	if *repo.HasActions {
		return model.CIWriteYes, nil
	}

	return model.CIWriteNo, nil
}

// assigneesRead is the answer of the read of an issue that names its author and assignees.
type assigneesRead struct {
	User      userAnswer   `json:"user"`
	Assignees []userAnswer `json:"assignees"`
	// OriginalAuthor is set on an imported issue or pull request, which is never of a listed account.
	OriginalAuthor string `json:"original_author"`
}

// IssueAssignees returns the logins that hold an issue. An empty repo is the repository of the forge.
func (f *Forge) IssueAssignees(ctx context.Context, repo string, number int) ([]string, error) {
	path, err := f.issuePath(repo, number)
	if err != nil {
		return nil, err
	}

	var issue assigneesRead
	if err := getJSON(ctx, f, path, nil, "the assignees of #"+strconv.Itoa(number), &issue); err != nil {
		return nil, err
	}

	logins := []string{}
	for _, one := range issue.Assignees {
		logins = append(logins, one.Login)
	}

	return logins, nil
}

// issuePath is the path of an issue of repo, or of the repository of the forge when repo is empty.
func (f *Forge) issuePath(repo string, number int) (string, error) {
	if repo == "" {
		return f.repoPath("issues/" + strconv.Itoa(number)), nil
	}

	owner, name, ok := model.SplitRepo(repo)
	if !ok {
		return "", forge.Refuse("the repository %q must be written owner/name", repo)
	}

	return "repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name) + "/issues/" + strconv.Itoa(number), nil
}

// StackID is empty, because the instance has no native stacks. It still reads the pull request, so a pull request that does not exist is an error.
func (f *Forge) StackID(ctx context.Context, pr int) (string, error) {
	_, err := f.readPull(ctx, pr)

	return "", err
}

// holds reports whether the instance answers 2xx to a read, and false when it answers 404. Any other failure is an error.
func (f *Forge) holds(ctx context.Context, path, what string) (bool, error) {
	_, err := f.call(ctx, methodGet, path, nil, nil)

	switch {
	case err == nil:
		return true, nil
	case isMissing(err):
		return false, nil
	}

	return false, forge.Refusal("cannot read "+what, err)
}

// Association returns the author of an issue or a pull request and how the account stands to the repository: owner, member of the owner organization, collaborator, or none.
// The project never lists the author of an imported one.
// The instance has no such field, so each answer comes from the account of the owner and two membership reads. A failed read is an error, never none.
func (f *Forge) Association(ctx context.Context, number int) (model.Authored, error) {
	var issue assigneesRead
	if err := getJSON(ctx, f, f.repoPath("issues/"+strconv.Itoa(number)), nil, "the author of #"+strconv.Itoa(number), &issue); err != nil {
		return model.Authored{}, err
	}

	if issue.User.Login == "" {
		return model.Authored{}, forge.Refuse("cannot read the author of #%d: the answer holds none", number)
	}

	association, err := f.associationOf(ctx, issue.User.Login)
	if err != nil {
		return model.Authored{}, err
	}

	account := issue.author()

	return model.Authored{Number: number, Association: association, Account: account, Listed: f.trusted.Lists(account)}, nil
}

// author is the account that wrote the issue, or none for an imported issue.
func (a assigneesRead) author() model.Account {
	if a.OriginalAuthor != "" {
		return model.Account{}
	}

	return model.Account(a.User)
}

// associationOf returns how the account stands to the repository: the owner, else a member of the owner organization, a collaborator, or none.
func (f *Forge) associationOf(ctx context.Context, login string) (model.Association, error) {
	if strings.EqualFold(login, f.owner) {
		return model.AssociationOwner, nil
	}

	return f.standing(ctx, login)
}

// standing asks if the account is a member of the organization of the owner, then if it is a collaborator of the repository.
func (f *Forge) standing(ctx context.Context, login string) (model.Association, error) {
	for _, ask := range []struct {
		path string
		as   model.Association
	}{
		{"orgs/" + url.PathEscape(f.owner) + "/members/" + url.PathEscape(login), model.AssociationMember},
		{f.repoPath("collaborators/" + url.PathEscape(login)), model.AssociationCollaborator},
	} {
		yes, err := f.holds(ctx, ask.path, "how "+login+" stands to the repository")
		if err != nil {
			return "", err
		}

		if yes {
			return ask.as, nil
		}
	}

	return model.AssociationNone, nil
}

// statusForbidden, statusNoMethod and statusUnprocessable are the answers of the resolve route that need a name, beside statusNotFound.
const (
	statusForbidden     = 403
	statusNoMethod      = 405
	statusUnprocessable = 422
)

// resolveAnswer is the answer of the resolve route: the root comment of the conversation, with the account that resolved it.
type resolveAnswer struct {
	ID       int64         `json:"id"`
	Resolver resolverField `json:"resolver"`
}

// ResolveThread resolves the conversation of a pull request whose root comment has the id thread. It reads the threads first, so an id that is no thread of the pull request writes nothing,
// and a thread that is resolved already gives changed false and writes nothing. The answer must name the root comment as the thread and carry a resolver.
// A 403 and a 422 are refusals that name the cause. A 404 or 405 is no capability only when the thread still exists, which means the instance has no route.
func (f *Forge) ResolveThread(ctx context.Context, pr int, thread string) (changed bool, err error) {
	open, err := f.openThread(ctx, pr, thread)
	if err != nil || !open {
		return false, err
	}

	answer, err := f.call(ctx, methodPost, f.repoPath("pulls/comments/"+thread+"/resolve"), nil, nil)
	if err != nil {
		return false, f.resolveRefusal(ctx, pr, thread, err)
	}

	if err := checkResolved(answer, thread); err != nil {
		return false, err
	}

	return true, nil
}

// openThread reads the threads of the pull request and reports whether the thread is open. A thread that the pull request lacks is a refusal.
func (f *Forge) openThread(ctx context.Context, pr int, thread string) (bool, error) {
	threads, err := f.ReviewThreads(ctx, pr)
	if err != nil {
		return false, err
	}

	for _, known := range threads {
		if known.ID == thread {
			return !known.Resolved, nil
		}
	}

	return false, forge.Refuse("pull request %d has no review thread %s", pr, thread)
}

// resolveRefusal maps the failure of the resolve route to a refusal that names the cause.
func (f *Forge) resolveRefusal(ctx context.Context, pr int, thread string, err error) error {
	switch {
	case answered(err, statusForbidden):
		return forge.Refusal("cannot resolve thread "+thread+" of pull request "+strconv.Itoa(pr)+": the account has no permission to resolve it", err)
	case answered(err, statusUnprocessable):
		return forge.Refusal("cannot resolve thread "+thread+" of pull request "+strconv.Itoa(pr)+": the comment is no code comment", err)
	case answered(err, statusNotFound), answered(err, statusNoMethod):
		return f.routeAbsent(ctx, pr, thread, err)
	}

	return refuseWrite(err, "cannot resolve thread "+thread+" of pull request "+strconv.Itoa(pr))
}

// routeAbsent tells a missing route from a thread that is gone: the route is absent only when a second read still shows the thread.
func (f *Forge) routeAbsent(ctx context.Context, pr int, thread string, err error) error {
	if _, again := f.openThread(ctx, pr, thread); again != nil {
		return forge.Refusal("cannot resolve thread "+thread+" of pull request "+strconv.Itoa(pr)+": the thread no longer exists", again)
	}

	return forge.NoCapability(forge.AbilityThreadResolve, "the instance has no route to resolve a conversation: "+err.Error())
}

// checkResolved refuses an answer that does not name the thread as its comment or has no resolver.
func checkResolved(answer reply, thread string) error {
	var root resolveAnswer
	if err := decodeAnswer(answer, "the answer of the resolve route", &root); err != nil {
		return err
	}

	if strconv.FormatInt(root.ID, 10) != thread || root.Resolver.Login == "" {
		return forge.Refuse("the instance answered the resolve of thread %s with comment %d and resolver %q; the thread is not known to be resolved", thread, root.ID, root.Resolver.Login)
	}

	return nil
}
