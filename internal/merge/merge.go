// Package merge merges one reviewed pull request into the base, pinned to the commit that a reviewer gated.
// Every guard refuses before the merge call. A pull request of ours merges only when the merge reads an approval itself: a person's answer or a trusted review.
package merge

import (
	"context"
	"regexp"
	"slices"
	"time"

	"github.com/tobocop2/beehest/internal/model"
)

// Ancestry is what the merge reads to prove a landing. A forge that also implements Ancestry lets the merge check, after the merge call,
// that the merged head is an ancestor of the base. Compare reads the status and both counts of the comparison of commit with the base,
// and Comparison.Contains is true when commit is the base tip or lies in its history.
type Ancestry interface {
	Compare(ctx context.Context, commit, base string) (model.Comparison, error)
}

// Queuer is what the merge needs to merge a pull request in a native stack. A forge that also implements Queuer lets the merge queue the merge
// on the forge and read it with Poll. AutoMergePR returns when the forge has accepted the queued merge, not when it has merged.
// The forge checks the pin (the expected head) when it enables the queued merge, not when it merges, and a push by a user with write access keeps it armed.
// DisableAutoMergePR turns the queued merge off, and it succeeds when none is armed.
type Queuer interface {
	AutoMergePR(ctx context.Context, pr int, sha string) error
	DisableAutoMergePR(ctx context.Context, pr int) error
}

// AlertReads is what the merge reads to find the open security alerts of a pull request at a head. A forge that lacks it is refused by a project that sets security_alerts.
// OpenAlerts returns the open alerts at the commit sha. A failed read is an error, never an empty list.
type AlertReads interface {
	OpenAlerts(ctx context.Context, pr int, sha string) ([]model.Alert, error)
}

// stateOpen is the state of a pull request that is open.
const stateOpen = "OPEN"

// stateMerged is the state of a pull request that is merged.
const stateMerged = "MERGED"

// shaLength is the length of a full commit id. The merge call pins to the gated head, and a shorter pin is refused.
const shaLength = 40

// Stop is why Run ended. The value of a Stop is its exit code, except for OwnWork.
type Stop uint8

// The closed set of stops.
const (
	Done            Stop = 0
	Refused         Stop = 2
	NoWorkflowScope Stop = 3
	OwnWork         Stop = 4
)

// Stops returns every value of Stop.
func Stops() []Stop {
	return []Stop{Done, Refused, NoWorkflowScope, OwnWork}
}

// Code returns the exit code of the stop. A value outside the set is Refused.
func (s Stop) Code() int {
	if !slices.Contains(Stops(), s) {
		return int(Refused)
	}

	return int(s)
}

func (s Stop) String() string {
	names := map[Stop]string{Done: "DONE", Refused: "REFUSED", NoWorkflowScope: "NO WORKFLOW SCOPE", OwnWork: "OWN WORK"}
	if name, ok := names[s]; ok {
		return name
	}

	return "UNKNOWN"
}

// Reads is what the guards read from the forge. CanWriteCI is read only for a pull request that changes a workflow, in a project with no credentials.
type Reads interface {
	PRView(ctx context.Context, pr int, fields ...string) (model.PullRequest, error)
	PRList(ctx context.Context, limit int, args ...string) ([]model.PullRequest, error)
	PullCounts(ctx context.Context, pr int) (commits, files int, err error)
	Committers(ctx context.Context, pr int) ([]model.Committer, error)
	PRChecks(ctx context.Context, pr int) ([]model.Check, error)
	OpenChangeRequests(ctx context.Context, pr int) ([]model.ChangeRequest, error)
	UnresolvedThreads(ctx context.Context, pr int) ([]model.ReviewThread, error)
	StackID(ctx context.Context, pr int) (string, error)
	CanWriteCI(ctx context.Context) (model.CIWrite, error)
	BranchRef(ctx context.Context, branch string) (sha string, found bool, err error)
}

// Closings is what the merge reads to audit the issues that the pull request closes. A forge that cannot answer returns an error, never an empty list.
type Closings interface {
	ClosingRefs(ctx context.Context, pr int) (model.ClosingRefs, error)
}

// Approvals is what the merge reads to check the commit that a review approved.
type Approvals interface {
	Reviews(ctx context.Context, pr int) ([]model.Review, error)
}

// Writes is what the merge changes on the forge. MergePR merges only if the head is still the pin.
// MergeAndDeleteBranch merges the same way and deletes the head branch, so the forge moves each open child onto the base. The guards run first, and the call is the only write.
type Writes interface {
	SetDraft(ctx context.Context, pr int, draft bool) error
	MergePR(ctx context.Context, pr int, sha string) error
	MergeAndDeleteBranch(ctx context.Context, pr int, sha string) error
}

// Pins is what the merge reads to check that the pull request is still the one that was gated: the state, the head and the base, from the typed read.
type Pins interface {
	PullRead(ctx context.Context, pr int) (model.PullFacts, error)
}

// Forge is the forge the merge works on.
type Forge interface {
	Reads
	Pins
	Approvals
	Closings
	Writes
}

// Request is one merge. Gated is the full commit id the reviewers gated. Runners are the logins of runners.star.
// Repo and Base name the repository and the base. OwnLogins and OwnEmails are the identities of the owner; both lists need an entry, and no entry may be empty.
// Answered are the logins that the engine read from the forge as answering `approve <head>` to the approval wait of the item. Writer reads the login of the writer role of the forge; it is nil for a forge that cannot tell it. A failed read stops work of ours and never other work.
// Work of an own identity merges only when FindApproval finds an approval of the head from the answers or the reviews.
// Hold is the label of a pull request that is never merged; empty means no label holds. ForbidText holds the patterns that no line of the body or of a commit message may match.
// Dir is the state folder: the logs of failed checks go under it.
// GatedTree is the tree id of the gated head. When it is set, the run reads the tree of the base tip after the merge and stops if it differs; empty asks for no proof.
// Intent is the record of a caller that wrote it before the merge. With an intent, a pull request in state MERGED counts as done
// when the intent ties the merge to this run (see Intent) and the guards that still apply to a merged pull request pass. Without one, MERGED refuses.
// The two Allow fields lift a guard on request of the owner. No field lifts the own-work rule.
type Request struct {
	Intent     *Intent
	PR         int
	Gated      string
	GatedTree  string
	Repo       string
	Base       string
	OwnLogins  []string
	OwnEmails  []string
	Answered   []string
	Writer     func(ctx context.Context) (string, error)
	Hold       string
	ForbidText []*regexp.Regexp
	// Queue lets a pull request in a native stack merge through the queued merge of the forge: Run queues it and returns Queued, and Poll reads it.
	// Without Queue, or on a forge that cannot queue, a pull request in a native stack is refused.
	Queue         bool
	Runners       []string
	Dir           string
	AllowNoChecks bool
	AllowReady    bool
	// LaneOfCIOnce is true when the project sets ci_once and the pull request merges into a branch that is not the trunk: a lane of the batch. Its Actions runs were canceled
	// on purpose, so its Actions checks do not count. Every other check and commit status does, and the statuses of the gate and the review are the proof.
	LaneOfCIOnce bool
	// OwnDraft is the number of the draft that the caller opened. The draft guard accepts that pull request, and the ready step marks it ready after the guards.
	OwnDraft int
	// Names are the issues that the caller says the pull request closes: it must close exactly those, and an empty list means none.
	Names []int
	// Kept are issues that the owner kept by an answer. A closing keyword in a commit message may name them besides Names.
	Kept []model.IssueRef
	// Pinned is the set of closing issues that a check read before the merge. The pull request must close exactly those, own and other repositories. Nil pins no set; an empty list pins no issue.
	Pinned []model.IssueRef
	// Credentialed is true when the project declares a writer credential. Such a merge needs a base whose protection requires the gate, the review and a pull request.
	// ForgeName names the forge in the refusal for a forge that cannot read the protection.
	Credentialed bool
	ForgeName    string
	// Alerts is true when the project sets security_alerts: a pull request with an open security alert at the gated head is refused before any write.
	Alerts bool
	// CIPaths are the paths of the CI files of the forge. A folder ends in a slash. A change to one of them needs a token that can change CI. Empty means the forge has none to guard.
	// CIFix is the command that gives the token the right to change CI. Empty means the forge has none, and the refusal shows no command.
	CIPaths []string
	CIFix   string
	// Post posts the commit statuses of the pull request after every guard passed and right before the merge call. Nil posts nothing.
	Post Poster
	// Pause waits between the reads of the children after the merge, while the forge may still be moving them. Nil waits on the clock. A test sets it to wait for nothing.
	Pause func(ctx context.Context, d time.Duration) error
}

// Poster posts the commit statuses of one pull request. Skipped is the reason it posted none, for example a project with no writer.
// Found is the approval that the merge read, or the zero value when it read none: only a found approval gets the review status.
// A post that is repeated is harmless: a status with the same context, state and commit replaces the last one at the forge.
type Poster interface {
	Post(ctx context.Context, found Approval) (skipped string, err error)
}

// Result is the verdict. A Done result merged the pull request. Lines are the lines to show, a refusal last.
// Refusal holds the lines of the guard that stopped the run, and it is empty for a Done result. Lines end with Refusal.
// In a Result that Run, Poll or Disarm builds, no line of Lines or Refusal matches a pattern of the ForbidText of the request, with each line split at its newlines.
// This holds only for patterns that do not match the words of beehest itself, such as "left out" in the replacement line or the fixed header of a refusal.
type Result struct {
	Stop    Stop
	Reason  Reason
	Lines   []string
	Refusal []string
}

// Reason is why a refusal happened, for a caller that acts on the cause and not on the text of a line.
type Reason uint8

// The closed set of reasons. Plain is a refusal that has no cause for a caller to act on.
const (
	Plain Reason = iota
	// Unsettled is a pull request whose mergeable state the forge has not computed yet. A later read can settle it.
	Unsettled
	// TreeProof is a stop after the merge landed: the tree of the base tip is not the gated tree, it could not be compared, or a child is left on the merged branch.
	TreeProof
	// Transient is a refusal with a cause that can pass by itself: a failed read of the forge, checks that still run, a head or a base that moved
	// while the run prepared, or an error of the merge call. The pull request itself is not at fault, so a caller defers it and does not reject it.
	Transient
	// Queued is a merge that the forge holds and has not done. The caller waits, then reads it with Poll. It is not a verdict on the pull request.
	Queued
)

// refusal is a guard that said no. The lines hold fixed words, counts, values of the request and ids of the forge. The detail holds text that another account wrote, and it never reaches Result.Refusal.
type refusal struct {
	stop   Stop
	reason Reason
	lines  []string
	detail []string
}

// detailed adds lines to the detail of the refusal and returns the refusal.
func (r *refusal) detailed(texts ...string) *refusal {
	r.detail = append(r.detail, texts...)

	return r
}

func refuse(lines ...string) *refusal {
	return &refusal{stop: Refused, lines: lines}
}

// transient is a refusal for a cause that can pass by itself.
func transient(lines ...string) *refusal {
	return &refusal{stop: Refused, reason: Transient, lines: lines}
}

// attempt is one run: the request, the first read and the lines said so far.
type attempt struct {
	ctx   context.Context //nolint:containedctx // one run lives inside one call of Run
	forge Forge
	req   Request
	view  model.PullRequest
	// facts are the state, head and base from the typed read, made with the first read. The state guard decides on them.
	facts model.PullFacts
	files int // the forge's count of changed files, read with the first read
	// committers are the committers of the commits, read with the first read.
	committers []model.Committer
	// writer is the login of the writer role that guard 0 read, or empty when the forge cannot tell it.
	writer string
	// writerErr is the error of the read of the login of the writer role, or nil.
	writerErr error
	// approval is the approval that guard 0 found, or the zero value when it found none. The poster gets it after the last guard.
	approval Approval
	// tip is the tip of the base at the start of the run. The run refuses if the base is somewhere else right before the merge call.
	tip string
	// history proves the landing after the merge call. The provable guard sets it before any write.
	history Ancestry
	// queue is set by the native stack guard when the merge goes through the queued merge of the forge.
	queue Queuer
	// kids are the open children outside the native stack, read before the merge. The merge call that deletes the branch moves them.
	kids  []int
	lines []string
}

func (a *attempt) say(lines ...string) {
	a.lines = append(a.lines, lines...)
}

// guards lists the guards in the order they run. The own-work guard reads the pull request, so it comes first.
func guards() []func(*attempt) *refusal {
	return []func(*attempt) *refusal{
		(*attempt).ownWork, (*attempt).settings, (*attempt).pin, (*attempt).protected, (*attempt).alerts, (*attempt).start, (*attempt).intended, (*attempt).state, (*attempt).held, (*attempt).closing, (*attempt).orphans, (*attempt).checks,
		(*attempt).wholeFileList, (*attempt).workflowScope, (*attempt).reviews, (*attempt).reviewed, (*attempt).provable, (*attempt).attribution, (*attempt).authors, (*attempt).draft,
	}
}

// Run runs every guard, then merges. A refusal stops before the merge call, and one of ours stops before any write.
func Run(ctx context.Context, forge Forge, req Request) Result {
	run := &attempt{ctx: ctx, forge: forge, req: req}

	for _, guard := range guards() {
		if stop := guard(run); stop != nil {
			return run.result(stop)
		}
	}

	return run.result(run.conclude())
}

// result is the one place that builds a Result: the lines said so far, then the lines of the stop. A nil stop is Done.
// Every line that a pattern of the request matches is left out here, so no caller posts forbidden text.
func (a *attempt) result(stop *refusal) Result {
	if stop == nil {
		stop = &refusal{stop: Done}
	}

	last := withheld(a.req.ForbidText, stop.lines)
	said := append(withheld(a.req.ForbidText, a.lines), withheld(a.req.ForbidText, stop.detail)...)
	out := Result{Stop: stop.stop, Reason: stop.reason, Lines: append(said, last...)}

	if stop.stop != Done {
		out.Refusal = last
	}

	return out
}
