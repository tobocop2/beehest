package model

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// NotAuthorError is the refusal of a body write because the pull request is not the work of the owner: its author is another login, or cannot be read.
// Reason is the whole text of the refusal.
type NotAuthorError struct {
	Reason string
}

func (e *NotAuthorError) Error() string { return e.Reason }

// Account is a GitHub user as gh prints it. Login is empty when gh sends none. ID is the number of the account, which stays when the login changes,
// and 0 when the read does not give it: gh pr view prints another id, and only a GraphQL read asks for the number.
type Account struct {
	Login string `json:"login"`
	ID    int64  `json:"databaseId"`
}

// NewPull is a draft pull request to open: the branch with the commits, the branch to merge into, the title and body, and the label. An empty Label adds none.
type NewPull struct {
	Head  string
	Base  string
	Title string
	Body  string
	Label string
}

// Tags is the labels and the milestone of an issue or a pull request. Milestone is the title, empty when the issue has none.
type Tags struct {
	Labels    []string
	Milestone string
}

// changedFile is one file a pull request changes.
type changedFile struct {
	Path string `json:"path"`
}

// label is a label on a pull request.
type label struct {
	Name string `json:"name"`
}

// commitAuthor is one author of a commit.
type commitAuthor struct {
	Email string `json:"email"`
	Login string `json:"login"`
}

// commit is one commit of a pull request, as gh pr view prints it.
type commit struct {
	Oid             string         `json:"oid"`
	MessageHeadline string         `json:"messageHeadline"`
	MessageBody     string         `json:"messageBody"`
	CommittedDate   string         `json:"committedDate"`
	Authors         []commitAuthor `json:"authors"`
}

// reviewRequest is a reviewer asked for a review: a user (Login) or a team (Name).
type reviewRequest struct {
	Login string `json:"login"`
	Name  string `json:"name"`
}

// repository is the repository a pull request branch lives in.
type repository struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// pullComment is a conversation comment as gh pr view prints it. Nil CreatedAt means gh sent null.
type pullComment struct {
	Author    Account `json:"author"`
	Body      string  `json:"body"`
	CreatedAt *string `json:"createdAt"`
}

// pullReview is a review as gh pr view prints it. Nil SubmittedAt means gh sent null, as for a draft review.
type pullReview struct {
	Author      Account     `json:"author"`
	Body        string      `json:"body"`
	State       ReviewState `json:"state"`
	SubmittedAt *string     `json:"submittedAt"`
}

// ClosingRefs is what one forge read tells about the issues a pull request closes: the issues the forge lists, the base branch of the pull request and the default branch of the repository.
// An empty BaseBranch or DefaultBranch means the answer held none, so a caller must not guess.
type ClosingRefs struct {
	BaseBranch    string
	DefaultBranch string
	Issues        []int
	// Elsewhere are the issues of other repositories that the pull request closes, as full references, sorted and without a repeat. The result is never nil.
	Elsewhere []IssueRef
}

// PullRequest holds the fields of gh pr list, gh pr view and the GraphQL list reads that beehest reads.
// A pointer field is one a gate decides on: nil means gh sent null or the call did not ask for it, so a gate must not read nil as false or empty.
type PullRequest struct {
	Number         int         `json:"number"`
	Title          string      `json:"title"`
	Body           string      `json:"body"`
	State          *string     `json:"state"`
	Mergeable      *string     `json:"mergeable"`
	IsDraft        *bool       `json:"isDraft"`
	BaseRefName    *string     `json:"baseRefName"`
	HeadRefName    *string     `json:"headRefName"`
	HeadRefOid     *string     `json:"headRefOid"`
	ReviewDecision *string     `json:"reviewDecision"`
	MergedAt       *string     `json:"mergedAt"`
	ClosedAt       *string     `json:"closedAt"`
	UpdatedAt      string      `json:"updatedAt"`
	HeadRepository *repository `json:"headRepository"`
	// CrossRepository is true when the head branch is in another repository than the base, such as a fork. The name of that branch then says nothing about a branch of this repository.
	CrossRepository *bool   `json:"isCrossRepository"`
	Author          Account `json:"author"`
	// AuthorAssociation is how the author stands to the repository. Only a GraphQL read gives it: gh pr list and gh pr view have no such field.
	AuthorAssociation Association `json:"authorAssociation"`
	// Listed is true when the project lists the author. No answer of a forge sets it.
	Listed         bool            `json:"-"`
	Assignees      []Account       `json:"assignees"`
	Labels         []label         `json:"labels"`
	Files          []changedFile   `json:"files"`
	Commits        []commit        `json:"commits"`
	Comments       []pullComment   `json:"comments"`
	Reviews        []pullReview    `json:"reviews"`
	ReviewRequests []reviewRequest `json:"reviewRequests"`
}

// ErrHeadUnknown is the error of a pull request whose answer does not say in which repository its head is.
var ErrHeadUnknown = errors.New("the forge did not give the repository of the head of the pull request")

// HeadHere is true when the head branch is in the repository of the base. An answer that leaves it out is an error that matches ErrHeadUnknown.
func (p PullRequest) HeadHere() (bool, error) {
	if p.CrossRepository == nil {
		return false, fmt.Errorf("%w: pull request %d", ErrHeadUnknown, p.Number)
	}

	return !*p.CrossRepository, nil
}

// HeadsHere returns the pull requests whose head branch is in the repository of the base, in the same order. One answer that leaves it out fails the whole list.
func HeadsHere(rows []PullRequest) ([]PullRequest, error) {
	var here []PullRequest

	for _, row := range rows {
		own, err := row.HeadHere()
		if err != nil {
			return nil, err
		}

		if own {
			here = append(here, row)
		}
	}

	return here, nil
}

// PullFacts is the typed read of one pull request: its number, state, head commit, base branch, author login and assignee logins,
// the draft flag, the label names, the issues that its body links in the order of the body, and the logins that reviewed it or were asked to.
// A label with no name reads as null.
type PullFacts struct {
	Number    int
	State     string
	Head      string
	Base      string
	Author    string
	Assignees []string
	Draft     bool
	Labels    []string
	Links     []IssueLink
	Reviewers []string
	// Unread names what a lenient read could not give: the assignee list, or a link of the body. A caller that needs it refuses the facts.
	Unread []string
	// Association is how the author of this pull request stands to the repository. The read of an item fills it from the same pull request, so a check of
	// the author and the facts never name two pull requests. It is empty when no read gave it.
	Association Association
	// Writer is the account of that author and Listed says whether the project lists it, both from the read that gave Association.
	Writer Account
	Listed bool
}

// Facts is the typed read of the view: a field the view lacks is empty. The links of the body are not read here, because a link can be refused: see Read.
func (p PullRequest) Facts() PullFacts {
	facts := PullFacts{Number: p.Number, State: Deref(p.State), Head: Deref(p.HeadRefOid), Base: Deref(p.BaseRefName), Author: p.Author.Login}
	if p.IsDraft != nil {
		facts.Draft = *p.IsDraft
	}

	facts.Assignees = logins(p.Assignees)
	facts.Labels = names(p.Labels)
	facts.Reviewers = append(authors(p.Reviews), requested(p.ReviewRequests)...)

	return facts
}

// logins lists the login of each account.
func logins(accounts []Account) []string {
	var out []string
	for _, who := range accounts {
		out = append(out, who.Login)
	}

	return out
}

// names lists the name of each label. A label with no name reads as the word null.
func names(tags []label) []string {
	var out []string
	for _, tag := range tags {
		out = append(out, OrNull(tag.Name))
	}

	return out
}

// authors lists the login of the author of each review.
func authors(reviews []pullReview) []string {
	var out []string
	for _, review := range reviews {
		out = append(out, review.Author.Login)
	}

	return out
}

// requested lists the login of each review request.
func requested(asks []reviewRequest) []string {
	var out []string
	for _, ask := range asks {
		out = append(out, ask.Login)
	}

	return out
}

// Read is the typed read of pull request number pr from a view of the fields number, state, headRefOid, baseRefName, author, assignees, isDraft, labels, body, reviews and reviewRequests.
// A read that lacks the state, the head, the base, the draft flag, the label list or the assignee list is an *IncompletePull, because a null would pass as an open, ready pull request that nobody holds.
// A body whose link names a number that is not an int is refused too.
func (p PullRequest) Read(pr int) (PullFacts, error) {
	facts := p.Facts()
	facts.Number = pr

	links, err := BodyLinks(p.Body)
	if err != nil {
		if hole := facts.incomplete(p.nullFields()); hole != nil {
			return facts, hole
		}

		return facts, &LinkError{Facts: facts, Cause: err}
	}

	facts.Links = links

	return facts, facts.incomplete(p.nullFields())
}

// WithoutListRefusals is a typed read as the merge needs it: a read that only lacks the draft flag, the label list or the assignee list, or whose body has a link
// that is not an int, gives the facts it did read and no error. The merge uses none of those. Any other refusal stays.
func WithoutListRefusals(facts PullFacts, err error) (PullFacts, error) {
	var (
		hole *IncompletePull
		link *LinkError
	)

	switch {
	case errors.As(err, &link):
		return link.Facts, nil
	case errors.As(err, &hole) && onlyListFields(hole.Missing):
		return hole.Facts, nil
	default:
		return facts, err
	}
}

// onlyListFields is true when every missing field is the draft flag, the label list or the assignee list.
func onlyListFields(missing []string) bool {
	for _, name := range missing {
		if !slices.Contains([]string{"draft", "labels", "assignees"}, name) {
			return false
		}
	}

	return true
}

// LinkError is the refusal of a read whose body has a link with a number that is not an int. Facts holds what the read did give, with no links.
type LinkError struct {
	Facts PullFacts
	Cause error
}

func (e *LinkError) Error() string { return e.Cause.Error() }

func (e *LinkError) Unwrap() error { return e.Cause }

// nullFields names the fields that the view gave as null and that a typed read needs: the draft flag, the label list and the assignee list.
func (p PullRequest) nullFields() []string {
	var nulls []string

	for _, field := range []struct {
		name string
		null bool
	}{{"draft", p.IsDraft == nil}, {"labels", p.Labels == nil}, {"assignees", p.Assignees == nil}} {
		if field.null {
			nulls = append(nulls, field.name)
		}
	}

	return nulls
}

// IncompletePull is the refusal of a typed read that lacks the state, the head, the base, the draft flag, the label list or the assignee list. Facts holds what the read did give, and Missing names each field it lacked.
type IncompletePull struct {
	Facts   PullFacts
	Missing []string
}

func (e *IncompletePull) Error() string {
	return "cannot read pull request " + strconv.Itoa(e.Facts.Number) + ": the read has no " + strings.Join(e.Missing, ", ")
}

// Check is nil when the facts hold a state, a head and a base. Else it is an IncompletePull that names each missing field.
func (f PullFacts) Check() error { return f.incomplete(nil) }

// incomplete is Check with the names of more fields that the read lacked. Those come after the state, head and base.
func (f PullFacts) incomplete(more []string) error {
	var missing []string

	for _, field := range []struct{ name, value string }{{"state", f.State}, {"head", f.Head}, {"base", f.Base}} {
		if field.value == "" {
			missing = append(missing, field.name)
		}
	}

	missing = append(missing, more...)
	if len(missing) == 0 {
		return nil
	}

	return &IncompletePull{Facts: f, Missing: missing}
}

// OpenPull is one open pull request as the typed list read gives it: its number, head branch, base branch, author login, draft state, title, label names and review decision.
// ReviewDecision is empty when the forge shows none.
type OpenPull struct {
	Number         int
	Branch         string
	Base           string
	Author         string
	Draft          bool
	Title          string
	Labels         []string
	ReviewDecision string
	// Association is how the author of the pull request stands to the repository. A list that does not give it leaves it empty, which counts as foreign.
	Association Association
	// CrossRepository is true when the head branch is in another repository than the base. Nil means that the list did not give it, and Check refuses that.
	CrossRepository *bool
	// Listed is true when the project lists the author.
	Listed bool
}

// MergedPull is a pull request merged into Base. Closing holds the issues it closes by keyword: "#12" for its repository, "owner/repo#12" for another.
type MergedPull struct {
	Number  int
	Base    string
	Closing []IssueRef
}

// Open is the typed read of a pull request of a list: a field the list lacks is empty.
func (p PullRequest) Open() OpenPull {
	open := OpenPull{
		Number: p.Number, Branch: Deref(p.HeadRefName), Base: Deref(p.BaseRefName), Author: p.Author.Login,
		Draft: p.IsDraft != nil && *p.IsDraft, Title: p.Title, ReviewDecision: Deref(p.ReviewDecision), Association: p.AuthorAssociation, CrossRepository: p.CrossRepository, Listed: p.Listed,
	}

	for _, one := range p.Labels {
		open.Labels = append(open.Labels, one.Name)
	}

	return open
}

// Check is nil when the pull request holds a number, a head branch, a base branch and the repository of its head. Else it is an IncompletePull that names each missing field.
// With no repository of the head it is ErrHeadUnknown, which is no IncompletePull, so a caller that goes on with incomplete rows stops for it.
func (p OpenPull) Check() error {
	if p.CrossRepository == nil {
		return fmt.Errorf("%w: pull request %d", ErrHeadUnknown, p.Number)
	}

	missing := p.missing()
	if len(missing) == 0 {
		return nil
	}

	return &IncompletePull{Facts: PullFacts{Number: p.Number, Base: p.Base}, Missing: missing}
}

// missing names each of the number, the head branch and the base branch that the pull request does not hold.
func (p OpenPull) missing() []string {
	var missing []string

	if p.Number < 1 {
		missing = append(missing, "number")
	}

	if p.Branch == "" {
		missing = append(missing, "branch")
	}

	if p.Base == "" {
		missing = append(missing, "base")
	}

	return missing
}

// PriorPull is one pull request of an item in any state. MergedAt is empty when it never merged; ClosingComment is the body of its last comment made at or before its close, empty for an open one.
// Foreign is true when another account than the owner wrote the pull request. ClosingForeign is true when another account wrote the closing comment.
type PriorPull struct {
	Number         int    `json:"number"`
	Title          string `json:"title"`
	State          string `json:"state"`
	Branch         string `json:"branch"`
	Base           string `json:"base"`
	MergedAt       string `json:"merged_at"`
	ClosingComment string `json:"closing_comment"`
	Foreign        bool   `json:"foreign"`
	ClosingForeign bool   `json:"-"`
}

// Committer is the committer of one commit of a pull request. A Login or an Email that the forge does not send is empty.
// The commit list of gh pr view names no committer, so the REST API supplies this one.
type Committer struct {
	Login string
	Email string
}

// ReviewState is the state gh reports for a review.
type ReviewState string

// The review states GitHub reports.
const (
	ReviewApproved         ReviewState = "APPROVED"
	ReviewChangesRequested ReviewState = "CHANGES_REQUESTED"
	ReviewCommented        ReviewState = "COMMENTED"
	ReviewDismissed        ReviewState = "DISMISSED"
	ReviewPending          ReviewState = "PENDING"
)

// ReviewEvent is what a review says when it is posted: approve, request changes or comment.
type ReviewEvent string

// The events of a posted review.
const (
	ReviewEventApprove        ReviewEvent = "approve"
	ReviewEventRequestChanges ReviewEvent = "request_changes"
	ReviewEventComment        ReviewEvent = "comment"
)

// ReviewEvents lists the events of a posted review.
func ReviewEvents() []ReviewEvent {
	return []ReviewEvent{ReviewEventApprove, ReviewEventRequestChanges, ReviewEventComment}
}

// NewReview is a review to post on pull request PR. SHA is the full commit id that the review stands for, and the forge attaches the review to that commit.
type NewReview struct {
	PR    int
	SHA   string
	Event ReviewEvent
	Body  string
}

// Review is one review of a pull request, as the REST API prints it. Nil SubmittedAt or Body means the API sent null.
type Review struct {
	User        Account     `json:"user"`
	State       ReviewState `json:"state"`
	SubmittedAt *string     `json:"submitted_at"`
	CommitID    string      `json:"commit_id"`
	Body        *string     `json:"body"`
	// AuthorAssociation is how the reviewer stands to the repository. A review with none counts as foreign, unless the project lists the reviewer.
	AuthorAssociation Association `json:"author_association"`
	// Listed is true when the project lists the reviewer. It makes the text own and lets an approval of the head count for the guard of the reviewed commit. It is no approval of own work. No answer of a forge sets it.
	Listed bool `json:"-"`
	// Aside is true when the setting MergeHolders of the project sets the review aside, so it does not hold the merge. No answer of a forge sets it.
	Aside bool `json:"-"`
}

// Comment is an inline or conversation comment, as the REST API prints it. Nil Line means the API sent null.
type Comment struct {
	// ID is the number that the forge gives the comment. Comments of one item rise with it, so a larger id is a later comment.
	ID           int64   `json:"id"`
	User         Account `json:"user"`
	Path         string  `json:"path"`
	Line         *int    `json:"line"`
	OriginalLine *int    `json:"original_line"`
	CreatedAt    string  `json:"created_at"`
	Body         string  `json:"body"`
	// AuthorAssociation is how the commenter stands to the repository. A comment with none counts as foreign, unless the project lists the commenter.
	AuthorAssociation Association `json:"author_association"`
	// Listed is true when the project lists the commenter. No answer of a forge sets it.
	Listed bool `json:"-"`
}

// ThreadComment is the first comment of a review thread: its author and its link. It holds no comment text.
type ThreadComment struct {
	Author Account
	URL    string `json:"url"`
}

// ReviewThread is an unresolved review thread. First is nil when the thread holds no comment.
type ReviewThread struct {
	Path  *string
	Line  *int
	First *ThreadComment
}

// ThreadNote is one comment of a review thread, with its text. Bot is true for a bot account. Association is how the author stands to the repository, and empty counts as foreign.
// Listed is true when the project lists the author. NoPush is true only when the forge says that the author cannot push to the repository.
type ThreadNote struct {
	Author      string
	Bot         bool
	Association Association
	Listed      bool
	NoPush      bool
	Text        string
	URL         string
	CreatedAt   string
}

// Thread is one review thread with its comments, the first one first. ID is the id that the forge resolves it by. Path is empty and Line is 0 when the forge names none.
// More is true when the thread holds more comments than the forge sent. Aside is true when the setting MergeHolders of the project sets the thread aside, so it does not hold the merge.
type Thread struct {
	ID       string
	Resolved bool
	Path     string
	Line     int
	More     bool
	Aside    bool
	Comments []ThreadNote
}

// Holds reports whether the thread holds the merge: it is open, and the project does not set it aside.
func (t Thread) Holds() bool { return !t.Resolved && !t.Aside }

// Review projects the thread to the row that the merge check reads: the locator and the first comment, with no text. A thread with no path or no line keeps null for it.
func (t Thread) Review() ReviewThread {
	row := ReviewThread{}
	if t.Path != "" {
		row.Path = &t.Path
	}

	if t.Line != 0 {
		row.Line = &t.Line
	}

	if len(t.Comments) > 0 {
		row.First = &ThreadComment{Author: Account{Login: t.Comments[0].Author}, URL: t.Comments[0].URL}
	}

	return row
}

// botSuffix ends the login of a bot account on both forges.
const botSuffix = "[bot]"

// IsBotLogin reports whether the login ends in [bot].
func IsBotLogin(login string) bool { return strings.HasSuffix(login, botSuffix) }

// LoginKey is the login without case and without a trailing [bot], so one name matches a bot on every read.
func LoginKey(login string) string { return strings.ToLower(strings.TrimSuffix(login, botSuffix)) }

const nullWord = "null"

// Where returns `<path>:<line> <author> <link>`, with null for a missing part.
func (t ReviewThread) Where() string {
	path, line, author, link := nullWord, nullWord, nullWord, nullWord
	if t.Path != nil {
		path = *t.Path
	}

	if t.Line != nil {
		line = strconv.Itoa(*t.Line)
	}

	if t.First != nil {
		author = OrNull(t.First.Author.Login)
		link = OrNull(t.First.URL)
	}

	return path + ":" + line + " " + author + " " + link
}

// Locator returns `line <line> <link>`, with null for a missing part. The path and the author are text that another account chose, so it leaves them out.
func (t ReviewThread) Locator() string {
	line, link := nullWord, nullWord
	if t.Line != nil {
		line = strconv.Itoa(*t.Line)
	}

	if t.First != nil {
		link = OrNull(t.First.URL)
	}

	return "line " + line + " " + link
}

// FirstRunes returns at most limit characters of text, cut at a character and never inside one.
func FirstRunes(text string, limit int) string {
	runes := []rune(text)

	return string(runes[:min(len(runes), limit)])
}

// shaWidth is how many characters of a commit id a change request shows.
const shaWidth = 9

// ChangeRequest is a change request that still stands.
type ChangeRequest struct {
	Login  string
	Commit string
}

// String returns `<login>@<first 9 characters of the commit id>`.
func (c ChangeRequest) String() string {
	return c.Login + "@" + string([]rune(c.Commit)[:min(len([]rune(c.Commit)), shaWidth)])
}

// JoinChangeRequests lists change requests separated by commas.
func JoinChangeRequests(requests []ChangeRequest) string {
	names := make([]string, len(requests))
	for i, request := range requests {
		names[i] = request.String()
	}

	return strings.Join(names, ",")
}

// CheckBucket is how gh judges one check.
type CheckBucket string

// The buckets a merge tells apart: a check that passed, one still running, one that skipped, one that failed and one that was canceled.
// The decoder keeps every bucket as text.
const (
	CheckPass     CheckBucket = "pass"
	CheckPending  CheckBucket = "pending"
	CheckSkipping CheckBucket = "skipping"
	CheckFail     CheckBucket = "fail"
	CheckCancel   CheckBucket = "cancel"
)

// Check is one check of a pull request. State is the raw text that the forge gives for the outcome, such as SUCCESS or failure. Bucket is the same outcome in the one vocabulary of both forges.
type Check struct {
	Name     string      `json:"name"`
	Bucket   CheckBucket `json:"bucket"`
	Workflow string      `json:"workflow"`
	Link     string      `json:"link"`
	State    string      `json:"state"`
	// Event is the event that started the run of the check. A commit status and the check of another app have none.
	Event string `json:"event"`
	// Required is true for a check that the forge requires for the merge.
	Required bool `json:"-"`
	// Cause is why a canceled run of the check counts as failed. It is empty for every other check.
	Cause CancelCause `json:"-"`
}

// CancelCause is why a canceled run counts as failed.
type CancelCause string

// The causes: the job reached its time limit, or nothing says why the run was canceled.
const (
	CancelTimeLimit CancelCause = "time limit"
	CancelUnread    CancelCause = "unread"
)

// HasEngineName reports whether the check is a bare status with a name that the engine posts. A check run names a workflow or a link, and the engine posts statuses with neither.
func (c Check) HasEngineName() bool {
	return c.Workflow == "" && c.Link == "" && slices.Contains(RequiredContexts(), c.Name)
}

// FromPull reports whether an event of a pull request started the check.
func (c Check) FromPull() bool {
	switch c.Event {
	case "pull_request", "pull_request_target", "pull_request_review", "pull_request_review_comment":
		return true
	}

	return false
}

// SearchKind is what a search looks for: issues or pull requests.
type SearchKind string

// The kinds a search takes. The values are the gh search subcommands.
const (
	SearchIssues SearchKind = "issues"
	SearchPulls  SearchKind = "prs"
)

// SearchRequest asks for the open items of one kind that involve a user and changed on or after Since.
// Since is an ISO date or time. A search that returns Limit rows may be cut off and is refused.
type SearchRequest struct {
	Kind     SearchKind
	Involves string
	Since    string
	Limit    int
}

// OrNull returns text, or the word null when text is empty, as jq prints a missing value.
func OrNull(text string) string {
	if text == "" {
		return nullWord
	}

	return text
}

// The contexts of the commit statuses that a base must require before a merge: the gate on the head, and the review of the head.
const (
	ContextGate   = "beehest/gate"
	ContextReview = "beehest/review"
)

// RequiredContexts lists the statuses that a base must require, in the order that a refusal names them.
func RequiredContexts() []string {
	return []string{ContextGate, ContextReview}
}

// StatusState is the state of a commit status. The values are the states that GitHub accepts.
type StatusState string

// The states a commit status takes.
const (
	StatusSuccess StatusState = "success"
	StatusFailure StatusState = "failure"
	StatusPending StatusState = "pending"
	StatusError   StatusState = "error"
)

// CommitStatus is one status of one commit: Context names the check, State says how it went, and SHA is the full commit id that it stands for.
// A status belongs to its commit, so a push to a branch leaves the new head with no status.
type CommitStatus struct {
	SHA         string      `json:"sha"`
	Context     string      `json:"context"`
	State       StatusState `json:"state"`
	Description string      `json:"description"`
}

// PostedStatus is a commit status as the forge holds it: the status, and the login of the account that posted it.
type PostedStatus struct {
	CommitStatus
	Creator string `json:"creator"`
}

// Protection is what a forge requires of a branch before a pull request merges into it: whether a pull request is required, the contexts of the statuses,
// the count of approvals, whether every review thread must be resolved, and whether a push dismisses the approvals of an older head.
// A forge that has no rule for threads reports ThreadResolution as false.
// The forge returns only the rules that apply to the base, so a ruleset that does not match it never reaches this type.
type Protection struct {
	PullRequest      bool
	RequiredStatuses []string
	Approvals        int
	ThreadResolution bool
	DismissStale     bool
}

// MergeBan is one rule of a forge that keeps a merge commit off a branch.
type MergeBan string

// The bans: the repository allows no merge commit, a rule of the branch requires a linear history, and a pull request rule of the branch lists other merge methods only.
const (
	MergeBanRepository MergeBan = "repository"
	MergeBanLinear     MergeBan = "linear-history"
	MergeBanMethods    MergeBan = "merge-methods"
)

// Missing names what the protection lacks, in the order of a refusal: a pull request rule, the statuses ContextGate and ContextReview, and, when reviewed is
// true, an approval count above 0 and the dismissal of stale approvals. A protection that lacks nothing returns nil.
func (p Protection) Missing(reviewed bool) []string {
	missing := p.missingBase()
	if reviewed {
		missing = append(missing, p.missingReview()...)
	}

	return missing
}

// missingBase lists the rules that every base needs: a pull request rule and the two statuses.
func (p Protection) missingBase() []string {
	var missing []string

	if !p.PullRequest {
		missing = append(missing, "a pull request")
	}

	for _, name := range RequiredContexts() {
		if !slices.Contains(p.RequiredStatuses, name) {
			missing = append(missing, name)
		}
	}

	return missing
}

// missingReview lists the rules that a base with a reviewer needs: an approval count above 0 and the dismissal of stale approvals.
func (p Protection) missingReview() []string {
	var missing []string

	if p.Approvals < 1 {
		missing = append(missing, "at least one approval")
	}

	if !p.DismissStale {
		missing = append(missing, "the dismissal of stale approvals")
	}

	return missing
}

// RemoteBranch is the branch of an item on the remote. Held is true when the next run of the item starts with the commits of the branch.
// Unread is true when the remote could not be read, and then nothing else but Branch is set.
type RemoteBranch struct {
	Branch string
	Found  bool
	SHA    string
	Held   bool
	Unread bool
}
