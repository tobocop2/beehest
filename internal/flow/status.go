package flow

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/inbox"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/step"
	trackerstore "github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/workflow"
)

// errNoRunID is returned when no run has the run id that --run names.
var errNoRunID = errors.New("no run has this id")

// errNoRun is returned when an item has no run.
var errNoRun = errors.New("the item has no run")

// errEmptyAnswer is returned when the answer of the owner has no text.
var errEmptyAnswer = errors.New("the answer has no text")

// ErrWrongState is returned when a command does not fit the state of the run, as when another process already resumed a failed run.
var ErrWrongState = errors.New("the run is in the wrong state for this command")

// RunState says where a run stands.
type RunState string

const (
	runRunning   RunState = "running"
	runQueued    RunState = "queued"
	runDone      RunState = "done"
	runFailed    RunState = "failed"
	runStopped   RunState = "stopped"
	runCancelled RunState = "cancelled" //nolint:misspell // the same spelling as agent.OutcomeCancelled: one word for one state
)

// RunInfo is one line of the status list. Stranded marks an open run that another version of beehest started.
type RunInfo struct {
	ID       string   `json:"id"`
	State    RunState `json:"state"`
	Version  string   `json:"version,omitempty"`
	Stranded bool     `json:"stranded"`
	// Item and Project are what the run started with. Both are empty when the stored input does not read.
	Item    string `json:"item,omitempty"`
	Project string `json:"project,omitempty"`
	// OlderSteps marks a stranded run that has the build version of this client, but was made by an older step format.
	OlderSteps bool `json:"older_steps"`
	// Question is what an open run asks the owner. An empty text means the run asks nothing.
	Question string `json:"question,omitempty"`
	// Asked names the people and the choices of the open wait, and who answered so far. It is nil for a wait that names neither.
	Asked *Asked `json:"asked,omitempty"`
	// Others names the other orchestrators that held items when an open run started, one line for each: the owner and its items. It is empty when none did.
	Others []string `json:"others,omitempty"`
	// Kept is the folder that the run moved the worktree of its item to, because the worktree held the work of an earlier attempt. It is empty when it moved none.
	Kept string `json:"kept,omitempty"`
	// SentBack is why the watch returned the pull request of a finished run to draft. An empty text means it did not.
	SentBack string `json:"sent_back,omitempty"`
	// Closed is the text for the owner when the pull request of a finished run was closed with no merge. An empty text means it was not.
	Closed string `json:"closed,omitempty"`
	// Merge is the state of the merge step: owner_merge while an open run waits for the owner, then merged, sent_back or closed. It is empty for a run with no merge step.
	Merge string `json:"merge,omitempty"`
	// LostJob is the lost gate job that an open run asks the owner about, after the wait for its proof reached host.lost_job_wait. It is nil for every other run.
	LostJob *LostJobShown `json:"lost_job,omitempty"`
	// Stopped is the command step that ended a finished run on a code of its `stop_on_rc`. It is nil when no step did. A run with a Stopped has the state stopped.
	Stopped *Stopped `json:"stopped,omitempty"`
	// GivenUp says why the engine gave the run up and what goes on with it. It is empty for every other run.
	GivenUp string `json:"given_up,omitempty"`
	// Held is the agent process that the run waits for before its worktree and its claim go back. It is nil for a run that waits for none.
	Held *HeldAgent `json:"held_agent,omitempty"`
	// RunProgress holds the cost against the run cap, the step that runs now, the deadline of a wait, the last gate result and the rounds.
	RunProgress
}

// Waiting reports whether the run is open and shows a question for the owner.
func (i RunInfo) Waiting() bool {
	return (i.State == runRunning || i.State == runQueued) && i.Question != ""
}

// questionReadLimit is how long status waits for an event that the run has not set.
const questionReadLimit = time.Millisecond

// Client reads and steers runs without running any. It never resumes a run on its own.
type Client struct {
	flow    dbos.Client
	version string
	// maxRunBudget is Options.MaxRunBudget, the cap that the status shows the spent sum against.
	maxRunBudget float64
	// uncappedRound is Options.UncappedRound.
	uncappedRound string
	// registry holds the builtins of the step modules, so the client groups the steps of a run by the builtins that the engine runs.
	registry step.Registry
	// checker pins a workflow file against the table of the registry.
	checker workflow.Checker
	// reviewPoll is Options.ReviewPoll, so the status can say that the poll is off.
	reviewPoll time.Duration
	// concurrency, perLogin and maxConcurrent are Options.Concurrency, the floor and the ceiling of the agents queue, for the line of the status.
	concurrency   config.Concurrency
	perLogin      int
	maxConcurrent int
	dir           string
	database      config.Database
	configDigest  string
	give          ReleaseDeps
	logger        *slog.Logger
	log           io.Closer
	places        *placeStore
	// inbox holds the messages to the runs. It opens at its first use, so a command that uses no message opens nothing.
	inbox *inbox.Store
	// progress is Options.Progress: a long wait for the workflow tables is said there, and so are the runs that a cancel of a canceled run stopped.
	progress io.Writer
	// redact is the one redactor of the client: the log and the messages that send puts on an inbox pass it.
	redact func(string) string
}

// OpenClient opens the state folder for the status, answer, resume and cancel commands.
// give releases the item of a run that cancel stops while no engine runs.
func OpenClient(ctx context.Context, opts Options, give ReleaseDeps) (*Client, error) {
	registry, err := buildRegistry(opts.Modules)
	if err != nil {
		return nil, err
	}

	state, err := openStore(opts)
	if err != nil {
		return nil, err
	}

	client := &Client{registry: registry, checker: workflow.NewChecker(registry.Table()), version: applicationVersion(opts.Version), maxRunBudget: opts.MaxRunBudget, uncappedRound: opts.UncappedRound, reviewPoll: opts.ReviewPoll, concurrency: opts.Concurrency, perLogin: cmp.Or(opts.PerLogin, config.DefaultPerLogin), maxConcurrent: opts.MaxConcurrent, dir: state.dir, database: opts.Database, places: newPlaceStore(opts.Database, state.dir), inbox: inbox.At(opts.Database, state.dir), configDigest: opts.ConfigDigest, give: give, log: state.log, progress: opts.Progress, redact: runRedactor(opts.Env)}
	if err := client.connect(ctx, state); err != nil {
		failed := trackerstore.AdviseWorkflowFile(ctx, opts.Database, state.dir, fmt.Errorf("open the workflow store: %s", opts.Database.Redact(err.Error())))

		return nil, errors.Join(failed, state.log.Close())
	}

	return client, nil
}

// connect migrates the store and opens the workflow client on it. The client needs the tables to exist, so a first status on a new folder lists no runs.
func (c *Client) connect(ctx context.Context, state store) error {
	c.logger, _ = newStoreLogger(state.log, c.redact, c.database)

	setup, err := clientConfig(ctx, c.database, state, c.logger, c.progress)
	if err != nil {
		return err
	}

	flow, err := dbos.NewClient(ctx, setup)
	c.flow = flow

	return err
}

// Close closes the store and the log. The pool of a Postgres database belongs to the command that parsed the options, and Close leaves it open for the next client or engine of that command.
func (c *Client) Close() error {
	return errors.Join(dbos.Shutdown(c.flow, shutdownTimeout), c.places.Close(), c.inbox.Close(), c.log.Close())
}

// Status lists every run of every item, oldest first.
func (c *Client) Status() ([]RunInfo, error) {
	rows, err := c.store().List(dbos.WithFilterWorkflowIDPrefix(runPrefix, passPrefix), dbos.WithFilterName(itemName), dbos.WithFilterLoadInput(true), dbos.WithFilterLoadOutput(true))
	if err != nil {
		return nil, fmt.Errorf("list the runs: %w", err)
	}

	infos := make([]RunInfo, 0, len(rows))

	for _, row := range rows {
		info, err := c.info(row)
		if err != nil {
			return nil, err
		}

		infos = append(infos, info)
	}

	return infos, nil
}

// Poll returns the newest review poll that finished, whatever its result: success, error, canceled or too many recovery attempts.
// A poll that did not succeed returns Failure and the time it ended, so an older poll never shows as current.
// The second value is false when no poll has finished.
func (c *Client) Poll() (PollOutput, bool, error) {
	rows, err := c.store().List(dbos.WithFilterName(pollName),
		dbos.WithFilterStatus(dbos.WorkflowStatusSuccess, dbos.WorkflowStatusError, dbos.WorkflowStatusCancelled, dbos.WorkflowStatusMaxRecoveryAttemptsExceeded),
		dbos.WithFilterLoadOutput(true), dbos.WithFilterSortDesc(), dbos.WithFilterLimit(1))
	if err != nil {
		return PollOutput{}, false, fmt.Errorf("list the review polls: %w", err)
	}

	if len(rows) == 0 {
		return PollOutput{}, false, nil
	}

	return pollOf(rows[0])
}

// pollOf reads the result of one finished poll run.
func pollOf(row dbos.WorkflowStatus) (PollOutput, bool, error) {
	if row.Status != dbos.WorkflowStatusSuccess {
		return PollOutput{At: endOf(row), Projects: []PollProject{}, Failure: failureOf(row)}, true, nil
	}

	var out PollOutput
	// ListWorkflows returns the stored JSON of the output as a string.
	if err := json.Unmarshal([]byte(fmt.Sprint(row.Output)), &out); err != nil {
		return PollOutput{}, false, fmt.Errorf("read the result of the review poll %s: %w", row.ID, err)
	}

	return out, true, nil
}

// endOf returns the time a poll run ended: the completion time, or the last update when DBOS left no completion time.
func endOf(row dbos.WorkflowStatus) time.Time {
	if row.CompletedAt.IsZero() {
		return row.UpdatedAt.UTC()
	}

	return row.CompletedAt.UTC()
}

// failureOf describes a poll run that did not succeed: the error, or the status when the run was canceled or gave up recovering.
func failureOf(row dbos.WorkflowStatus) string {
	switch {
	case row.Status == dbos.WorkflowStatusError:
		return fmt.Sprint(row.Error)
	case row.Error != nil:
		return fmt.Sprintf("%s: %s", row.Status, row.Error)
	}

	return string(row.Status)
}

// PollNotScheduled returns why the review poll does not run: the interval is 0, or the last launch could not set the schedule. It is empty when the poll is scheduled or no launch ran.
// The configured interval decides the first case, whatever the record holds: a launch with 0 deletes the schedule and records no error.
func (c *Client) PollNotScheduled() (string, error) {
	text, err := os.ReadFile(pollScheduleFile(c.dir))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("read the state of the review poll schedule: %w", err)
	}

	if c.reviewPoll <= 0 {
		return strings.TrimSpace(pollOff + " " + string(text)), nil
	}

	return string(text), nil
}

// info describes one run of the store. An open run also carries the question it asks the owner.
func (c *Client) info(row dbos.WorkflowStatus) (RunInfo, error) {
	info := RunInfo{
		ID: row.ID, State: stateOf(row.Status), Version: buildVersion(row.ApplicationVersion),
		Stranded: !run{Status: row}.terminal() && row.ApplicationVersion != c.version,
	}

	info.OlderSteps = info.Stranded && info.Version == buildVersion(c.version)

	// A row whose input does not read has no item and no project.
	in, inputErr := (run{Status: row}).input()
	if inputErr == nil {
		info.Item, info.Project = in.Item, in.Project
	}

	err := errors.Join(c.details(row, &info), c.addProgress(row, &info))

	return info, errors.Join(err, c.addStartWait(row, in, &info), c.addHeld(row, in, &info))
}

// addStartWait fills the start limit that holds an open lane back.
func (c *Client) addStartWait(row dbos.WorkflowStatus, in ItemInput, info *RunInfo) error {
	if !in.StartLimited || (run{Status: row}).terminal() {
		return nil
	}

	wait, err := c.startWait(row.ID, in, time.Now())
	info.StartWait = wait

	return err
}

// addProgress reads the progress of a run from its step records. A run that asks a question waits on it, and the question is what it shows in place of a step.
// A caller that gets an error ignores the info.
func (c *Client) addProgress(row dbos.WorkflowStatus, info *RunInfo) error {
	records, lines, readErr := c.runView(row, info.State, !run{Status: row}.terminal())

	info.RunProgress = progressOf(lines, c.maxRunBudget, !run{Status: row}.terminal())
	info.takeDeadline(row, records, info.Question, info.Asked)

	if info.Question != "" {
		info.Now, info.Try = "", 0
	}

	return errors.Join(readErr, c.addClaimWait(row, &info.RunProgress))
}

// details adds what the run shows besides its state. An open run shows its question and its merge state; a finished run shows its result.
func (c *Client) details(row dbos.WorkflowStatus, info *RunInfo) error {
	var err error

	switch {
	case !run{Status: row}.terminal():
		err = c.openDetails(row.ID, info)
	case info.State == runDone:
		err = takeResult(row, info)
	case info.State == runFailed:
		info.GivenUp, err = c.givenUpNote(row)
	}

	if err != nil {
		return err
	}

	info.Kept, err = c.keptOf(row.ID)

	return err
}

// takeResult reads the state and the result of a run that the store records as success into the info.
func takeResult(row dbos.WorkflowStatus, info *RunInfo) error {
	state, result, err := settledOf(row)
	info.State = state
	info.SentBack, info.Closed, info.Merge, info.Stopped = result.SentBack, result.Closed, result.Merge, result.Stopped

	return err
}

// keptOf reads the folder that the run moved the worktree of its item to, open or finished. A run that moved none sets nothing.
func (c *Client) keptOf(id string) (string, error) {
	folder, err := dbos.GetEvent[string](c.flow, id, keptKey, questionReadLimit)
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return "", fmt.Errorf("read the kept worktree of %s: %w", id, err)
	}

	return folder, nil
}

// settledOf reads the state and the result of a run that the store records as success. The workflow returns a stop as a result, so the result tells a stop from a finish:
// a result with a stop gives the state stopped, any other gives done. The status and the queue both read a finished run here.
func settledOf(row dbos.WorkflowStatus) (RunState, ItemResult, error) {
	result, err := resultOf(row)
	if result.Stopped != nil {
		return runStopped, result, err
	}

	return runDone, result, err
}

// openDetails reads what an open run shows: its question, the other orchestrators it found, its merge state and the lost gate job it asks about.
func (c *Client) openDetails(id string, info *RunInfo) error {
	var err error

	if info.Question, info.Asked, err = c.waitOf(id); err != nil {
		return err
	}

	if info.Others, err = c.othersOf(id); err != nil {
		return err
	}

	if info.Merge, err = c.mergeOf(id); err != nil {
		return err
	}

	shown, err := c.lostJobShown(id)
	if shown.Job != "" {
		info.LostJob = &shown
	}

	return err
}

// lostJobShown reads the lost gate job that an open run asks the owner about. A run that asks about none, or whose job got its proof, gives an empty Job.
func (c *Client) lostJobShown(id string) (LostJobShown, error) {
	shown, err := dbos.GetEvent[LostJobShown](c.flow, id, lostJobKey, questionReadLimit)
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return LostJobShown{}, fmt.Errorf("read the lost gate job of %s: %w", id, err)
	}

	return shown, nil
}

// waitOf reads the question and the people of the open wait of a run.
func (c *Client) waitOf(id string) (string, *Asked, error) {
	return c.waitFrom(id, questionKey, askKey)
}

// waitFrom is waitOf for a caller that knows which of the two events the run set, and it reads no other event. A wait that names people or choices sets the ask event and
// leaves the question event unset, so the question is the question event, or else the ask event. This is the one place that holds the rule.
func (c *Client) waitFrom(id string, set ...string) (string, *Asked, error) {
	var (
		question string
		asked    *Asked
		err      error
	)

	if slices.Contains(set, questionKey) {
		if question, err = c.questionOf(id); err != nil {
			return "", nil, err
		}
	}

	if slices.Contains(set, askKey) {
		if asked, err = c.askedOf(id); err != nil {
			return "", nil, err
		}
	}

	return cmp.Or(question, asked.questionText()), asked, nil
}

// questionOf reads the question an open run asks the owner.
func (c *Client) questionOf(id string) (string, error) {
	question, err := dbos.GetEvent[string](c.flow, id, questionKey, questionReadLimit)
	// A run that sets no question yet is not an error: the read times out.
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return "", fmt.Errorf("read the question of %s: %w", id, err)
	}

	return question, nil
}

// othersOf reads the other orchestrators that the run found at its start. A run that found none sets nothing.
func (c *Client) othersOf(id string) ([]string, error) {
	lines, err := dbos.GetEvent[[]string](c.flow, id, othersKey, questionReadLimit)
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return nil, fmt.Errorf("read the other orchestrators of %s: %w", id, err)
	}

	return lines, nil
}

// mergeOf reads the state that an open run sets while its merge step waits for the owner.
func (c *Client) mergeOf(id string) (string, error) {
	state, err := dbos.GetEvent[string](c.flow, id, mergeKey, questionReadLimit)
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return "", fmt.Errorf("read the merge state of %s: %w", id, err)
	}

	return state, nil
}

// resultOf reads the result of a finished run. A run with no result has an empty one.
func resultOf(row dbos.WorkflowStatus) (ItemResult, error) {
	if row.Output == nil {
		return ItemResult{}, nil
	}

	var result ItemResult
	// ListWorkflows returns the stored JSON of the output as a string.
	if err := json.Unmarshal([]byte(fmt.Sprint(row.Output)), &result); err != nil {
		return ItemResult{}, fmt.Errorf("read the result of %s: %w", row.ID, err)
	}

	return result, nil
}

func stateOf(status dbos.WorkflowStatusType) RunState {
	switch status {
	case dbos.WorkflowStatusEnqueued, dbos.WorkflowStatusDelayed, dbos.WorkflowStatusSuspended:
		return runQueued
	case dbos.WorkflowStatusSuccess:
		return runDone
	case dbos.WorkflowStatusError, dbos.WorkflowStatusMaxRecoveryAttemptsExceeded:
		return runFailed
	case dbos.WorkflowStatusCancelled:
		return runCancelled
	case dbos.WorkflowStatusPending:
		// A pending run is running, as is a status this version does not know.
	}

	return runRunning
}

// requireQuestion refuses a run that is finished or that asks the owner nothing: a message to such a run would answer the next question at once.
// It returns the info of the run, which holds the question and who it asks.
func (c *Client) requireQuestion(item string, last run) (RunInfo, error) {
	if last.terminal() {
		return RunInfo{}, fmt.Errorf("%w: %s is %s and waits for no answer. %s", ErrWrongState, last.Status.ID, settledState(last), startStep(last, item))
	}

	info, err := c.info(last.Status)
	if err == nil && info.Question == "" {
		err = fmt.Errorf("%w: %s asks no question. Run beehest status to see which run waits for an answer", ErrWrongState, last.Status.ID)
	}

	return info, err
}

// Resume reopens the canceled or failed run of an item, from its last finished step. Run beehest run for the item to continue it.
func (c *Client) Resume(item string) error {
	_, err := c.resumeRun(item)

	return err
}

// ResumeRun is Resume, or with onThisBuild, onThisFile or both the move that ResumeOnThisBuild, ResumeOnThisFile or ResumeOnThisBuildAndFile makes. It returns the id of the run that it reopened: the newest run of the item when the call read it.
func (c *Client) ResumeRun(item string, onThisBuild, onThisFile bool) (string, error) {
	if onThisBuild || onThisFile {
		return c.resumeMoved(item, onThisBuild, onThisFile)
	}

	return c.resumeRun(item)
}

// resumeRun reopens the canceled or failed run of an item and returns its id.
func (c *Client) resumeRun(item string) (string, error) {
	last, err := c.latest(item)
	if err != nil {
		return "", err
	}

	if err := c.requireResumable(item, last); err != nil {
		return "", err
	}

	// probe.lock keeps a cancel of the tree out while the reopen reads it (see docs/design/durable-loop.md).
	if err := c.underProbe(func() error { return c.claimAndReopen(item, last) }); err != nil {
		return "", err
	}

	return last.Status.ID, nil
}

// claimAndReopen puts the run back to work under a fresh claim, while probe.lock is held.
func (c *Client) claimAndReopen(item string, last run) error {
	return c.underClaim(context.Background(), item, last, func() error { return c.reopenRun(last) })
}

// dropClaim gives back a claim that was taken for run id, when the run did not open, and removes the token that was saved: a gate waits for the reopen of a run that has one.
// An empty owner is the claim of a fork whose run claims by itself.
func (c *Client) dropClaim(ctx context.Context, project, item, id, owner string) error {
	if owner == "" {
		return nil
	}

	bound, cancel := c.give.limit(context.WithoutCancel(ctx))
	defer cancel()

	return errors.Join(c.give.Lifecycle.Release(bound, project, item, owner), dropOwner(c.dir, id, owner))
}

// requireResumable refuses a run that is not canceled or failed, and a run that another version of beehest started.
func (c *Client) requireResumable(item string, last run) error {
	if state := settledState(last); state != runCancelled && state != runFailed {
		next, err := laterPassStep(c.store(), last, item, c.version)
		if err != nil {
			return err
		}

		return fmt.Errorf("%w: %s is %s and only a cancelled or failed run resumes. %s", ErrWrongState, last.Status.ID, state, cmp.Or(next, refusedResumeStep(last, item))) //nolint:misspell // user-facing state word, same as runCancelled
	}

	if err := c.requireNotReplaced(item, last); err != nil {
		return err
	}

	if last.Status.ApplicationVersion != c.version {
		return strandedError(last, c.version)
	}

	return nil
}

// requireNotReplaced refuses the attempt last when a pass of its round came after it: the pass is the run of the round, and a pass does not resume.
func (c *Client) requireNotReplaced(item string, last run) error {
	meant, err := meantRun(c.store(), item)
	if err != nil || !isPassRun(meant) {
		return err
	}

	return fmt.Errorf("%w: pass %s came after %s, so that attempt does not resume. %s", ErrWrongState, meant.Status.ID, last.Status.ID, replacedStep(last, meant, item, c.version))
}

// reopenRun puts a canceled or failed run back to work. DBOS resumes a canceled run but ignores one that ended with an error: that one needs a rewind.
// A given-up run needs a rewind too. A run that was given up before its cancel gets its canceled gates and jobs back first: a rewind does not reopen them.
func (c *Client) reopenRun(last run) error {
	if last.Status.Status == dbos.WorkflowStatusError || last.givenUp() {
		return c.reopen(last.Status.ID)
	}

	// The cancel reached the gates and the merges that the run waited for. The run replays its steps, and a child that stays canceled would fail it again.
	if err := c.reopenCanceledPhases(last.Status.ID); err != nil {
		return err
	}

	// A job of the run can fail after the give-up, and only a rewind reopens a failed job.
	if last.pastRecoveries() {
		return c.reopen(last.Status.ID)
	}

	return c.resumeCanceled(last.Status.ID, "")
}

// claimFresh takes the claim of a new run under a timeout and saves its token for the run. A token that cannot be saved is given back.
// The token is saved after the take: the run is not in the store yet, and another run can get its id when this command stops.
func (c *Client) claimFresh(ctx context.Context, project, item, id, again string) (string, error) {
	owner, err := c.claimWith(ctx, project, item, rand.Text(), again)
	if err != nil {
		return "", err
	}

	if err := saveOwner(c.dir, id, owner); err != nil {
		return "", errors.Join(err, c.dropClaim(ctx, project, item, id, owner))
	}

	return owner, nil
}

// Cancel stops the open run of an item and the phases it started, and ends a failed run as canceled. A canceled run is canceled again when a run under it is still open, so the cancel reaches the children that an earlier cancel left open.
func (c *Client) Cancel(item string) error { return c.cancelItem(context.Background(), item) }

// cancelItem is Cancel with the context of the caller, which the release of what the run held carries.
func (c *Client) cancelItem(ctx context.Context, item string) error {
	last, err := c.latest(item)
	if err != nil {
		return err
	}

	if !last.cancelable() {
		next, err := laterPassStep(c.store(), last, item, c.version)

		switch {
		case err != nil:
			return err
		case next != "":
			return fmt.Errorf("%w: %s is %s and has nothing to cancel. %s", ErrWrongState, last.Status.ID, settledState(last), next)
		}

		return nothingToCancel(last)
	}

	return c.cancelRun(ctx, item, last)
}

// nothingToCancel is the error for a run that a cancel does not reach. A run that ended with a stop is shown as stopped, as status shows it,
// and the error names beehest run, which starts a new attempt after a stop.
func nothingToCancel(r run) error {
	state := stateOf(r.Status.Status)

	if state == runDone {
		if settled, result, err := settledOf(r.Status); err == nil && settled == runStopped {
			return fmt.Errorf("%w: %s is %s and has nothing to cancel. Fix the cause, then run %s to start a new attempt", ErrWrongState, r.Status.ID, settled, runCommand(result.Item, projectOf(r)))
		}
	}

	return fmt.Errorf("%w: %s is %s and has nothing to cancel", ErrWrongState, r.Status.ID, state)
}

// CancelRun stops the open run with this run id, a pass run included, ends a failed one, and cancels a canceled run with an open run under it again, as Cancel does. The run need not be the latest run of its item.
func (c *Client) CancelRun(id string) error {
	target, err := c.runWithID(id)
	if err != nil {
		return err
	}

	return c.cancelTarget(context.Background(), target)
}

// cancelTarget is CancelRun for a run that is already read, with the context of the caller, which the release of what the run held carries.
func (c *Client) cancelTarget(ctx context.Context, target run) error {
	switch {
	case target.Status.ApplicationVersion != c.version && !target.terminal():
		return strandedError(target, c.version)
	case !target.cancelable():
		return nothingToCancel(target)
	}

	return c.cancelOpen(ctx, target)
}

// cancelOpen cancels an open run with its children by the item that its input names. It checks neither the build that started the run nor whether the run can be canceled.
func (c *Client) cancelOpen(ctx context.Context, target run) error {
	in, err := target.input()
	if err != nil {
		return err
	}

	return c.cancelRun(ctx, in.Item, target)
}

// runWithID reads the one run with this run id.
func (c *Client) runWithID(id string) (run, error) {
	if !runIDForm.MatchString(id) {
		return run{}, fmt.Errorf("%w: %q. Give a run id that beehest status lists, such as item-12-r1", errBadRunID, id)
	}

	rows, err := c.store().List(dbos.WithFilterWorkflowIDs(id), dbos.WithFilterLoadInput(true), dbos.WithFilterLoadOutput(true))
	if err != nil {
		return run{}, fmt.Errorf("read run %s: %w", id, err)
	}

	if len(rows) == 0 {
		return run{}, fmt.Errorf("%w: %s. Run beehest status to see the run ids", errNoRunID, id)
	}

	return run{Status: rows[0]}, nil
}

// cancelRun cancels a run and its children, and gives back what the run held when no engine runs. It holds probe.lock to the end of the release (see docs/design/durable-loop.md).
func (c *Client) cancelRun(ctx context.Context, item string, last run) error {
	return c.underProbe(func() error { return c.cancelHeld(ctx, item, last) })
}

// cancelHeld is cancelRun while probe.lock is held. A canceled run with no open child is refused; one with open children is canceled again, and the runs it stops are written to progress.
func (c *Client) cancelHeld(ctx context.Context, item string, last run) error {
	stopped, err := c.leftOpen(last)
	if err != nil {
		return err
	}

	// The mark comes first. An engine that stops before its release ends leaves it, and the next start finishes the release.
	// A mark on a run that stays open is harmless: the engine drops it when the run ends or a newer run replaces it, and the start drops it.
	mark, err := c.markCancel(item, last)
	if err != nil {
		return err
	}

	if err := c.cancelTree(last.Status.ID); err != nil {
		return err
	}

	c.tellParent(ctx, last)

	return errors.Join(c.releaseUnowned(ctx, mark.attempt(last.Status.ID)), c.sayStopped(last, stopped))
}

// cancelTree cancels a run and the trees of childrenOf. A failed run stays failed in the store: its closed mark ends it.
// The run is canceled before its children are read, so it starts none after the read. A second call reaches the children that a first one left open.
func (c *Client) cancelTree(id string) error {
	if err := dbos.CancelWorkflow(c.flow, id); err != nil {
		return err //nolint:wrapcheck // the caller names the run
	}

	children, err := c.childrenOf(id)
	if err != nil {
		return err
	}

	ids := make([]string, len(children))
	for i, child := range children {
		ids[i] = child.ID
	}

	return dbos.CancelWorkflows(c.flow, ids, dbos.WithCancelChildren()) //nolint:wrapcheck // the caller names the run
}

// childrenOf returns the runs that the run started, and the item runs that a run it was forked from started, as the store holds them.
// It leaves out a child that another open run of the item holds.
func (c *Client) childrenOf(id string) ([]dbos.WorkflowStatus, error) {
	children, err := c.store().Exact(dbos.WithFilterParentWorkflowID(id))
	if err != nil {
		return nil, fmt.Errorf("list the children of run %s: %w", id, err)
	}

	ofLine, err := c.childrenOfLine(id, c.store().Exact)
	if err != nil {
		return nil, err
	}

	for _, child := range ofLine {
		if child.ParentWorkflowID != id {
			children = append(children, child)
		}
	}

	held, err := c.heldByOthers(id)

	return slices.DeleteFunc(children, func(child dbos.WorkflowStatus) bool { return held[child.ID] }), err
}

// heldByOthers returns the children that an open run of the item of id, other than id, started or copied the start of.
func (c *Client) heldByOthers(id string) (map[string]bool, error) {
	item, _ := itemOfRun(id)

	attempts, err := attemptsOf(c.store(), item)
	if err != nil {
		return nil, fmt.Errorf("list the runs of item %s: %w", item, err)
	}

	held := map[string]bool{}

	for _, one := range attempts {
		if one.Status.ID == id || one.terminal() {
			continue
		}

		if err := c.addStartedBy(held, one.Status.ID); err != nil {
			return nil, err
		}
	}

	return held, nil
}

// addStartedBy adds to held each child that a step of the run id records.
func (c *Client) addStartedBy(held map[string]bool, id string) error {
	steps, err := dbos.GetWorkflowSteps(c.flow, id)
	if err != nil {
		return fmt.Errorf("read the steps of %s: %w", id, err)
	}

	for _, step := range steps {
		held[step.ChildWorkflowID] = true
	}

	return nil
}

// tellParent sends the end notice of a canceled run to the run that spawned it, so a first_of of the parent wakes at once: a canceled run sends no notice of its own.
// The key is the key of the notice that the run itself sends, so a run that ended before the cancel notifies once. A send that fails is logged, and the parent reads the end at its next look.
// The run is canceled by now, so a stop of the command does not stop the notice.
func (c *Client) tellParent(ctx context.Context, canceled run) {
	parent := canceled.Status.ParentWorkflowID
	if parent == "" {
		return
	}

	if err := endNotice(context.WithoutCancel(ctx), c.inbox, parent, canceled.Status.ID); err != nil {
		c.logger.WarnContext(ctx, "cannot tell the parent run that this run was canceled; the parent reads the end at its next look", "run", canceled.Status.ID, "parent", parent, "error", err)
	}
}

// leftOpen returns the open runs under a canceled run, and refuses a canceled run that has none. It returns nothing for an open run.
func (c *Client) leftOpen(last run) ([]string, error) {
	if last.Status.Status != dbos.WorkflowStatusCancelled {
		return nil, nil
	}

	open, err := c.openUnder(last.Status.ID)
	if err == nil && len(open) == 0 {
		err = fmt.Errorf("%w: %s is %s and has nothing to cancel", ErrWrongState, last.Status.ID, stateOf(last.Status.Status))
	}

	return open, err
}

// openUnder returns the ids of the open runs in the tree under the run with this id, at any depth.
func (c *Client) openUnder(id string) ([]string, error) {
	rows, err := c.openRowsUnder(id)
	ids := make([]string, len(rows))

	for i, row := range rows {
		ids[i] = row.ID
	}

	return ids, err
}

// openRowsUnder returns the open runs in the tree under the run with this id, at any depth, as the store holds them: a mover reads its own move this way.
func (c *Client) openRowsUnder(id string) ([]dbos.WorkflowStatus, error) {
	rows, err := c.rowsUnder(id)

	return slices.DeleteFunc(rows, func(row dbos.WorkflowStatus) bool { return (run{Status: row}).terminal() }), err
}

// rowsUnder returns the runs of childrenOf and every run below them, at any depth, as the store holds them.
func (c *Client) rowsUnder(id string) ([]dbos.WorkflowStatus, error) {
	children, err := c.childrenOf(id)
	if err != nil {
		return nil, err
	}

	rows := slices.Clone(children)

	for _, child := range children {
		below, err := c.store().under(child.ID)
		if err != nil {
			return nil, err
		}

		rows = append(rows, below...)
	}

	return rows, nil
}

// under returns the runs that the run with this id started, at any depth, as the store holds them.
func (v storeView) under(id string) ([]dbos.WorkflowStatus, error) {
	var below []dbos.WorkflowStatus

	for parents := []string{id}; len(parents) > 0; parents = parents[1:] {
		rows, err := v.Exact(dbos.WithFilterParentWorkflowID(parents[0]))
		if err != nil {
			return nil, fmt.Errorf("list the children of run %s: %w", parents[0], err)
		}

		for _, row := range rows {
			parents = append(parents, row.ID)
		}

		below = append(below, rows...)
	}

	return below, nil
}

// sayStopped writes to progress the runs that a cancel of a canceled run stopped.
func (c *Client) sayStopped(last run, stopped []string) error {
	if c.progress == nil || len(stopped) == 0 {
		return nil
	}

	_, err := fmt.Fprintf(c.progress, "%s was already cancelled. This cancel stopped what an earlier cancel left running: %s\n", last.Status.ID, strings.Join(stopped, ", ")) //nolint:misspell // the state word that beehest status prints

	return err
}

// underProbe runs f while it holds probe.lock.
func (c *Client) underProbe(f func() error) error {
	probe, err := holdProbe(c.dir)
	if err != nil {
		return err
	}

	return errors.Join(f(), probe.Unlock())
}

// markCancel sets the cancel mark of a run and returns what it holds. A run that failed gets its closed mark in the same write: the store keeps it failed, and the mark is what makes it read as canceled.
func (c *Client) markCancel(item string, last run) (cancelMark, error) {
	project, err := last.project()
	if err != nil {
		return cancelMark{}, err
	}

	var closed []closedMark

	if last.Status.Status == dbos.WorkflowStatusError {
		ended, err := closedMarkFor(last.Status)
		if err != nil {
			return cancelMark{}, err
		}

		closed = append(closed, ended)
	}

	return markRunCancel(c.flow, c.dir, last.Status.ID, ItemInput{Item: item, Project: project}, closed...)
}

// releaseUnowned releases the worktree and the claim of a canceled run, under probe.lock, when it takes the engine lock: no engine runs.
// A running engine does it on its next tick, and an engine that stops first leaves the cancel mark, so the next start does it.
// a is the attempt of the cancel mark: the run with the token it held at the cancel.
// The release keeps the values of ctx and drops its cancel, so a caller that stops does not cut a release in half.
func (c *Client) releaseUnowned(ctx context.Context, a *attempt) error {
	held, err := holdEngine(c.dir)
	if errors.Is(err, ErrStateBusy) {
		return nil
	}

	if err != nil {
		return err
	}

	// No engine runs the run, so no live wait can turn off its queued merge.
	ctx = context.WithoutCancel(ctx)
	off := disarmCanceled(ctx, c.store().List, c.give.Merge, a.id)

	return errors.Join(off, c.giveBackUnlessHeld(ctx, a), held.Unlock())
}

// giveBackUnlessHeld is giveBack, unless an agent that an earlier engine left still runs. The claim then gets one more lease, the cancel mark stays,
// and progress says which process holds the item. The next engine ends the process and gives the item back.
func (c *Client) giveBackUnlessHeld(ctx context.Context, a *attempt) error {
	agent, err := recordedAgent(ctx, c.dir, a.in.Project, a.in.Item)
	if err != nil {
		return err
	}

	if agent == nil {
		return c.giveBack(ctx, a)
	}

	_, noted := noteHeld(c.store(), c.dir, a.id, a.owner)

	var said error
	if c.progress != nil {
		_, said = fmt.Fprintf(c.progress, "%s. The next beehest run stops that process if it can, and gives them back\n", heldText(a.id, agent))
	}

	return errors.Join(c.renewHeld(ctx, a), noted, said)
}

// giveBack releases the worktree and the claim of a canceled attempt with its token, then removes the files of the run that hold that token.
func (c *Client) giveBack(ctx context.Context, a *attempt) error {
	owner, err := c.giveHeld(ctx, a)
	if err != nil {
		return err
	}

	return forgetAttempt(c.flow, c.dir, a.id, owner)
}

// giveOwned releases the claim of the attempt with its token, and removes the worktree unless another run uses it.
func (c *Client) giveOwned(ctx context.Context, a *attempt, owner string) error {
	return c.give.giveBack(ctx, c.logger, a.in.Project, a.in.Item, owner, func() (string, error) { return userOf(c.store(), a, owner) })
}

// OpenRun is what the store holds about the open run of an item: its id, its pinned workflow file and the sandbox mode that it uses.
type OpenRun struct {
	// Open is false when the item has no open run. Run, File and Sandbox are then empty.
	Open bool
	// Run is the id of the run.
	Run string
	// Project is the project of the run.
	Project string
	// File is the workflow file that the run pinned. It is empty when the run uses no file.
	File string
	// Sandbox is the mode that the run uses, as ItemInput.UsedSandbox says.
	Sandbox model.SandboxMode
	// Delayed is true when the run waits in a debounce window and has not started.
	Delayed bool
	// Pass is true when the run is a pass of a round. A pass belongs to an item with rounds.
	Pass bool
}

// OpenRun returns the open run of the item. For an item with rounds it is the open pass when a pass is open. It reads the store and launches nothing.
func (c *Client) OpenRun(item string) (OpenRun, error) {
	if err := checkItemID(item); err != nil {
		return OpenRun{}, err
	}

	// An item with rounds is read as the round is: its open run can be a pass, which a start must name.
	last, err := c.newest(item)
	if errors.Is(err, errNoRun) || err == nil && last.terminal() {
		return OpenRun{}, nil
	}

	if err != nil {
		return OpenRun{}, err
	}

	in, err := last.input()
	_, _, isPass := passOfRun(last.Status.ID)

	return OpenRun{Open: true, Run: last.Status.ID, Project: in.Project, File: in.File, Sandbox: in.UsedSandbox(), Delayed: last.delayed(), Pass: isPass}, err
}

// latest returns the newest run of an item, and refuses a run that another version of beehest started.
func (c *Client) latest(item string) (run, error) {
	return latestOf(c.store(), c.version, item)
}

// newest returns the newest run of an item, whatever build started it. For a round item it is the newest of the run of the round and its passes, so a move or a join reaches the open pass.
func (c *Client) newest(item string) (run, error) {
	if base, isRound := model.RoundKey(item); isRound {
		return roundRunOf(c.store(), base)
	}

	return newestOf(c.store(), item)
}

// latestOf returns the newest run of an item, and refuses a run that a build of another version started.
func latestOf(client storeView, version, item string) (run, error) {
	last, err := newestOf(client, item)
	if err != nil {
		return run{}, err
	}

	return notStranded(last, version)
}

// runAsItemError is the error of a run id that a command got as an item id.
type runAsItemError struct{ text string }

func (e *runAsItemError) Error() string { return e.text }

func (e *runAsItemError) Unwrap() error { return errNoRun }

// noRunError is the error of an id that has no run as an item. An id of a run in the store gets the state of that run and its item.
func noRunError(client storeView, id string) error {
	none := fmt.Errorf("%w: start item %s with beehest run %s <project>", errNoRun, id, id)
	if !runIDForm.MatchString(id) {
		return none
	}

	rows, err := client.List(dbos.WithFilterWorkflowIDs(id), dbos.WithFilterName(itemName), dbos.WithFilterLoadInput(true), dbos.WithFilterLoadOutput(true))
	if err != nil {
		return fmt.Errorf("read run %s: %w", id, err)
	}

	if len(rows) == 0 {
		return none
	}

	return runAsItem(client, run{Status: rows[0]})
}

// runAsItem is the error of the run named, whose id a command got as an item id: its state, its item and what to do with the item.
func runAsItem(client storeView, named run) error {
	in, err := named.input()
	if err != nil {
		return err
	}

	meant, err := meantRun(client, in.Item)

	switch {
	case errors.Is(err, errNoRun):
		meant = named
	case err != nil:
		return err
	}

	return &runAsItemError{fmt.Sprintf("%s is a run id, not an item id: that run of item %s is %s. %s", named.Status.ID, in.Item, settledState(named), nextStep(meant, in.Item))}
}

// reachOf returns the run that an answer or a message to an item reaches: the run of the round for a round item, which can be a pass, and the newest run for any other item.
// It refuses a run that a build of another version started.
func reachOf(client storeView, version, item string) (run, error) {
	base, isRound := model.RoundKey(item)
	if !isRound {
		return latestOf(client, version, item)
	}

	last, err := roundRunOf(client, base)
	if err != nil {
		return run{}, err
	}

	return notStranded(last, version)
}

// notStranded returns the run, or the stranded error when a build of another version started it and it is open.
func notStranded(last run, version string) (run, error) {
	if last.Status.ApplicationVersion != version && !last.terminal() {
		return run{}, strandedError(last, version)
	}

	return last, nil
}

// newestOf returns the newest run of an item, whatever build started it.
func newestOf(client storeView, item string) (run, error) {
	if bad := checkItemID(item); bad != nil {
		return run{}, badItemError(client, item, bad)
	}

	last, found, err := latestRun(client, item)
	if err != nil {
		return run{}, err
	}

	if !found {
		return run{}, noRunError(client, item)
	}

	return last, nil
}
