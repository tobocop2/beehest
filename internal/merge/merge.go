// Package merge merges one reviewed pull request into the base, pinned to the commit that a reviewer gated, or marks it ready for the owner to merge.
// Every guard refuses before the merge call or the ready mark. A pull request of ours merges only when the merge reads an approval itself: a person's answer or a trusted review.
package merge

import (
	"context"
	"errors"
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
	Queue   bool
	Runners []string
	Dir     string
	// AllowNoChecks is true when the project sets allow_no_checks: a head on which no check passed merges. A failed or running check still stops it.
	AllowNoChecks bool
	// MaySkip names the checks that may stay skipped when a draft is marked ready: the list in allow_no_checks of the project.
	MaySkip    []string
	AllowReady bool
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
	// WebCommitter is the login that the forge itself commits with, for example for an edit in its web page. It may be the committer of a commit of ours. Empty means the forge has none.
	WebCommitter string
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

// Result is the verdict. A Done result merged the pull request, or marked it ready when HandOver built it. Lines are the lines to show, a refusal last.
// Refusal holds the lines of the guard that stopped the run, and it is empty for a Done result. Lines end with Refusal.
// Notes are what the owner must know before a merge by hand. Only HandOver sets them, and they are in Lines too.
// Other is the head that the first read found in place of the gated one, and the run then wrote nothing. It is empty for any other verdict, and no record holds it.
// In a Result that this package builds, no line of Lines, Refusal or Notes matches a pattern of the ForbidText of the request, with each line split at its newlines.
// This holds only for patterns that do not match the words of beehest itself, such as "left out" in the replacement line or the fixed header of a refusal.
type Result struct {
	Stop    Stop
	Reason  Reason
	Lines   []string
	Refusal []string
	Notes   []string
	Other   string `json:"-"`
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
	// Readied is a draft that this package marked ready. Its checks are the checks of a draft, so the caller waits, reads the new ones with Await, then merges with a new intent.
	Readied
)

// refusal is a guard that said no. The lines hold fixed words, counts, values of the request and ids of the forge. The detail holds text that another account wrote, and it never reaches Result.Refusal.
type refusal struct {
	stop   Stop
	reason Reason
	lines  []string
	detail []string
	// other is the head that the first read found in place of the gated one.
	other string
}

// detailed adds lines to the detail of the refusal and returns the refusal.
func (r *refusal) detailed(texts ...string) *refusal {
	r.detail = append(r.detail, texts...)

	return r
}

// failedRead makes the refusal transient, because a read of the forge that failed can pass later. A forge that lacks the read answers the same every time,
// so that refusal stays plain and names the missing ability.
func (r *refusal) failedRead(err error) *refusal {
	if !errors.Is(err, model.ErrNoCapability) {
		r.reason = Transient
	}

	var missing *model.MissingAbility
	if errors.As(err, &missing) {
		r.lines = append(r.lines, "        The forge cannot give what this guard needs: "+missing.Ability+".")
	}

	return r
}

func refuse(lines ...string) *refusal {
	return &refusal{stop: Refused, lines: lines}
}

// transient is a refusal for a cause that can pass by itself.
func transient(lines ...string) *refusal {
	return &refusal{stop: Refused, reason: Transient, lines: lines}
}

// lander says who lands the pull request after the guards.
type lander uint8

// The closed set of landers: this package merges, or the owner merges a pull request that this package marks ready.
const (
	engineLands lander = iota
	ownerLands
)

// attempt is one run: the request, the first read and the lines said so far.
type attempt struct {
	ctx    context.Context //nolint:containedctx // one run lives inside one call of Run or HandOver
	forge  Forge
	req    Request
	lander lander
	view   model.PullRequest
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
	// notes are what the owner must know before a merge by hand.
	notes []string
}

func (a *attempt) say(lines ...string) {
	a.lines = append(a.lines, lines...)
}

// note keeps a line for the owner, who merges by hand.
func (a *attempt) note(line string) {
	a.notes = append(a.notes, line)
	a.say("note: " + line)
}

// scope says for which lander a guard runs.
type scope uint8

// The closed set of scopes. A guard with no scope runs for both landers.
const (
	unstated scope = iota
	// bothLanders is a guard on the pull request itself.
	bothLanders
	// engineOnly is a guard on the merge call of this package, which a merge by the owner does not make.
	engineOnly
)

// guard is one row of the table of guards.
type guard struct {
	name  string
	check func(*attempt) *refusal
	scope scope
}

// runsFor says if the guard runs for the lander.
func (g guard) runsFor(who lander) bool {
	return g.scope != engineOnly || who == engineLands
}

// guards is the one table of the guards, in the order they run. Run and HandOver both read it. The own-work guard reads the pull request, so it comes first.
func guards() []guard {
	return append(stateGuards(), contentGuards()...)
}

// stateGuards are the first guards: whose work it is, the settings, the base and the state of the pull request in the forge.
func stateGuards() []guard {
	return []guard{
		{"own work", (*attempt).ownWork, bothLanders},
		{"settings", (*attempt).settings, bothLanders},
		{"pin", (*attempt).pin, bothLanders},
		{"base protection", (*attempt).protected, engineOnly},
		{"alerts", (*attempt).alerts, bothLanders},
		{"base tip", (*attempt).start, engineOnly},
		{"intent", (*attempt).intended, engineOnly},
		{"state", (*attempt).state, bothLanders},
		{"hold label", (*attempt).held, bothLanders},
		{"closing issues", (*attempt).closing, bothLanders},
		{"children", (*attempt).orphans, bothLanders},
	}
}

// contentGuards run after stateGuards: the checks, the files, the reviews and the commits of the head.
func contentGuards() []guard {
	return []guard{
		{"checks", (*attempt).checks, bothLanders},
		{"file list", (*attempt).wholeFileList, engineOnly},
		{"CI files", (*attempt).workflowScope, engineOnly},
		{"reviews", (*attempt).reviews, bothLanders},
		{"reviewed commit", (*attempt).reviewed, bothLanders},
		{"proof of landing", (*attempt).provable, engineOnly},
		{"forbidden text", (*attempt).attribution, bothLanders},
		{"linked authors", (*attempt).authors, bothLanders},
		{"commit addresses", (*attempt).identity, bothLanders},
		{"draft", (*attempt).draft, engineOnly},
	}
}

// Run runs every guard, then merges. A refusal stops before the merge call, and one of ours stops before any write.
// A draft is marked ready and not merged: the result is Readied.
func Run(ctx context.Context, forge Forge, req Request) Result {
	run := &attempt{ctx: ctx, forge: forge, req: req, lander: engineLands}

	return run.guarded(run.conclude)
}

// HandOver runs the guards of Run that judge the pull request, then marks a draft ready for the owner to merge. It is the one way to hand a pull request over.
// A guard on the merge call itself does not run, and work of ours needs no approval, because the owner makes the merge.
// A Done result left the pull request ready for review. Any other result marked nothing ready, except when the read after the mark failed.
func HandOver(ctx context.Context, forge Forge, req Request) Result {
	run := &attempt{ctx: ctx, forge: forge, req: req, lander: ownerLands}

	return run.guarded(run.ready)
}

// guarded runs each guard of the table that applies to the lander, then the last step.
func (a *attempt) guarded(last func() *refusal) Result {
	for _, row := range guards() {
		if !row.runsFor(a.lander) {
			continue
		}

		if stop := row.check(a); stop != nil {
			return a.result(stop)
		}
	}

	return a.result(last())
}

// result is the one place that builds a Result: the lines said so far, then the lines of the stop. A nil stop is Done.
// Every line that a pattern of the request matches is left out here, so no caller posts forbidden text.
func (a *attempt) result(stop *refusal) Result {
	if stop == nil {
		stop = &refusal{stop: Done}
	}

	last := withheld(a.req.ForbidText, stop.lines)
	said := append(withheld(a.req.ForbidText, a.lines), withheld(a.req.ForbidText, stop.detail)...)
	out := Result{Stop: stop.stop, Reason: stop.reason, Lines: append(said, last...), Notes: withheld(a.req.ForbidText, a.notes), Other: stop.other}

	if stop.stop != Done {
		out.Refusal = last
	}

	return out
}
