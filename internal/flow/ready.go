package flow

import (
	"context"
	"strings"

	"github.com/tobocop2/beehest/internal/ciruns"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/review"
)

// OpenRequest is what the pr_open step asks of the forge. The forge writes Body as given.
// Parent is the id of the item that this one depends on, or empty.
type OpenRequest struct {
	Title  string
	Body   string
	Base   string
	Parent string
}

// ReviewRequest is a review to post. Head is the full commit id that the workflow read, and the review is posted on that commit only.
// Key makes the post safe to repeat: the same key on the same pull request posts one review.
type ReviewRequest struct {
	Head  string
	Event model.ReviewEvent
	Key   string
	Text  string
}

// PullFeedback is what a pull request shows of its review: the threads with every comment, and the reviews. Number is 0 when the item has no pull request.
type PullFeedback struct {
	Number  int
	Threads []model.Thread
	Reviews []model.Review
}

// PullChecks is what a pull request shows of its CI: the checks and the commit statuses of its head. Number is 0 when the item has no pull request.
// Head is the commit that the read judged, and Moved is true when the head of the pull request after the read is another commit.
// Foreign is true when another account than the owner wrote the pull request.
// PosterKnown is true when the forge told who posted the status of each engine name that a row carries. Posted then lists the engine names that the engine's own account posted.
// When PosterKnown is false, a row is the engine's own by its name alone.
type PullChecks struct {
	Number      int
	Head        string
	Moved       bool
	Foreign     bool
	PosterKnown bool
	Posted      []string
	Rows        []model.Check
	// SkippedPass is true when the project accepts a head with only skipped checks.
	SkippedPass bool
}

// EditRequest is the new text of the open pull request of an item. An empty Title or Body leaves that part alone.
// ExpectTitle and ExpectBody are the text that the workflow read: a part whose text on the forge is neither the expected text nor the new text is refused.
type EditRequest struct {
	Title, Body             string
	ExpectTitle, ExpectBody string
}

// EditResult is what Edit did. Number is the pull request. Title and Body are the text on the pull request after the call, empty for a part that the request left alone.
// OldTitle and OldBody are the text that this call replaced, empty for a part that it did not write.
// Next to an error, a Title or a Body that is not empty is the text that stands on the pull request.
type EditResult struct {
	Number            int
	Changed           bool
	Title, Body       string
	OldTitle, OldBody string
}

// SameText compares two texts of a pull request with a line ending of CRLF read as LF, because the web editor of a forge can give a body with CRLF.
func SameText(a, b string) bool {
	return strings.ReplaceAll(a, "\r\n", "\n") == strings.ReplaceAll(b, "\r\n", "\n")
}

// TagRequest is the change of the labels and the milestone of an issue or a pull request. Number 0 is the open pull request of the item.
// Add and Remove are label names. An empty Milestone leaves the milestone alone. CopyFrom is the number of an issue or a pull request whose labels are added and whose milestone is set unless Milestone is given. 0 copies nothing.
type TagRequest struct {
	Number, CopyFrom int
	Add, Remove      []string
	Milestone        string
}

// TagResult is what Tag did. Number is the issue or pull request that it changed. Labels and Milestone are its state after the call.
// Added and Removed are the label names that this call wrote. OldMilestone is the title that this call replaced, empty when it wrote no milestone or the target had none.
type TagResult struct {
	Number         int
	Changed        bool
	Labels         []string
	Milestone      string
	Added, Removed []string
	OldMilestone   string
}

// OpenResult is the pull request that Open found or made. Stack is the id of its native stack, or empty when it is in none.
type OpenResult struct {
	Number  int
	Created bool
	Stack   string
}

// forge reads and writes the pull request of an item. A failed read is an error, never an empty standing.
type forge interface {
	// Comment adds a comment to the pull request pr of the project, or to the pull request of the item when pr is 0, and returns its number. The same key on the same pull request adds one comment.
	// An item with no pull request is an error when pr is 0. So is a project with no forge.
	Comment(ctx context.Context, project, item string, pr int, key, text string) (number int, err error)
	// Review posts one review on the pull request pr of the project, or on the pull request of the item when pr is 0, and returns its number. The same key on the same pull request posts one review.
	// A pull request that is not open, or whose head is not req.Head, is an error and posts nothing. A forge that cannot post reviews is an error that matches forge.ErrNoCapability.
	Review(ctx context.Context, project, item string, pr int, req ReviewRequest) (number int, err error)
	// Open finds the open pull request on the branch of the item, or opens a draft one, and makes its body and stack right. The same call again opens no second pull request.
	// A project with no forge, and a forge that cannot open pull requests, are errors.
	Open(ctx context.Context, project, item string, req OpenRequest) (OpenResult, error)
	pullReads
	conversation
	reviewThreads
	pullEdits
	pushes
	actionRuns
}

// pullReads reads the standing, the closing issues and the history of the pull requests of an item.
type pullReads interface {
	Pull(ctx context.Context, project, item string) (review.Standing, error)
	// ClosingIssues reads the issues that merging the pull request of the item closes, as the forge lists them: "#N" for an issue of the repository of the pull request,
	// "owner/repo#N" for an issue of another repository. Found is false when the item has no pull request yet. A project with no forge is an error that matches forge.ErrNoForge.
	ClosingIssues(ctx context.Context, project, item string) (issues []model.IssueRef, found bool, err error)
	// History lists the pull requests of the item in every state, each closed or merged one with its closing comment. A project with no forge has none.
	History(ctx context.Context, project, item string) ([]model.PriorPull, error)
}

// actionRuns reaches the Actions runs of a project, for the ci_sweep step.
type actionRuns interface {
	// Runs returns the reads and the writes of the Actions runs of the repository of the project. A project with no forge, and a forge with no workflow runs ability, are errors.
	Runs(ctx context.Context, project string) (ciruns.Runs, error)
}

// pushes pushes a head of the clone of a project to a branch or to a tag of the remote that the engine read.
type pushes interface {
	// Push pushes the commit head of the clone of the project to the branch on the remote that the engine read, with no setting from the git config of the
	// clone. expect is the lease: the head the branch must hold, or empty for a new branch or a fast forward only. A branch already at head is no error, so a
	// replay passes. A branch that moved is an error that names it. A project with no forge or no clone is an error.
	Push(ctx context.Context, project, item, branch, head, expect string) error
	// PushChange reads what the push of ask changes on the remote, and writes nothing there: the tip that the push replaces, the commits that the lane of the item made,
	// and the commits that the branch loses. A caller that replaces the tip pushes with a lease on it. A project with no forge or no clone is an error.
	PushChange(ctx context.Context, project, item string, ask model.PushAsk) (model.PushChange, error)
	// PushTag pushes the commit head of the clone of the project to the lightweight tag on the remote that the engine read, with no force and no lease. A tag that
	// is at head already is no error, so a replay passes. A tag at another commit is an error that names it, and the tag stays. A project with no forge or no clone is an error.
	PushTag(ctx context.Context, project, item, tag, head string) error
	// FetchPull fetches the head of the pull request pr of the project from the remote that the engine read, with the hooks off and no setting from the git config of the clone,
	// copies it to the ref PullRef(pr) of the clone and of the lane of the item, and returns the commit. The folder of the item stays as it is. The lane of the item must exist.
	// A pull request that the remote does not hold, and a project with no forge or no clone, are errors.
	FetchPull(ctx context.Context, project, item string, pr int) (head string, err error)
}

// pullEdits changes the text, the labels and the milestone of a pull request or an issue.
type pullEdits interface {
	// Edit replaces the title and the body of the open pull request of the item with the text of req, and returns what it wrote. It reads each part before it writes, and a part that already has the new text is not written.
	// An item with no open pull request, a text that changed since req expected it, and a pull request of another author are errors that write nothing. A project with no forge is an error that matches forge.ErrNoForge.
	Edit(ctx context.Context, project, item string, req EditRequest) (EditResult, error)
	// Tag adds and removes labels and sets the milestone of the issue or pull request req.Number of the project, or of the open pull request of the item when it is 0, and returns what it wrote.
	// It reads the labels and the milestone first and writes only the difference, so a repeat writes nothing. A label or a milestone that the repository lacks is an error that writes nothing, and no label is made.
	// An item with no open pull request, a number of another repository, and a forge that cannot write labels (an error that matches forge.ErrNoCapability) are errors that write nothing.
	// A write that fails after another write went through is an error, and the result still shows the write that went through. A project with no forge is an error that matches forge.ErrNoForge.
	Tag(ctx context.Context, project, item string, req TagRequest) (TagResult, error)
}

// reviewThreads reads and resolves the review threads of a pull request.
type reviewThreads interface {
	// Feedback reads the review threads and the reviews of the pull request pr of the project, or of the pull request of the item when pr is 0. An item with no pull request gives Number 0.
	// A failed read is an error, never an empty answer. A project with no forge is an error that matches forge.ErrNoForge.
	Feedback(ctx context.Context, project, item string, pr int) (PullFeedback, error)
	// Checks reads the checks and the commit statuses of the head of the pull request pr of the project, or of the pull request of the item when pr is 0. An item with no pull request gives Number 0.
	// It reads the head, then the checks, then the head again, and Moved is true when the two heads differ. A failed read is an error, never an empty list.
	// A forge that cannot tell who wrote the pull request is an error. A project with no forge is an error that matches forge.ErrNoForge.
	Checks(ctx context.Context, project, item string, pr int) (PullChecks, error)
	// ResolveThread resolves the review thread with the id on the pull request pr of the project, or on the pull request of the item when pr is 0, and returns the number of the pull request.
	// Changed is false when the thread was resolved already. A thread that is no thread of the pull request is an error and writes nothing.
	// A forge that cannot resolve threads is an error that matches forge.ErrNoCapability.
	ResolveThread(ctx context.Context, project, item string, pr int, thread string) (number int, changed bool, err error)
}

// conversation reads the comments of a pull request or issue and the account that the engine posts as. A wait with people takes its answers from it.
type conversation interface {
	// Comments reads every conversation comment of the pull request or issue number, in rising id, with the login that the forge gives each author.
	// A failed read is an error, never an empty answer. A project with no forge is an error that matches forge.ErrNoForge.
	Comments(ctx context.Context, project string, number int) ([]model.Comment, error)
	// Login reads the login that the forge posts as for the project, the account of the engine. A forge that cannot tell it is an error, and so is a project with no forge.
	Login(ctx context.Context, project string) (string, error)
}
