package forgejo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// The states of a pull request in a list, as the engine asks for them.
const (
	stateOpen   = "open"
	stateClosed = "closed"
	stateMerged = "merged"
	stateAll    = "all"
)

// userAnswer is a user of the instance. The same shape is the account of the view that gh prints.
type userAnswer struct {
	Login string `json:"login"`
	ID    int64  `json:"id"`
}

// viewAccount is the author of a pull request in the view, with the number of the account under the name that model.Account reads.
type viewAccount struct {
	Login string `json:"login"`
	ID    int64  `json:"databaseId"`
}

// labelAnswer is a label of a pull request.
type labelAnswer struct {
	Name string `json:"name"`
}

// refAnswer is the head or the base of a pull request.
type refAnswer struct {
	Ref string `json:"ref"`
	SHA string `json:"sha"`
	// RepoID is the repository that holds the branch. Nil means the instance sent none.
	RepoID *int64 `json:"repo_id"`
}

// pullAnswer is one pull request as the instance prints it. A nil Draft, Mergeable, MergedAt or ClosedAt means the instance sent null or no field.
type pullAnswer struct {
	Number       int           `json:"number"`
	Title        string        `json:"title"`
	Body         string        `json:"body"`
	State        string        `json:"state"`
	Merged       bool          `json:"merged"`
	MergedAt     *string       `json:"merged_at"`
	ClosedAt     *string       `json:"closed_at"`
	UpdatedAt    string        `json:"updated_at"`
	Mergeable    *bool         `json:"mergeable"`
	Draft        *bool         `json:"draft"`
	ChangedFiles *int          `json:"changed_files"`
	User         userAnswer    `json:"user"`
	Assignees    []userAnswer  `json:"assignees"`
	Labels       []labelAnswer `json:"labels"`
	Reviewers    []userAnswer  `json:"requested_reviewers"`
	Head         refAnswer     `json:"head"`
	Base         refAnswer     `json:"base"`

	// owner is the login that owns the repository, set by the reader. An author with that login stands as the owner.
	owner string
}

// stateWord is the state as gh names it: MERGED for a merged pull request, else OPEN or CLOSED.
func (a pullAnswer) stateWord() string {
	if a.Merged {
		return "MERGED"
	}

	return strings.ToUpper(a.State)
}

// crossRepository is true when the head and the base are in two repositories, and nil when the instance did not name both.
func (a pullAnswer) crossRepository() *bool {
	if a.Head.RepoID == nil || a.Base.RepoID == nil {
		return nil
	}

	return ptr(*a.Head.RepoID != *a.Base.RepoID)
}

// mergeableWord is the mergeable answer as gh names it. A pull request that the instance has not checked yet is UNKNOWN.
func (a pullAnswer) mergeableWord() string {
	switch {
	case a.Mergeable == nil:
		return "UNKNOWN"
	case *a.Mergeable:
		return "MERGEABLE"
	default:
		return "CONFLICTING"
	}
}

// association is how the author stands to the repository. Only the owner is known without more calls; any other author is left empty, which counts as foreign.
func (a pullAnswer) association() string {
	if strings.EqualFold(a.User.Login, a.owner) {
		return string(model.AssociationOwner)
	}

	return ""
}

// some returns a pointer to text, or nil for empty text.
func some(text string) *string {
	if text == "" {
		return nil
	}

	return &text
}

// viewComment and viewReview are the conversation comment and the review as the view of gh prints them.
type (
	viewComment struct {
		Author    userAnswer `json:"author"`
		Body      string     `json:"body"`
		CreatedAt *string    `json:"createdAt"`
	}
	viewReview struct {
		Author      userAnswer `json:"author"`
		Body        string     `json:"body"`
		State       string     `json:"state"`
		SubmittedAt *string    `json:"submittedAt"`
	}
)

// viewFile, viewAuthor and viewCommit are the changed file and the commit as the view of gh prints them.
type (
	viewFile struct {
		Path string `json:"path"`
	}
	viewAuthor struct {
		Email string `json:"email"`
		Login string `json:"login"`
	}
	viewCommit struct {
		Oid             string       `json:"oid"`
		MessageHeadline string       `json:"messageHeadline"`
		MessageBody     string       `json:"messageBody"`
		CommittedDate   string       `json:"committedDate"`
		Authors         []viewAuthor `json:"authors"`
	}
)

// viewAnswer is the view of gh in the shape that model.PullRequest decodes. A nil field is one that the caller did not ask for.
type viewAnswer struct {
	Number            *int           `json:"number,omitempty"`
	Title             *string        `json:"title,omitempty"`
	Body              *string        `json:"body,omitempty"`
	State             *string        `json:"state,omitempty"`
	Mergeable         *string        `json:"mergeable,omitempty"`
	IsDraft           *bool          `json:"isDraft,omitempty"`
	BaseRefName       *string        `json:"baseRefName,omitempty"`
	HeadRefName       *string        `json:"headRefName,omitempty"`
	HeadRefOid        *string        `json:"headRefOid,omitempty"`
	IsCrossRepository *bool          `json:"isCrossRepository,omitempty"`
	MergedAt          *string        `json:"mergedAt,omitempty"`
	ClosedAt          *string        `json:"closedAt,omitempty"`
	UpdatedAt         *string        `json:"updatedAt,omitempty"`
	Author            *viewAccount   `json:"author,omitempty"`
	AuthorAssociation *string        `json:"authorAssociation,omitempty"`
	Assignees         *[]userAnswer  `json:"assignees,omitempty"`
	Labels            *[]labelAnswer `json:"labels,omitempty"`
	ReviewRequests    *[]userAnswer  `json:"reviewRequests,omitempty"`
	Comments          *[]viewComment `json:"comments,omitempty"`
	Reviews           *[]viewReview  `json:"reviews,omitempty"`
	Files             *[]viewFile    `json:"files,omitempty"`
	Commits           *[]viewCommit  `json:"commits,omitempty"`
}

// crossField is the field that tells whether the head of a pull request is in another repository.
const crossField = "isCrossRepository"

// setter copies one field of a pull request into the view.
type setter func(view *viewAnswer, a pullAnswer)

// setters returns the fields of the view that one read of the pull request gives, each with the function that fills it.
func setters() map[string]setter {
	known := map[string]setter{
		"number":            func(v *viewAnswer, a pullAnswer) { v.Number = ptr(a.Number) },
		fieldTitle:          func(v *viewAnswer, a pullAnswer) { v.Title = ptr(a.Title) },
		fieldBody:           func(v *viewAnswer, a pullAnswer) { v.Body = ptr(a.Body) },
		fieldState:          func(v *viewAnswer, a pullAnswer) { v.State = some(a.stateWord()) },
		"mergeable":         func(v *viewAnswer, a pullAnswer) { v.Mergeable = ptr(a.mergeableWord()) },
		"isDraft":           func(v *viewAnswer, a pullAnswer) { v.IsDraft = a.Draft },
		"baseRefName":       func(v *viewAnswer, a pullAnswer) { v.BaseRefName = some(a.Base.Ref) },
		fieldAuthor:         func(v *viewAnswer, a pullAnswer) { v.Author = ptr(viewAccount(a.User)) },
		"authorAssociation": func(v *viewAnswer, a pullAnswer) { v.AuthorAssociation = ptr(a.association()) },
	}

	maps.Copy(known, headSetters())
	maps.Copy(known, listSetters())

	return known
}

// headSetters are the setters of the fields about the head and the times of a pull request.
func headSetters() map[string]setter {
	return map[string]setter{
		"headRefName": func(v *viewAnswer, a pullAnswer) { v.HeadRefName = some(a.Head.Ref) },
		"headRefOid":  func(v *viewAnswer, a pullAnswer) { v.HeadRefOid = some(a.Head.SHA) },
		crossField:    func(v *viewAnswer, a pullAnswer) { v.IsCrossRepository = a.crossRepository() },
		"mergedAt":    func(v *viewAnswer, a pullAnswer) { v.MergedAt = a.MergedAt },
		"closedAt":    func(v *viewAnswer, a pullAnswer) { v.ClosedAt = a.ClosedAt },
		"updatedAt":   func(v *viewAnswer, a pullAnswer) { v.UpdatedAt = ptr(a.UpdatedAt) },
	}
}

// listSetters are the setters of the fields that hold a list. A list that the instance sent empty stays empty, and a missing one stays missing.
func listSetters() map[string]setter {
	return map[string]setter{
		"assignees":      func(v *viewAnswer, a pullAnswer) { v.Assignees = keep(a.Assignees) },
		"labels":         func(v *viewAnswer, a pullAnswer) { v.Labels = keep(a.Labels) },
		"reviewRequests": func(v *viewAnswer, a pullAnswer) { v.ReviewRequests = keep(a.Reviewers) },
	}
}

// keep returns a pointer to a copy of the list, or nil when the instance sent no list. A typed read refuses a missing list.
func keep[T any](list []T) *[]T {
	if list == nil {
		return nil
	}

	return ptr(slices.Clone(list))
}

// ptr returns a pointer to a copy of the value.
func ptr[T any](value T) *T { return &value }

// isDraft is the draft flag, false when the instance sends none. A typed read of one pull request refuses a missing flag; a list does not.
func (a pullAnswer) isDraft() bool { return a.Draft != nil && *a.Draft }

// extra adds one field that needs a call of its own to the view.
type extra func(f *Forge, ctx context.Context, view *viewAnswer, pr int) error

// extraFields are the fields of the view that need a call of their own, each with the method that adds it.
func extraFields() map[string]extra {
	return map[string]extra{"comments": (*Forge).addComments, "reviews": (*Forge).addReviews, "files": (*Forge).addFiles, "commits": (*Forge).addCommits}
}

// checkFields refuses a field that this forge cannot give, with the cause forge.ErrNoCapability. A field that needs a call is refused unless extras is true, so a list read refuses it.
func checkFields(fields []string, extras bool) error {
	known, more := setters(), extraFields()

	for _, name := range fields {
		_, plain := known[name]
		_, needsCall := more[name]

		if plain || extras && needsCall {
			continue
		}

		return forge.Refusal(fmt.Sprintf("the forgejo forge cannot give the pull request field %q", name), &model.MissingAbility{Ability: "the pull request field " + name})
	}

	return nil
}

// plainView builds the view of the fields that one read of the pull request gives. A field that needs a call of its own is left out.
func plainView(a pullAnswer, fields []string) viewAnswer {
	var view viewAnswer

	known := setters()

	for _, name := range fields {
		if set, plain := known[name]; plain {
			set(&view, a)
		}
	}

	return view
}

// addExtras adds each named field that needs a call of its own.
func (f *Forge) addExtras(ctx context.Context, view *viewAnswer, pr int, fields []string) error {
	known := extraFields()

	for _, name := range fields {
		add, needsCall := known[name]
		if !needsCall {
			continue
		}

		if err := add(f, ctx, view, pr); err != nil {
			return err
		}
	}

	return nil
}

// addComments adds the conversation comments of the pull request.
func (f *Forge) addComments(ctx context.Context, view *viewAnswer, pr int) error {
	comments, err := f.conversation(ctx, pr)
	view.Comments = &comments

	return err
}

// addReviews adds the reviews of the pull request, and drops the requests that a review answers.
func (f *Forge) addReviews(ctx context.Context, view *viewAnswer, pr int) error {
	reviews, err := f.reviewRows(ctx, pr)
	view.Reviews = &reviews
	view.ReviewRequests = unanswered(view.ReviewRequests, reviews)

	return err
}

// addFiles adds the files that the pull request changes.
func (f *Forge) addFiles(ctx context.Context, view *viewAnswer, pr int) error {
	names, err := f.pullFiles(ctx, pr)

	files := make([]viewFile, len(names))
	for i, name := range names {
		files[i].Path = name
	}

	view.Files = &files

	return err
}

// addCommits adds the commits of the pull request, oldest first.
func (f *Forge) addCommits(ctx context.Context, view *viewAnswer, pr int) error {
	rows, err := f.commits(ctx, pr)

	commits := make([]viewCommit, len(rows))
	for i, row := range rows {
		commits[i] = row.view()
	}

	view.Commits = &commits

	return err
}

// unanswered drops the requests for a review that the account already answered with a submitted review, as a review clears its request on GitHub.
func unanswered(requests *[]userAnswer, reviews []viewReview) *[]userAnswer {
	if requests == nil {
		return nil
	}

	open := slices.DeleteFunc(slices.Clone(*requests), func(asked userAnswer) bool {
		return slices.ContainsFunc(reviews, func(done viewReview) bool { return done.Author.Login == asked.Login })
	})

	return &open
}

// decodeAs turns a view into the types of the model, which only a decode can fill. A view that cannot be written or read is an error.
func decodeAs[T any](what string, view any, out *T) error {
	data, err := json.Marshal(view)
	decoded, decodeErr := model.Decode[T](what, string(data))
	*out = decoded

	return errors.Join(err, decodeErr)
}

// readPull reads one pull request.
func (f *Forge) readPull(ctx context.Context, pr int) (pullAnswer, error) {
	var answer pullAnswer

	if err := getJSON(ctx, f, f.repoPath("pulls/"+strconv.Itoa(pr)), nil, "pull request "+strconv.Itoa(pr), &answer); err != nil {
		return answer, err
	}

	answer.owner = f.owner

	return answer, nil
}

// PRView returns the named fields of one pull request. A field not named is zero. The fields comments, reviews, files and commits take a call each.
func (f *Forge) PRView(ctx context.Context, pr int, fields ...string) (model.PullRequest, error) {
	if err := checkFields(fields, true); err != nil {
		return model.PullRequest{}, err
	}

	answer, err := f.readPull(ctx, pr)
	if err != nil {
		return model.PullRequest{}, err
	}

	view := plainView(answer, fields)
	if err := f.addExtras(ctx, &view, pr, fields); err != nil {
		return model.PullRequest{}, err
	}

	var pull model.PullRequest

	err = decodeAs("the view of pull request "+strconv.Itoa(pr), view, &pull)

	return pull, err
}

// PullRead returns the state, head commit, base branch, author, assignees, draft flag, labels, linked issues and reviewers of one pull request.
// A read with no state, head, base, draft flag, label list or assignee list is refused.
func (f *Forge) PullRead(ctx context.Context, pr int) (model.PullFacts, error) {
	view, err := f.PRView(ctx, pr, "number", fieldState, "headRefOid", "baseRefName", fieldAuthor, "assignees", "isDraft", "labels", fieldBody, "reviews", "reviewRequests")
	if err != nil {
		return model.PullFacts{}, err
	}

	return view.Read(pr)
}

// listRequest is what a PRList call asks for, in the flags of gh.
type listRequest struct {
	state  string
	head   string
	base   string
	author string
	search string
	label  string
	fields []string
}

// parseList reads the flags of gh pr list. A flag that this forge does not translate is refused, never ignored.
func parseList(args []string) (listRequest, error) {
	req := listRequest{state: stateOpen}

	var fields string

	targets := map[string]*string{"--state": &req.state, "--head": &req.head, "--base": &req.base, "--author": &req.author, "--search": &req.search, "--label": &req.label, "--json": &fields}

	if err := readFlags(args, targets); err != nil {
		return req, err
	}

	req.fields = strings.Split(fields, ",")

	return req, req.check(fields)
}

// readFlags sets the target of each flag to the value that follows it.
func readFlags(args []string, targets map[string]*string) error {
	for i := 0; i < len(args); i += 2 {
		target, known := targets[args[i]]

		switch {
		case !known:
			return forge.Refuse("the forgejo forge does not translate the pull request list flag %q", args[i])
		case i+1 >= len(args):
			return forge.Refuse("the pull request list flag %s needs a value", args[i])
		}

		*target = args[i+1]
	}

	return nil
}

// check refuses a state that gh does not know, a list with no --json and a field that this forge cannot give.
func (r listRequest) check(fields string) error {
	if !slices.Contains([]string{stateOpen, stateClosed, stateMerged, stateAll}, r.state) {
		return forge.Refuse("the pull request list state %q is not open, closed, merged or all", r.state)
	}

	if fields == "" {
		return forge.Refuse("the pull request list must name the fields with --json")
	}

	return checkFields(r.fields, false)
}

// serverState is the state that the list call sends: the instance has no merged state, so merged pull requests are read from the closed ones.
func (r listRequest) serverState() string {
	if r.state == stateMerged {
		return stateClosed
	}

	return r.state
}

// agrees is true when no value was asked for or the value is the one asked for.
func agrees(want, got string) bool { return want == "" || want == got }

// matches is true when the pull request is one that the request asks for.
func (r listRequest) matches(a pullAnswer) bool {
	return r.inState(a) && agrees(r.head, a.Head.Ref) && agrees(r.base, a.Base.Ref) &&
		(r.author == "" || strings.EqualFold(r.author, a.User.Login)) && r.hasLabel(a) && r.finds(a)
}

// inState is true when the state of the pull request is the asked state.
func (r listRequest) inState(a pullAnswer) bool {
	switch r.state {
	case stateOpen:
		return a.State == stateOpen
	case stateClosed:
		return a.State == stateClosed && !a.Merged
	case stateMerged:
		return a.Merged
	default:
		return true
	}
}

// hasLabel is true when no label was asked for or the pull request has it.
func (r listRequest) hasLabel(a pullAnswer) bool {
	return r.label == "" || slices.ContainsFunc(a.Labels, func(l labelAnswer) bool { return l.Name == r.label })
}

// finds is true when every search word is in the title or the body of the pull request. A qualifier such as in:title,body is not a word.
func (r listRequest) finds(a pullAnswer) bool {
	text := strings.ToLower(a.Title + "\n" + a.Body)

	for _, word := range strings.Fields(strings.ToLower(r.search)) {
		if !strings.Contains(word, ":") && !strings.Contains(text, word) {
			return false
		}
	}

	return true
}

// pulls reads every pull request of the server state, with the owner set.
func (f *Forge) pulls(ctx context.Context, state string) ([]pullAnswer, error) {
	rows, err := getPages[pullAnswer](ctx, f, f.repoPath("pulls"), map[string][]string{fieldState: {state}}, "the pull requests")
	if err != nil {
		return nil, err
	}

	for i := range rows {
		rows[i].owner = f.owner
	}

	return rows, nil
}

// list returns the pull requests that the request asks for, each with the fields of the request.
func (f *Forge) list(ctx context.Context, req listRequest) ([]model.PullRequest, error) {
	rows, err := f.pulls(ctx, req.serverState())
	if err != nil {
		return nil, err
	}

	views := []viewAnswer{}

	for _, row := range rows {
		if req.matches(row) {
			views = append(views, plainView(row, req.fields))
		}
	}

	var pulls []model.PullRequest

	err = decodeAs("the pull request list", views, &pulls)

	return pulls, err
}

// PRList lists the pull requests that the flags of gh ask for. A list that fills the limit may be cut off and is refused. A limit below one asks for no limit.
func (f *Forge) PRList(ctx context.Context, limit int, args ...string) ([]model.PullRequest, error) {
	req, err := parseList(args)
	if err != nil {
		return nil, err
	}

	rows, err := f.list(ctx, req)
	if err != nil {
		return nil, err
	}

	if limit > 0 && len(rows) >= limit {
		return nil, forge.Refuse("the pull request list returned %d of a limit of %d, so it may be cut off (%s). Raise the limit.", len(rows), limit, strings.Join(args, " "))
	}

	return rows, nil
}

// historyFields are the fields of a pull request in the history reads.
func historyFields() []string {
	return []string{"number", fieldTitle, fieldBody, fieldState, "headRefName", "baseRefName", "mergedAt", "closedAt", fieldAuthor, "authorAssociation", crossField}
}

// BranchPulls lists the pull requests in every state whose head is the branch.
func (f *Forge) BranchPulls(ctx context.Context, branch string) ([]model.PullRequest, error) {
	return f.history(ctx, listRequest{state: stateAll, head: branch, fields: historyFields()})
}

// history lists the pull requests that the request asks for and marks each one whose author the project lists.
func (f *Forge) history(ctx context.Context, req listRequest) ([]model.PullRequest, error) {
	listed, err := f.listable(ctx)
	if err != nil {
		return nil, err
	}

	pulls, err := f.list(ctx, req)
	for i := range pulls {
		pulls[i].Listed = listed.Lists(pulls[i].Author)
	}

	return pulls, err
}

// SearchPulls lists the pull requests in every state whose title or body holds every word.
func (f *Forge) SearchPulls(ctx context.Context, words string) ([]model.PullRequest, error) {
	return f.history(ctx, listRequest{state: stateAll, search: words, fields: historyFields()})
}

// OpenPulls lists the open pull requests of the base branch, or every open pull request when base is empty. A pull request with no number, head branch or base branch is a hole.
// The list holds every pull request, holes included, and the error joins one *model.IncompletePull for each hole.
func (f *Forge) OpenPulls(ctx context.Context, base string) ([]model.OpenPull, error) {
	rows, err := f.pulls(ctx, stateOpen)
	if err != nil {
		return nil, err
	}

	listed, err := f.listable(ctx)
	if err != nil {
		return nil, err
	}

	return openRows(rows, base, listed)
}

// openRows returns the typed rows of the base branch, holes included, and an error that joins one *model.IncompletePull for each hole.
func openRows(rows []pullAnswer, base string, listed model.TrustedAuthors) ([]model.OpenPull, error) {
	pulls := []model.OpenPull{}

	var holes []error

	for _, row := range rows {
		if !agrees(base, row.Base.Ref) {
			continue
		}

		open := row.open(listed)
		pulls = append(pulls, open)
		holes = append(holes, open.Check())
	}

	return pulls, errors.Join(holes...)
}

// open is the typed row of the list read. The review decision is empty: the instance shows none.
func (a pullAnswer) open(listed model.TrustedAuthors) model.OpenPull {
	open := model.OpenPull{
		Number: a.Number, Branch: a.Head.Ref, Base: a.Base.Ref, Author: a.User.Login,
		Draft: a.isDraft(), Title: a.Title, Association: model.Association(a.association()), CrossRepository: a.crossRepository(), Listed: listed.Lists(model.Account(a.User)),
	}

	for _, one := range a.Labels {
		open.Labels = append(open.Labels, one.Name)
	}

	return open
}

// signature is the address and the time that git holds for the author or the committer of a commit.
type signature struct {
	Email string `json:"email"`
	Date  string `json:"date"`
}

// commitRow is one commit of a pull request. Author and Committer are the accounts of the instance, with an empty login when no account has the address.
type commitRow struct {
	SHA       string     `json:"sha"`
	Author    userAnswer `json:"author"`
	Committer userAnswer `json:"committer"`
	Parents   []struct {
		SHA string `json:"sha"`
	} `json:"parents"`
	Commit struct {
		Message   string    `json:"message"`
		Author    signature `json:"author"`
		Committer signature `json:"committer"`
	} `json:"commit"`
}

// view is the commit as the view of gh prints it. The headline is the first line of the message, and the body is the rest.
func (r commitRow) view() viewCommit {
	headline, body, _ := strings.Cut(r.Commit.Message, "\n")

	return viewCommit{
		Oid: r.SHA, MessageHeadline: headline, MessageBody: strings.TrimSpace(body), CommittedDate: r.Commit.Committer.Date,
		Authors: []viewAuthor{{Email: r.Commit.Author.Email, Login: r.Author.Login}},
	}
}

// commits reads every commit of a pull request, oldest first.
func (f *Forge) commits(ctx context.Context, pr int) ([]commitRow, error) {
	return getPages[commitRow](ctx, f, f.repoPath("pulls/"+strconv.Itoa(pr)+"/commits"), nil, "the commits of pull request "+strconv.Itoa(pr))
}

// totalHeader is the header that holds the count of the rows of a list.
const totalHeader = "X-Total-Count"

// PullCounts returns the count of the commits and of the changed files of a pull request. The commit count is the total that the instance reports, not the length of a page.
func (f *Forge) PullCounts(ctx context.Context, pr int) (int, int, error) {
	answer, err := f.readPull(ctx, pr)
	if err != nil {
		return 0, 0, err
	}

	path := f.repoPath("pulls/" + strconv.Itoa(pr) + "/commits")

	got, err := f.call(ctx, methodGet, path, map[string][]string{"limit": {"1"}}, nil)
	if err != nil {
		return 0, 0, forge.Refusal("cannot read the commits of pull request "+strconv.Itoa(pr), err)
	}

	commits, err := strconv.Atoi(got.header.Get(totalHeader))
	if err != nil || answer.ChangedFiles == nil {
		return 0, 0, forge.Refuse("cannot read the counts of pull request %d: the answer holds no total of commits or no count of files", pr)
	}

	return commits, *answer.ChangedFiles, nil
}

// Committers returns the committer of each commit of a pull request, in the order of the commits.
func (f *Forge) Committers(ctx context.Context, pr int) ([]model.Committer, error) {
	rows, err := f.commits(ctx, pr)
	if err != nil {
		return nil, err
	}

	out := make([]model.Committer, len(rows))
	for i, row := range rows {
		out[i] = model.Committer{Login: row.Committer.Login, Email: row.Commit.Committer.Email}
	}

	return out, nil
}
