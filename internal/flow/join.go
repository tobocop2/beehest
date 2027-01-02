package flow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/inbox"
)

const (
	// joinPoll is how often a joining run reads the store, when the clock names no interval.
	joinPoll = time.Second
	// engineGone is how long no engine may hold the state folder before a joining run stops waiting, when the clock names no time.
	engineGone = 10 * time.Second
)

// errOtherBuild is returned when the engine that runs is not this build. It dequeues only runs of its own version, so a run for another build would wait for ever.
var errOtherBuild = errors.New("the engine that runs is another build")

// errOtherConfig is returned when the engine that runs loaded another config than the client.
var errOtherConfig = errors.New("the engine that runs holds another config")

// EngineGoneError is returned when the engine that held the state folder stops while a joined run waits. The run stays open, and the next engine of the same build recovers it: beehest run takes over at once.
type EngineGoneError struct {
	// Run is the id of the run that the call waited for. A start with RunContinues waits for that run again.
	Run string
}

func (EngineGoneError) Error() string { return "the engine stopped before the run ended" }

// attemptPlan says what a run call does for an item: join the run with the id Join, or start attempt Attempt.
// Move is true when the run to join is stored under another build, and the caller moves it to this build first.
type attemptPlan struct {
	Join    string
	Attempt int
	Move    bool
}

// planOf decides what a run call does with the latest run of the item. The engine that runs the item and the client that joins it both ask here.
// An open run is joined. A run that the launch of this engine resumed, and that ended since, answers the call. A failed run is refused: only beehest resume continues it.
// A finished or canceled run, or no run, starts the next attempt.
func planOf(last run, found bool, in ItemInput, version string, resumed bool) (attemptPlan, error) {
	switch {
	case found && in.Debounce > 0 && last.delayed():
		return bouncePlan(last, in, version)
	case found && !last.terminal():
		return joinPlan(last, in, version)
	case found && resumed:
		return attemptPlan{Join: last.Status.ID}, nil
	case found && last.failed():
		return attemptPlan{}, failedError(last, in.Item, version)
	}

	return attemptPlan{Attempt: last.Attempt + 1}, nil
}

// bouncePlan names the delayed run that a debounced start takes over: the start pushes the delay of that run back and replaces its input, and the run keeps its attempt and its id.
// A delayed run has not started, so it is never moved to another build: a start from a build other than the one that stored the run is refused, and the run keeps its input and its version.
// It also refuses a run of another project.
func bouncePlan(delayed run, in ItemInput, version string) (attemptPlan, error) {
	if err := startProject(delayed, in.Item, in.Project, version); err != nil {
		return attemptPlan{}, err
	}

	if delayed.Status.ApplicationVersion != version {
		return attemptPlan{}, namedVersions(fmt.Errorf("%w: %s waits for its debounce window under the build that stored it. End it there with %s, then start again", errStranded, delayed.Status.ID, cancelCommand(delayed, in.Item)), delayed, version)
	}

	return attemptPlan{Attempt: delayed.Attempt}, nil
}

// continuedPlan joins the run that the start continues, open or ended. It never plans an attempt, so a run that ends at any moment before the join gives its result and does not run again.
func (c *Client) continuedPlan(in ItemInput) (attemptPlan, error) {
	awaited, err := c.runWithID(in.Continues)
	if err != nil {
		return attemptPlan{}, err
	}

	if _, _, isPass := passOfRun(awaited.Status.ID); isPass && !awaited.terminal() {
		if err := c.refuseStrandedPass(in.Item, awaited); err != nil {
			return attemptPlan{}, err
		}
	}

	plan, err := joinPlan(awaited, in, c.version)
	plan.Move = plan.Move && !awaited.terminal()

	return plan, err
}

// joinPlan joins an open run. It refuses a run of another project. A run stored under another version joins after a move, which decides by the module versions.
func joinPlan(open run, in ItemInput, version string) (attemptPlan, error) {
	if err := startProject(open, in.Item, in.Project, version); err != nil {
		return attemptPlan{}, err
	}

	return attemptPlan{Join: open.Status.ID, Move: open.Status.ApplicationVersion != version}, nil
}

// startProject refuses a start for a project other than the one that the open run of the item uses.
func startProject(open run, item, project, version string) error {
	held, err := open.project()
	if err != nil {
		return err
	}

	if held != project {
		return conflictError(open, item, held, project, version)
	}

	return nil
}

// moveNamed moves the run that a start continues to this build when the plan says so. It uses the check and the restamp of beehest resume --on-this-build,
// so the run moves only when every module that the run used has the same version here, and the refusal names the module.
// The read of the run, the check and the move run under probe.lock, so a second mover waits, reads the run on this build and moves nothing.
// An empty name moves the newest run of the item.
func (c *Client) moveNamed(ctx context.Context, plan attemptPlan, item, named string) error {
	if !plan.Move {
		return nil
	}

	return c.underProbe(func() error { return c.moveHeld(ctx, item, named) })
}

// moveHeld is the move while probe.lock is held. It reads the run again: a run that another mover already put on this build needs no move.
func (c *Client) moveHeld(ctx context.Context, item, named string) error {
	last, move, err := c.movable(ctx, item, named)
	if err != nil || !move {
		return err
	}

	// The cancel and the release bound their own work, as beehest resume --on-this-build does with no context.
	return c.cancelAndReopenHeld(item, last, nil) //nolint:contextcheck // see the comment above
}

// movable reads the run that a move acts on, reports whether it has to move, and refuses a run that cannot. It changes nothing.
// A start that names a run reads that run and no other: when it is over, nothing moves and the join gives its end.
func (c *Client) movable(ctx context.Context, item, named string) (run, bool, error) {
	last, err := c.runToMove(item, named)
	if err != nil || last.Status.ApplicationVersion == c.version || last.terminal() && named != "" {
		return last, false, err
	}

	if last.terminal() {
		return last, false, fmt.Errorf("%w: %s ended before it could move to this build. %s", ErrWrongState, last.Status.ID, movedStep(last, item))
	}

	if err := c.requireMovable(ctx, item, last); err != nil {
		return last, false, namedVersions(err, last, c.version)
	}

	return last, true, nil
}

// CheckStart returns the refusal that a start of the item on an engine of the caller would give, from what the store holds. It changes nothing,
// so a caller asks before it opens its engine: the launch of an engine recovers every open run, and a refused start must not do that.
func (c *Client) CheckStart(ctx context.Context, item, project, file string, options ...RunOption) error {
	in, err := c.checkedInput(item, project, file, options)
	if err != nil {
		return err
	}

	last, found, err := latestRun(c.store(), in.Item)
	if err != nil {
		return err
	}

	if found && in.replacesOnly(last) {
		return cmp.Or(startProject(last, in.Item, in.Project, c.version), refuseUncappedRound(c.uncappedRound, in.Item))
	}

	return c.checkPlan(ctx, last, found, in)
}

// checkPlan returns the refusal of the plan of the start, and of the move of the run to this build when the plan needs one.
func (c *Client) checkPlan(ctx context.Context, last run, found bool, in ItemInput) error {
	plan, err := c.startPlan(last, found, in, false)
	if err != nil || !plan.Move {
		return err
	}

	_, _, err = c.movable(ctx, in.Item, in.Continues)

	return err
}

// runToMove reads the run that the move acts on: the run that the start names, or the newest run of the item when it names none.
func (c *Client) runToMove(item, named string) (run, error) {
	if named != "" {
		return c.runWithID(named)
	}

	return c.newest(item)
}

// namedVersions adds the stored version and this version to the refusal of a run that this build cannot replay.
func namedVersions(err error, stored run, version string) error {
	if !errors.Is(err, errStranded) {
		return err
	}

	return fmt.Errorf("%w. The run started under version %s and this is %s", err, stored.Status.ApplicationVersion, version)
}

// EngineRuns reports whether an engine holds the state folder, as beehest serve or another beehest run does.
func (c *Client) EngineRuns() (bool, error) {
	return engineRuns(c.dir, c.progress)
}

// Engine reports whether an engine holds the state folder, and what that engine says about itself: its mode, its pid and its start time.
// The lock decides whether an engine runs. The description of an engine that stopped is never returned.
func (c *Client) Engine() (EngineInfo, bool, error) {
	running, live, err := engineState(c.dir, c.progress)
	info := live.EngineInfo
	info.OtherConfig = configDiffers(c.configDigest, info.Config)

	return info, running, err
}

// ServeContinues reports whether a live beehest serve of this build holds the state folder. A state that cannot be read reports false.
func (c *Client) ServeContinues() bool {
	info, running, err := c.Engine()

	return err == nil && running && info.Mode == ModeServe && c.sameBuildAsEngine() == nil
}

// JoinRun gives the item to the engine that holds the state folder and waits for its result.
// The run enters the items queue with the id of its attempt, so two joins of one item make one run. The engine dequeues it, and agents.max_concurrent applies.
// The run picks its login at its first agent step, as a run that beehest run starts does. When no engine holds the state folder for a while, the call returns an EngineGoneError with the id of the run, and the run stays open.
func (c *Client) JoinRun(ctx context.Context, item, project, file string, options ...RunOption) (ItemResult, error) {
	in, err := c.joinInput(item, project, file, options)
	if err != nil {
		return ItemResult{}, err
	}

	handle, err := c.planAndHandle(ctx, in)
	if err != nil {
		return ItemResult{}, err
	}

	if in.OnJoined != nil {
		in.OnJoined()
	}

	return c.await(ctx, handle, item)
}

// joinInput pins the workflow file and refuses an input, or an engine of another build, that the start cannot use.
func (c *Client) joinInput(item, project, file string, options []RunOption) (ItemInput, error) {
	in, err := c.checkedInput(item, project, file, options)
	if err != nil {
		return ItemInput{}, err
	}

	return in, c.engineServes(in)
}

// replacesOnly reports whether the start cancels this run and starts the next attempt, so that only the project of the run can refuse it.
// A delayed run that a debounced start takes over stays.
func (in ItemInput) replacesOnly(last run) bool {
	return in.replaces() && !last.terminal() && (in.Debounce == 0 || !last.delayed())
}

// checkedInput pins the workflow file and refuses an input that no start can use.
func (c *Client) checkedInput(item, project, file string, options []RunOption) (ItemInput, error) {
	in, err := pinnedInput(c.checker, item, project, file, options...)
	if err != nil {
		return ItemInput{}, err
	}

	return in, in.check()
}

// engineServes refuses an engine of another build, which cannot run the item. A start that continues an ended run needs no engine: the store holds the result.
func (c *Client) engineServes(in ItemInput) error {
	if in.Continues != "" {
		awaited, err := c.runWithID(in.Continues)
		if err != nil || awaited.terminal() {
			return err
		}
	}

	return c.sameBuildAsEngine()
}

// planAndHandle plans the attempt for the item and returns the run to wait for.
func (c *Client) planAndHandle(ctx context.Context, in ItemInput) (dbos.WorkflowHandle[ItemResult], error) {
	var handle dbos.WorkflowHandle[ItemResult]

	err := c.underReplace(in, func() error { //nolint:contextcheck // the cancel and the release bound their own work, as in moveHeld
		var err error

		handle, err = c.planHandle(ctx, in)

		return err
	})

	return handle, err
}

// planHandle reads the newest run of the item, decides what the call does with it, and returns the run to wait for.
// It reads the messages before the run, so each message that it finds for a run that does not exist yet was sent to an earlier run with the same id.
func (c *Client) planHandle(ctx context.Context, in ItemInput) (dbos.WorkflowHandle[ItemResult], error) {
	held, err := c.inbox.Runs(ctx)
	if err != nil {
		return nil, err
	}

	last, found, err := latestRun(c.store(), in.Item)
	if err != nil {
		return nil, err
	}

	plan, err := c.startPlan(last, found, in, false)
	if err == nil && plan.Attempt > last.Attempt {
		err = c.inbox.ForgetHeld(ctx, messagesHeldFor(held, runID(in.Item, plan.Attempt)))
	}

	if err != nil {
		return nil, err
	}

	return c.moveAndHandle(ctx, plan, in, last, found)
}

// messagesHeldFor returns the entry of the run with this id, if it has one.
func messagesHeldFor(held []inbox.Held, id string) []inbox.Held {
	return slices.DeleteFunc(slices.Clone(held), func(one inbox.Held) bool { return one.Run != id })
}

// moveAndHandle does what the plan says: it moves the run of another build to this build, then joins the run or queues the next attempt.
func (c *Client) moveAndHandle(ctx context.Context, plan attemptPlan, in ItemInput, last run, found bool) (dbos.WorkflowHandle[ItemResult], error) {
	if err := c.moveInStart(ctx, plan, in); err != nil {
		return nil, err
	}

	in, err := in.withBaseOf(last, found)
	if err != nil {
		return nil, err
	}

	return c.handleOf(plan, in)
}

// sameBuildAsEngine refuses a build that differs from the version of the live engine.
// The engine writes its version into the version file, so the check reads the version that runs. When no engine holds the state folder, the check reads the newest version that an engine registered.
func (c *Client) sameBuildAsEngine() error {
	live, err := c.liveVersion()
	if err != nil {
		return err
	}

	if live != c.version {
		return fmt.Errorf("%w: restart beehest serve (it runs %s and this is %s)", errOtherBuild, live, c.version)
	}

	return nil
}

// liveVersion returns the version of the engine that holds the state folder. With no live engine, or one that is shutting down, it returns the newest version that an engine registered.
func (c *Client) liveVersion() (string, error) {
	running, live, err := engineState(c.dir, c.progress)
	if err != nil {
		return "", err
	}

	if running && live.Version != "" {
		return live.Version, nil
	}

	latest, err := dbos.GetLatestApplicationVersion(c.flow)
	if err != nil {
		return "", fmt.Errorf("read the version of the engine: %w", err)
	}

	return latest.Name, nil
}

// engineForStart reads the engine that holds the state folder. A start that replaces holds probe.lock already.
func (c *Client) engineForStart(in ItemInput) (liveEngine, error) {
	if in.replaces() {
		_, live, err := engineStateHeld(c.dir)

		return live, err
	}

	_, live, err := engineState(c.dir, c.progress)

	return live, err
}

// sameConfigAsEngine refuses a start when the engine that runs loaded another config than this client. The engine reads the config once, so a run that it starts would use the old values.
// A start that replaces holds probe.lock already, so it reads the engine under that lock.
func (c *Client) sameConfigAsEngine(in ItemInput) error {
	if c.configDigest == "" {
		return nil
	}

	live, err := c.engineForStart(in)
	if err != nil {
		return err
	}

	if configDiffers(c.configDigest, live.Config) {
		return fmt.Errorf("%w: the config folder or the BEEHEST_ environment differs from what the engine loaded at its start. Restart beehest serve, or wait for the engine of beehest run to end, then start the item again", errOtherConfig)
	}

	return nil
}

// handleOf retrieves the run to join, or starts the next attempt. A new attempt needs an engine that loaded the config of this client: an open run keeps the config that it started with and joins.
func (c *Client) handleOf(plan attemptPlan, in ItemInput) (dbos.WorkflowHandle[ItemResult], error) {
	if plan.Join != "" {
		return retrieve[ItemResult](c.store(), plan.Join)
	}

	if err := c.sameConfigAsEngine(in); err != nil {
		return nil, err
	}

	return c.startAttempt(plan, in)
}

// startAttempt enqueues the next attempt for the version of this build, or hands it to the debounce.
func (c *Client) startAttempt(plan attemptPlan, in ItemInput) (dbos.WorkflowHandle[ItemResult], error) {
	in = in.withGitFolder(c.give.GitFolders, c.give.Repository)

	if in.Debounce > 0 {
		return c.debounce(in, plan.Attempt)
	}

	handle, err := dbos.Enqueue[ItemResult](c.flow, rootsQueueName, itemName, in.startedIn(c.dir),
		dbos.WithEnqueueWorkflowID(runID(in.Item, plan.Attempt)), dbos.WithEnqueueApplicationVersion(c.version))
	if err != nil {
		return nil, fmt.Errorf("queue the run of item %s: %w", in.Item, err)
	}

	return handle, nil
}

// await waits for the result of the run. A run in the queue waits for ever when no engine takes it, so each poll reads the status of the run and checks for an engine of this build. The check holds probe.lock for microseconds and never meets an engine that is starting, so a poll each second is cheap and safe.
// The loop runs in the caller, so it ends with ctx and leaves no poller behind.
func (c *Client) await(ctx context.Context, handle dbos.WorkflowHandle[ItemResult], item string) (ItemResult, error) {
	poll := cmp.Or(c.give.Clock.Poll, joinPoll)
	watch := c.watchEngine(item, handle.GetWorkflowID())
	ticker := time.NewTicker(poll)

	defer ticker.Stop()

	for {
		result, done, err := watch.poll(handle)
		if done || err != nil {
			return result, err
		}

		select {
		case <-ctx.Done():
			return ItemResult{}, ctx.Err()
		case <-ticker.C:
		}
	}
}

// watchEngine returns the watch of a run for its engine. Its checks say on Progress what they wait for.
func (c *Client) watchEngine(item, run string) engineWatch {
	return engineWatch{dir: c.dir, out: c.progress, view: c.store(), grace: cmp.Or(c.give.Clock.Gone, engineGone), item: item, run: run, build: c.sameBuildAsEngine}
}

// poll reads the run once. It returns done with the result when the run ended, and an error when the status cannot be read or no engine holds the state folder for the grace time.
func (w *engineWatch) poll(handle dbos.WorkflowHandle[ItemResult]) (ItemResult, bool, error) {
	status, err := settledStatus(w.view, handle)
	if err != nil {
		return ItemResult{}, false, fmt.Errorf("item %s: read the status of the run: %w", w.item, err)
	}

	if (run{Status: status}).terminal() {
		result, resultErr := handle.GetResult()
		out, outErr := outcome{result, resultErr}.unwrap(w.item)

		return out, true, outErr
	}

	return ItemResult{}, false, w.check()
}

// outcome is what a run ended with.
type outcome struct {
	result ItemResult
	err    error
}

// unwrap returns the result of the run, or its error named after the item.
func (o outcome) unwrap(item string) (ItemResult, error) {
	if o.err != nil {
		return ItemResult{}, fmt.Errorf("item %s: %w", item, o.err)
	}

	return o.result, nil
}

// engineWatch counts how long no engine holds the state folder. While an engine holds it, the watch asks build whether that engine runs this build.
type engineWatch struct {
	out   io.Writer
	dir   string
	view  storeView
	item  string
	run   string
	grace time.Duration
	since time.Time
	build func() error
}

// check returns an EngineGoneError when no engine has held the state folder for the whole grace time, and the error of build when the engine that holds it runs another build.
func (w *engineWatch) check() error {
	running, err := engineRuns(w.dir, w.out)
	if err != nil {
		return err
	}

	if running {
		w.since = time.Time{}

		return w.build()
	}

	if w.since.IsZero() {
		w.since = time.Now()
	}

	if time.Since(w.since) >= w.grace {
		return EngineGoneError{Run: w.run}
	}

	return nil
}
