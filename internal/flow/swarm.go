package flow

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/workflow"
)

const (
	// itemsQueueName is the queue of the items that spawn starts at depth 1. Each deeper level has a queue of its own, items.<depth>.
	// Each has agents.max_concurrent places (itemsLimit), so N children do not start N claims and N gates at once.
	itemsQueueName = "items"
	// rootsQueueName is the queue of the runs that a user started, at depth 0, with the same number of places.
	rootsQueueName = "roots"
	// defaultEntry is the function that runs an item: main for an item that a user started, and the default entry of spawn.
	defaultEntry = "main"
	// finishEntry is the optional function that the engine calls after main on every end of the run except a cancel.
	finishEntry = "finish"
	failReturn  = "return"
	failRaise   = "raise"
	// deadlineError is the error of a run that was still open at the deadline of a gather.
	deadlineError = "deadline"
	// endedAs starts the error of a run that ended with no error of its own. The status follows.
	endedAs = "the run ended as "
	// cancelSuffix ends the name of the step that cancels the runs that were open at the deadline of a gather, after the name of the gather step.
	cancelSuffix = ".cancel"
	// openSuffix ends the name of the step that records whether the run of a cancel call is open, after the name of the cancel step.
	openSuffix = ".open"
	// cancelKind is the step kind of the cancel builtin.
	cancelKind = "cancel"
	// gatherKind is the step kind of the gather builtin.
	gatherKind = "gather"
	// nameKeyword is the keyword of a builtin call that names its step. The keywords below are those that more than one builtin takes.
	nameKeyword    = "name"
	runKeyword     = "run"
	hostKeyword    = "host"
	headKeyword    = "head"
	baseKeyword    = "base"
	pinBaseKeyword = "pin_base"
	atKeyword      = "at"
	bodyKeyword    = "body"
	titleKeyword   = "title"
	severityField  = "severity"
	numberField    = "number"
	changedField   = "changed"
	holdKeyword    = "hold"
	authorField    = "author"
	stepField      = "step"
	codeField      = "code"
	ownKeyword     = "own"
	reasonKey      = "reason"
	timeoutKeyword = "timeout"
	statusKeyword  = "status"
	// maxNewProcessesKeyword is the keyword of a command call that caps the new processes of the program.
	maxNewProcessesKeyword = "max_new_processes"
	// slotsKeyword is the keyword of a command call that names the slot class of its host job.
	slotsKeyword = "slots"
	// retriesKeyword, backoffKeyword and failureKeyword are the keywords of the retry policy of a call and of what a command does with an error of its step.
	retriesKeyword = "retries"
	backoffKeyword = "backoff"
	failureKeyword = "failure"
)

// spawnedRun is what the spawn step records for one item: the run that gather waits for, and whether spawn starts it. A run that finished before is reused, and Start is false.
type spawnedRun struct {
	Item  string `json:"item"`
	Run   string `json:"run"`
	Login string `json:"login,omitempty"`
	Start bool   `json:"start,omitempty"`
	// Priority is the place of the run in the items queue. The plan records it, so a replay queues the run with the same place. A plan with none gives 0.
	Priority uint `json:"priority,omitempty"`
	// Retries is how many more times gather starts the run of the item again after a failure. The plan of spawn records it, and gather reads it from that plan,
	// never from the value that the workflow holds.
	Retries int `json:"retries,omitempty"`
	// StartLimited says that the run waits for the start limit of its project: a lane of a round whose project sets lane_start_gap_minutes.
	StartLimited bool `json:"start_limited,omitempty"`
	// earlier holds the ids of the failed attempts before this run, for the cost of its result. No record holds it: a replay of the starts again rebuilds it.
	earlier []string
}

// childOutcome is how one spawned run ended, as the gather step records it. Error is empty for a run that succeeded.
type childOutcome struct {
	Item     string   `json:"item"`
	OK       bool     `json:"ok"`
	Error    string   `json:"error,omitempty"`
	Merge    string   `json:"merge,omitempty"`
	SentBack string   `json:"sent_back,omitempty"`
	Closed   string   `json:"closed,omitempty"`
	Stopped  *Stopped `json:"stopped,omitempty"`
	// CostUSD is the spend of the run and of every run below it, in dollars, read when the wait ended.
	CostUSD float64 `json:"cost_usd"`
	// CostEstimated says that a part of CostUSD is an estimate, and CostUnknown that a part of the spend has no price. A record of an older build has neither mark.
	CostEstimated bool `json:"cost_estimated,omitempty"`
	CostUnknown   bool `json:"cost_unknown,omitempty"`
	// Value is the JSON text that the entry function of the run returned. It is empty when the run returned None, and for a run that did not succeed.
	Value json.RawMessage `json:"value,omitempty"`
	// Attempts is the number of runs of the item that the gather waited for: 1, and one more for each start again after a failure.
	Attempts int `json:"attempts,omitempty"`
	// Open is true for a run that was still open at the deadline of a gather with on_timeout "return".
	Open bool `json:"open,omitempty"`
}

// gathered is the output of the gather step: the outcome of each run in the order of the call. Failed holds the error that failure="raise" raises after the step.
type gathered struct {
	Outcomes []childOutcome `json:"outcomes"`
	Failed   string         `json:"failed,omitempty"`
	// Canceled holds the ids of the runs that the raise canceled. A resume of the parent reopens a canceled run only when its id is here.
	Canceled []string `json:"canceled,omitempty"`
	// Retry holds the places in the runs of the call of the runs that failed with retries left. The gather starts each one again and waits once more.
	Retry []int `json:"retry,omitempty"`
	// Expired holds the ids of the runs that were open at the deadline of a gather with on_timeout "cancel". The step after the wait cancels them,
	// so the record of the outcomes comes before any cancel and a replay reads each of them as "deadline".
	Expired []string `json:"expired,omitempty"`
	// Deadline is the deadline that the wait used, in Unix milliseconds, or 0 for a wait with no deadline. Each wait of a call records the same one.
	Deadline int64 `json:"deadline,omitempty"`
}

// spawn starts the items as runs of the same workflow file and returns their run ids. Each run executes the function entry(item) on the bytes that this run pinned.
func (s *script) spawn(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	call := spawnCall{entry: defaultEntry}

	if err := unpack(b, args, kwargs, map[string]any{
		workflow.ItemsKeyword: &call.items, "entry": &call.entry, baseKeyword: &call.base, nameKeyword: &call.label, retriesKeyword: &call.retries, workflow.OnOpenKeyword: &call.onOpen, workflow.AgainKeyword: &call.again,
	}); err != nil {
		return nil, err
	}

	plan, err := s.retriedRuns(call)
	if err != nil {
		return nil, err
	}

	if err := s.startRuns(plan, call.entry, s.childBase(call.base)); err != nil {
		return nil, err
	}

	s.spawned = append(s.spawned, plan...)

	return runsValue(plan), nil
}

// childRuns reads the arguments of a gather call, refuses a run that this run did not spawn, and returns the runs as the plan of spawn recorded them.
func (s *script) childRuns(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (gatherCall, []spawnedRun, error) {
	call, refs, err := unpackGather(b, args, kwargs)
	if err != nil {
		return call, nil, err
	}

	recorded, err := s.checkChildren(refs)

	return call, recorded, err
}

// checkChildren refuses a run that no spawn call of this run returned, and returns each run as the plan of spawn recorded it, with its retries.
// It reads no store: the plan of each spawn is a recorded step, so a replay of this run lists the same runs.
func (s *script) checkChildren(refs []spawnedRun) ([]spawnedRun, error) {
	recorded := make([]spawnedRun, len(refs))

	for i, ref := range refs {
		at := slices.IndexFunc(s.spawned, func(one spawnedRun) bool { return one.Item == ref.Item && one.Run == ref.Run })
		if at < 0 {
			return nil, fmt.Errorf("run %s is not a child of this run. Pass the runs that spawn returned", ref.Run)
		}

		recorded[i] = s.spawned[at]
	}

	return recorded, nil
}

// spawnCall is the arguments of a spawn call.
type spawnCall struct {
	items starlark.Value
	// base is the round base that the settings of the workflow name. Empty means that the call names none, and nothing is checked.
	base         string
	entry, label string
	retries      int
	// onOpen is the on_open word of the call, as the call wrote it.
	onOpen string
	// again is the again word of the call: an item whose last run succeeded starts its next attempt in place of reusing that run.
	again bool
}

// checkBase refuses a spawn whose base is not the base of the round item that calls it. The children are cut at the base of the round item, so another base would cut them at one branch and merge them into another.
// An item that is no round item has no base of its own to compare, so the base of the call is the base of its children.
func (s *script) checkBase(base string) error {
	round, isRound := model.RoundBase(s.in.Item)
	if base == "" || !isRound || round == base {
		return nil
	}

	// The item is its kind and its base, so the item of the other base keeps the kind and the stream.
	return fmt.Errorf("the round item %s has the base %s, and the base given to spawn is %s. Start the round with the item %s%s, or change the round base setting to %s", s.in.Item, round, base, strings.TrimSuffix(s.in.Item, round), base, round)
}

// childBase is the base that the worktree of each child is cut at, and the workflow passes the same text to the gate of the child: the base of the call, else the base of the round item, else none.
func (s *script) childBase(base string) string {
	round, _ := model.RoundBase(s.in.Item)

	return cmp.Or(base, round)
}

// planRuns checks the arguments of a spawn call, then records the plan of the runs as one step.
func (s *script) planRuns(call spawnCall) ([]spawnedRun, error) {
	policy, err := workflow.OpenPolicy(call.onOpen)
	if err != nil {
		return nil, err //nolint:wrapcheck // the sentence of the check is the same at every entry point
	}

	ids, err := s.spawnIDs(call.items)
	if err != nil {
		return nil, err
	}

	if err := s.checkBase(call.base); err != nil {
		return nil, err
	}

	if !s.sources.Defines(call.entry) {
		return nil, fmt.Errorf("entry %q is not a function of the workflow file. Add def %s(item)", call.entry, call.entry)
	}

	return countedStep(s, "spawn", call.label, s.spawnPlan(ids, policy, call.again))
}

// spawnPlan is the step of a spawn call, which knows the run that spawns and what its earlier calls returned.
func (s *script) spawnPlan(ids []string, policy workflow.OnOpen, again bool) func(context.Context) ([]spawnedRun, error) {
	by := spawner{run: workflowID(s.ctx), returned: s.returnedRuns(), children: s.children}

	return func(c context.Context) ([]spawnedRun, error) { return s.e.planSpawn(c, s.in, ids, policy, again, by) }
}

// itemsQueueOf is the name of the items queue of the runs at a depth. A run that a user started is at depth 0 and has the queue roots, so no parent shares a queue with its children.
func itemsQueueOf(depth int) string {
	switch {
	case depth <= 0:
		return rootsQueueName
	case depth == 1:
		return itemsQueueName
	}

	return fmt.Sprintf("%s.%d", itemsQueueName, depth)
}

// spawnIDs reads the items argument.
func (s *script) spawnIDs(list starlark.Value) ([]string, error) {
	ids, err := workflow.Words(workflow.ItemsKeyword, list)
	if err != nil {
		return nil, err
	}

	seen := map[string]bool{}

	for _, id := range ids {
		if err := s.checkItem(id, seen); err != nil {
			return nil, err
		}

		seen[id] = true
	}

	return ids, nil
}

// checkItem refuses an item id that is not an item, the parent itself and an item that was listed before.
func (s *script) checkItem(id string, seen map[string]bool) error {
	if err := checkItemID(id); err != nil {
		return err
	}

	switch {
	case id == s.in.Item:
		return fmt.Errorf("item %s cannot spawn itself. Leave it out of items", id)
	case seen[id]:
		return fmt.Errorf("item %s is in items twice. List each item once", id)
	}

	return nil
}

// planSpawn decides, for each item, which run gather waits for. It is one recorded step, so a replay reads the plan, cancels nothing again and picks no login again.
// With the policy replace, the open run of an item is canceled first, so planOne finds a canceled run and plans the next attempt. A round item also writes its round and the planned runs to the ledger.
func (e *Engine) planSpawn(ctx context.Context, in ItemInput, ids []string, policy workflow.OnOpen, again bool, by spawner) ([]spawnedRun, error) {
	taken, err := e.loginsToOpen(in, by)
	if err != nil {
		return nil, err
	}

	plan, err := e.planItems(ctx, in, ids, taken, policy, again, by)
	if err != nil {
		return nil, err
	}

	return plan, e.recordRound(ctx, in.Item, plan)
}

// planItems plans each item of a spawn call. taken lists the logins that the picks must count before the first item, see loginsToOpen.
func (e *Engine) planItems(ctx context.Context, in ItemInput, ids, taken []string, policy workflow.OnOpen, again bool, by spawner) ([]spawnedRun, error) {
	plan := make([]spawnedRun, 0, len(ids))

	for _, id := range ids {
		one, goesOn, err := e.planItem(ctx, in, id, taken, policy, again, by)
		if err != nil {
			return nil, err
		}

		// A run that goes on counts for its login already: the store lists it as open, or loginsToOpen lists its login.
		if one.Start && !goesOn {
			taken = append(taken, one.Login)
		}

		plan = append(plan, one)
	}

	return plan, nil
}

// loginsToOpen lists the login of each ended child that the resumed run opens again and has not opened yet, in this spawn call or in a later one. A child that it does not open gives "", which counts for no login.
// The store lists no open run with such a login, so each pick of the call must be told. A later call that the script does not make only makes the pick prefer another login.
func (e *Engine) loginsToOpen(in ItemInput, by spawner) ([]string, error) {
	if by.children.idle() {
		return nil, nil
	}

	rows, err := e.asClient().childrenOfLine(by.run, e.listEnded)
	logins := make([]string, len(rows))

	for i := 0; i < len(rows) && err == nil; i++ {
		logins[i], err = e.loginToOpen(in, rows[i], by)
	}

	return logins, err
}

// loginToOpen returns the login of the ended child when the resumed run opens it again, else "".
// It takes the decision of the plan. With the policy replace no open run goes on, so the answer is an ended run or none.
func (e *Engine) loginToOpen(in ItemInput, child dbos.WorkflowStatus, by spawner) (string, error) {
	item, _ := itemOfRun(child.ID)

	one, _, err := e.ownOpenRun(in, item, workflow.OnOpenReplace, by)
	if one.Run != child.ID {
		return "", err
	}

	return one.Login, err
}

// listEnded lists the runs that match opts and that failed or were canceled.
func (e *Engine) listEnded(opts ...dbos.ListWorkflowsOption) ([]dbos.WorkflowStatus, error) {
	return e.store().List(append(opts, dbos.WithFilterStatus(dbos.WorkflowStatusError, dbos.WorkflowStatusCancelled, dbos.WorkflowStatusMaxRecoveryAttemptsExceeded))...)
}

// planItem plans one item of a spawn call: the run of it that goes on and that the call gets back, or the plan after the replace that the call asks for.
// goesOn says that the run is one that goes on, see ownOpenRun.
func (e *Engine) planItem(ctx context.Context, in ItemInput, id string, taken []string, policy workflow.OnOpen, again bool, by spawner) (one spawnedRun, goesOn bool, err error) {
	if one, goesOn, err = e.ownOpenRun(in, id, policy, by); goesOn || err != nil {
		return one, goesOn, err
	}

	one, err = e.planReplacing(ctx, in, id, taken, policy, again)

	return one, false, err
}

// returnedRuns is each run that the script holds: the runs that spawn and round_pass returned, and the latest attempt that gather or first_of started for one.
func (s *script) returnedRuns() []spawnedRun {
	runs := slices.Clone(s.spawned)
	for _, last := range s.retried {
		runs = append(runs, last.run)
	}

	return runs
}

// spawner is the run that plans a spawn call: its id, the runs that its script holds (see returnedRuns), and the opener of its children.
type spawner struct {
	run      string
	returned []spawnedRun
	children *childOpener
}

// goesOn reports whether a spawn that is planned again takes the last run of the item: an open run, unless the policy replaces it, or an ended one that the resumed run opens again.
func (by spawner) goesOn(last run, policy workflow.OnOpen) (bool, error) {
	if last.terminal() {
		return by.children.takesBack(last.Status)
	}

	return policy != workflow.OnOpenReplace, nil
}

// ownOpenRun is the run of the item that the spawning run, or a run that it was forked from, started, that its script does not hold and that goes on, and says whether there is one.
// A resume goes back to an early step and plans the later spawn calls again. Their runs are open then, or the start opens them again.
// With on_open="replace" an open run is replaced, as each open run is. An open run that another build stored is refused: no engine of this build starts it.
func (e *Engine) ownOpenRun(in ItemInput, id string, policy workflow.OnOpen, by spawner) (spawnedRun, bool, error) {
	last, found, err := latestRun(e.store(), id)
	if err != nil || !found || (!last.terminal() && last.Status.ApplicationVersion != e.version) ||
		slices.ContainsFunc(by.returned, func(one spawnedRun) bool { return one.Run == last.Status.ID }) {
		return spawnedRun{}, false, err
	}

	if on, err := by.goesOn(last, policy); err != nil || !on {
		return spawnedRun{}, false, err
	}

	if own, err := e.owns(by.run, last.Status); err != nil || !own {
		return spawnedRun{}, false, err
	}

	started, err := last.input()
	one := spawnedRun{Item: id, Run: last.Status.ID, Login: started.Login, Start: true, Priority: uint(last.Status.Priority), StartLimited: e.startLimited(in)}

	return one, true, err
}

// spawnCap is the deepest level at which a run of the project may start: its max_spawn_depth, at most the depth of the deepest items queue of the engine.
func (e *Engine) spawnCap(project string) int {
	return min(cmp.Or(e.facts(project).MaxSpawnDepth, config.DefaultMaxSpawnDepth), len(e.itemQueues)-1)
}

// planOne plans one item. An open run is refused, and so is an open pass of the round of a round item, as a joined run has no parent row and a cancel of the parent would not reach it.
// A failed last attempt is refused until beehest resume continues it. A run that finished with success is reused, unless again is true: the caller read the item as ready, so it starts the next attempt. A canceled run or no run starts the next attempt.
// taken lists the logins of the runs that this plan already starts: no run has them yet, so the pick must be told.
func (e *Engine) planOne(ctx context.Context, in ItemInput, id string, taken []string, again bool) (spawnedRun, error) {
	if err := e.refuseOpenPass(id); err != nil {
		return spawnedRun{}, err
	}

	last, found, err := latestRun(e.store(), id)

	switch {
	case err != nil:
		return spawnedRun{}, err
	case found && !last.terminal():
		return spawnedRun{}, openRunError(last, id, in.Project, e.version)
	case found && last.failed():
		return spawnedRun{}, e.asClient().replacedFailure(failedError(last, id, e.version), last, id)
	case found && last.Status.Status == dbos.WorkflowStatusSuccess && !again:
		return spawnedRun{Item: id, Run: last.Status.ID}, nil
	}

	return e.startOf(ctx, in, id, runID(id, last.Attempt+1), taken)
}

// refuseOpenPass refuses a round item whose round has an open pass: the pass is the run of the round, and a spawn does not join a run. A pass of another build names beehest round restart.
func (e *Engine) refuseOpenPass(id string) error {
	pass, err := e.asClient().passPlan(id, attemptPlan{})
	if err == nil && pass.Join != "" {
		return openRunRefusal(run{Status: dbos.WorkflowStatus{ID: pass.Join, ApplicationVersion: e.version}}, id, e.version)
	}

	return err
}

// startOf plans the start of the run run of an item: its login and its place in the items queue. A start one level below in past the cap of the project is refused.
func (e *Engine) startOf(ctx context.Context, in ItemInput, id, run string, taken []string) (spawnedRun, error) {
	if err := refuseUncappedRound(e.uncappedRound, id); err != nil {
		return spawnedRun{}, err
	}

	if limit := e.spawnCap(in.Project); in.Depth+1 > limit {
		return spawnedRun{}, fmt.Errorf("item %s would run at depth %d, and the project has a cap of %d. Raise max_spawn_depth in the project file, or spawn fewer levels", id, in.Depth+1, limit)
	}

	login, err := e.pickLogin(ctx, ItemInput{Item: id, Project: in.Project}, false, taken...)
	if err != nil {
		return spawnedRun{}, err
	}

	place, err := e.itemsPlace(ctx, in.Project, id)
	if err != nil {
		return spawnedRun{}, err
	}

	return spawnedRun{Item: id, Run: run, Login: login, Start: true, Priority: place, StartLimited: e.startLimited(in)}, nil
}

// startLimited reports whether a run that in spawns waits for a start limit. Only the lanes of a round are limited.
func (e *Engine) startLimited(in ItemInput) bool {
	return model.IsRoundItem(in.Item) && e.facts(in.Project).LaneStartGap > 0
}

// itemsPlace is the place of the run of an item in the items queue. It comes from the severity in the item fields, and a round item has no severity: no standing is at hand.
func (e *Engine) itemsPlace(ctx context.Context, project, id string) (uint, error) {
	fields, err := e.itemFields(ctx, project, id)
	if err != nil {
		return 0, fmt.Errorf("read the fields of item %s: %w", id, err)
	}

	return placeOf(severityOfItem(fields), false), nil
}

// openRunError tells why spawn does not start an item that has an open run, and how to end that run.
func openRunError(open run, item, project, version string) error {
	if err := startProject(open, item, project, version); err != nil {
		return err
	}

	return openRunRefusal(open, item, version)
}

// startRuns starts the runs of the plan as child workflows of this run, one level deeper, on the items queue of that depth. The call is outside a step, so the library records each child.
// A replay starts nothing that the first run started: the library returns the recorded child. The plan step refused a start past the deepest queue, so each start has a queue.
func (s *script) startRuns(plan []spawnedRun, entry, base string) error {
	parent, err := dbos.GetWorkflowID(s.ctx)
	if err != nil {
		return fmt.Errorf("read the id of the run of item %s: %w", s.in.Item, err)
	}

	for _, one := range plan {
		if !one.Start {
			continue
		}

		in := ItemInput{Item: one.Item, Project: s.in.Project, File: s.in.File, Files: s.in.Files, Login: one.Login, Entry: entry, Base: base, Depth: s.in.Depth + 1, Parent: parent, Sandbox: s.runMode(), StartLimited: one.StartLimited}

		if err := s.startRun(one, in); err != nil {
			return err
		}
	}

	return nil
}

// startRun starts one planned run with its input, as a child of this run on the items queue of the depth of its input. A child that the store holds already keeps its row,
// and a resumed run opens it again when it takes its end back. No step records that, so a replay looks again.
func (s *script) startRun(one spawnedRun, in ItemInput) error {
	in = in.withGitFolder(s.e.deps.GitFolders, s.e.deps.Repository)

	options := append(s.children.startOptions(), dbos.WithQueue(s.e.itemQueues[in.Depth]), dbos.WithWorkflowID(one.Run), dbos.WithPriority(one.Priority))
	if _, err := s.e.launch(s.ctx, in, options...); err != nil {
		return fmt.Errorf("start the run of item %s: %w", one.Item, err)
	}

	s.children.started[one.Run] = true

	if _, err := s.children.open(s.ctx, one.Run, time.Time{}); err != nil {
		return fmt.Errorf("open the run of item %s again: %w", one.Item, err)
	}

	return nil
}

// runsValue makes the value that spawn returns: runs, a list of structs with the fields item and run.
func runsValue(plan []spawnedRun) spawnResult {
	runs := make([]starlark.Value, len(plan))

	for i, one := range plan {
		runs[i] = runValue(one)
	}

	return spawnResult{starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{runsField: starlark.NewList(runs)})}
}

// runValue makes the struct of one run that spawn returned: the fields item and run.
func runValue(one spawnedRun) *starlarkstruct.Struct {
	return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{itemName: starlark.String(one.Item), runField: starlark.String(one.Run)})
}

// gather waits for the runs that spawn returned and returns how each ended. It reads the rows of all the runs in one recorded step and makes no GetResult call in
// the workflow, so the step ids of this run do not depend on how a child ended. With failure="raise" the step cancels the runs that are still open when it sees a run that failed,
// returns all the outcomes, and the call raises after the step.
func (s *script) gather(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	call, refs, err := s.childRuns(b, args, kwargs)
	if err != nil {
		return nil, err
	}

	done, err := s.waitFor(call, refs)
	if err != nil {
		return nil, err
	}

	if done.Failed != "" {
		return nil, errors.New(done.Failed)
	}

	return outcomesValue(done.Outcomes)
}

// gatherCall is the arguments of a gather call. wait and mode are the deadline of the group that timeout and on_timeout give.
type gatherCall struct {
	runs                               starlark.Value
	failure, timeout, onTimeout, label string
	wait                               time.Duration
	mode                               workflow.OnTimeout
}

// unpackGather reads and checks the arguments of a gather call, and returns the runs it names.
func unpackGather(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (gatherCall, []spawnedRun, error) {
	var call gatherCall

	if err := unpack(b, args, kwargs, map[string]any{
		runsField: &call.runs, failureKeyword: &call.failure, timeoutKeyword: &call.timeout, workflow.OnTimeoutKeyword: &call.onTimeout, nameKeyword: &call.label,
	}); err != nil {
		return call, nil, err
	}

	if err := call.check(); err != nil {
		return call, nil, err
	}

	refs, err := runRefs(call.runs)

	return call, refs, err
}

// check refuses a mode of a gather call that is not in its closed set, and reads the deadline of the group.
func (c *gatherCall) check() error {
	if !slices.Contains(workflow.FailureModes(), c.failure) {
		return fmt.Errorf("failure is %q. Use \"raise\" or \"return\"", c.failure)
	}

	var err error

	c.wait, c.mode, err = workflow.GroupDeadline(c.timeout, c.onTimeout)

	return err
}

// runRefs reads the runs argument: the struct that spawn returned, or a list of its run structs.
func runRefs(v starlark.Value) ([]spawnedRun, error) {
	if holder, ok := v.(starlark.HasAttrs); ok {
		if inner, err := holder.Attr("runs"); err == nil && inner != nil {
			v = inner
		}
	}

	return workflow.ListOfEach(v, oneRef, errors.New("runs must be the value that spawn returned"))
}

// oneRef reads one run struct: its item and its run id.
func oneRef(v starlark.Value) (spawnedRun, error) {
	holder, ok := v.(starlark.HasAttrs)
	if !ok {
		return spawnedRun{}, fmt.Errorf("runs must hold the runs that spawn returned, and %s is a %s", v, v.Type())
	}

	item, run := textAttr(holder, itemName), textAttr(holder, "run")
	if item == "" || run == "" {
		return spawnedRun{}, fmt.Errorf("runs must hold the runs that spawn returned, and %s has no item and run", v)
	}

	return spawnedRun{Item: item, Run: run}, nil
}

// textAttr reads a field of a struct as text. A missing field and a field that is not text give "".
func textAttr(holder starlark.HasAttrs, name string) string {
	value, err := holder.Attr(name)
	if err != nil || value == nil {
		return ""
	}

	text, _ := starlark.AsString(value)

	return text
}

// outcomesValue makes the struct that gather returns: results, a list of structs with the fields item, ok, error, merge, sent_back, closed, stopped, cost_usd,
// cost_estimated, cost_unknown, value, attempts and open.
// The value is what the entry function of the run returned, or None.
func outcomesValue(outcomes []childOutcome) (*starlarkstruct.Struct, error) {
	results := make([]starlark.Value, len(outcomes))

	for i, one := range outcomes {
		result, err := outcomeValue(one)
		if err != nil {
			return nil, err
		}

		results[i] = result
	}

	return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{"results": starlark.NewList(results)}), nil
}

// outcomeValue makes the struct of how one run ended, the fields of one result of gather and the outcome of first_of.
func outcomeValue(one childOutcome) (*starlarkstruct.Struct, error) {
	value, err := valueOf(one.Value)
	if err != nil {
		return nil, fmt.Errorf("read the value of the run of item %s: %w", one.Item, err)
	}

	return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
		itemName: starlark.String(one.Item), "ok": starlark.Bool(one.OK), "error": starlark.String(one.Error),
		mergeKey: starlark.String(one.Merge), "sent_back": starlark.String(one.SentBack), "closed": starlark.String(one.Closed), "stopped": stoppedValue(one.Stopped), costField: starlark.Float(one.CostUSD), valueField: value,
		estimatedField: starlark.Bool(one.CostEstimated), unknownField: starlark.Bool(one.CostUnknown),
		attemptsField: starlark.MakeInt(one.Attempts),
		"open":        starlark.Bool(one.Open),
	}), nil
}

// stoppedValue makes the struct of the command step that ended a run, or None.
func stoppedValue(stopped *Stopped) starlark.Value { //nolint:ireturn // the value is a struct or None
	if stopped == nil {
		return starlark.None
	}

	return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
		stepField: starlark.String(stopped.Step), "rc": starlark.MakeInt(stopped.RC), "output": starlark.String(stopped.Output),
	})
}

// look is one read of a run: open while it can still change, and its outcome once it ended.
type look struct {
	ref      spawnedRun
	open     bool
	canceled bool
	out      childOutcome
}

// parentRun is the run that waits for the runs it spawned: its id and its item.
type parentRun struct{ id, item, project string }

// self is the run of the script as a parent.
func (s *script) self() parentRun { return parentRun{workflowID(s.ctx), s.in.Item, s.in.Project} }

// gatherRule is how a gather step waits: parent is the run that waits, raise cancels the open runs at the first failure, and end, when set, is the deadline of the group,
// with what onTimeout does to the runs that are still open then. due is that deadline on the clock of the engine.
type gatherRule struct {
	parent    parentRun
	raise     bool
	end       time.Time
	due       time.Time
	onTimeout workflow.OnTimeout
	// children opens the ended runs again that the run takes back. A nil one opens none.
	children *childOpener
	// wait is the mark of this gather as a wait for child runs, which gather sets.
	wait *childWait
}

// gather waits until every run ended, or until ctx ends. It reads the rows of the runs once for each poll.
// The first read that shows a failed run, with raise set, cancels the runs that are still open. The wait goes on until they ended, so the outcomes are final.
// With a deadline, the wait ends at it, and the runs that are still open read "deadline". With cancel the step after the wait cancels them.
func (e *Engine) gather(ctx context.Context, in ItemInput, refs []spawnedRun, rule gatherRule) (gathered, error) {
	fired := raiseResult{trigger: -1}
	rule.wait = &childWait{}

	defer e.childWaits.Delete(rule.parent.id)

	for {
		done, finished, err := e.gatherOnce(ctx, in, refs, rule, &fired)
		if err != nil || finished {
			if !rule.end.IsZero() {
				done.Deadline = rule.end.UnixMilli()
			}

			return done, err
		}

		if err := proc.Sleep(ctx, cmp.Or(e.deps.Clock.Poll, tickInterval)); err != nil {
			return gathered{}, err
		}
	}
}

// gatherOnce is one poll of the wait of gather: it reads the runs, fires the raise, and reports the output of the step when the wait is over.
// A run that failed with retries left ends the wait first, before the deadline, so gather starts it again and waits once more for the same deadline.
func (e *Engine) gatherOnce(ctx context.Context, in ItemInput, refs []spawnedRun, rule gatherRule, fired *raiseResult) (gathered, bool, error) {
	looks, err := e.readAndOpen(ctx, rule.children, refs, rule.due)
	if err == nil && rule.raise && fired.trigger < 0 {
		*fired, err = e.cancelOnFailure(in.Project, looks)
	}

	if err != nil {
		return gathered{}, false, err
	}

	if done, over, err := e.waitDone(ctx, rule, looks, *fired); over {
		return done, true, err
	}

	if rule.end.IsZero() || e.deps.Clock.reading().Before(rule.due) {
		return gathered{}, false, nil
	}

	done, err := e.atDeadline(ctx, rule.parent, looks, *fired, rule.onTimeout)

	return done, true, err
}

// atDeadline ends the wait of gather at the deadline of the group, with the priced outcomes of every run. Each open run reads ok False with the error
// "deadline". With return it reads open True and goes on. With cancel its id goes to Expired, and the step after the wait cancels it: this step cancels
// nothing, so its record cannot follow a cancel.
func (e *Engine) atDeadline(ctx context.Context, parent parentRun, looks []look, fired raiseResult, mode workflow.OnTimeout) (gathered, error) {
	expired := deadlineOutcomes(looks, mode)

	done, err := e.priced(ctx, parent, looks, fired)
	done.Expired = expired

	return done, err
}

// deadlineOutcomes sets the outcome of each run that is open at the deadline, and returns the ids of the runs that the cancel step cancels.
func deadlineOutcomes(looks []look, mode workflow.OnTimeout) []string {
	var expired []string

	for i, l := range looks {
		if !l.open {
			continue
		}

		looks[i].out = childOutcome{Item: l.ref.Item, Error: deadlineError, Open: mode == workflow.OnTimeoutReturn}
		if mode == workflow.OnTimeoutCancel {
			expired = append(expired, l.ref.Run)
		}
	}

	return expired
}

// waitFor runs the steps of one gather call: the deadline step when the call sets a timeout, the wait steps of gather:<label>#<n> with the retries of the
// runs, and the cancel step of the runs that were open at a deadline with on_timeout "cancel".
func (s *script) waitFor(call gatherCall, spawned []spawnedRun) (gathered, error) {
	rule, err := s.gatherRule(call)
	if err != nil {
		return gathered{}, err
	}

	name, err := s.name(gatherKind, call.label)
	if err != nil {
		return gathered{}, err
	}

	done, err := s.gatherRetried(name, spawned, rule)
	if err == nil {
		err = s.cancelExpired(name, spawned, done.Expired)
	}

	if slices.ContainsFunc(done.Outcomes, func(one childOutcome) bool { return one.Error == deadlineError }) {
		s.reached(rule.end)
	}

	return done, err
}

// cancelExpired cancels the runs that were open at the deadline of a gather with on_timeout "cancel", as the step <gather step>.cancel after the wait,
// through the path of beehest cancel. Each one is the latest attempt of a spawned run. A run that has ended since is left as it is, and the children of a
// run that is canceled already are canceled.
func (s *script) cancelExpired(step string, spawned []spawnedRun, expired []string) error {
	if len(expired) == 0 {
		return nil
	}

	latest, _ := s.lastAttempts(spawned)
	open := slices.DeleteFunc(latest, func(ref spawnedRun) bool { return !slices.Contains(expired, ref.Run) })

	_, err := runStep(s.e, s.ctx, step+cancelSuffix, func(context.Context) ([]string, error) { return s.e.cancelRefs(s.in.Project, open) })

	return err
}

// cancelRefs reads the runs and cancels each one that is open, with the children of each one that is canceled already. It returns the ids it canceled.
func (e *Engine) cancelRefs(project string, refs []spawnedRun) ([]string, error) {
	looks, err := e.readRuns(refs)
	if err != nil {
		return nil, err
	}

	return e.cancelOpen(project, looks)
}

// gatherRule makes the rule of the wait of a gather call. A call that sets a timeout records its deadline first, as the step gather:<label>#<n>.deadline before
// the gather step, so a replay keeps the first deadline. A call with no timeout has no deadline and records nothing.
func (s *script) gatherRule(call gatherCall) (gatherRule, error) {
	rule := gatherRule{parent: s.self(), raise: call.failure == failRaise, onTimeout: call.mode, children: s.children}
	if call.wait <= 0 {
		return rule, nil
	}

	millis, err := runStep(s.e, s.ctx, s.nextName(gatherKind, call.label)+deadlineSuffix, func(context.Context) (int64, error) {
		return s.reading().Add(call.wait).UnixMilli(), nil
	})
	rule.end = time.UnixMilli(millis)
	rule.due = s.due(rule.end)

	return rule, err
}

// waitDone reports whether the wait of gather is over, and the output of the step when it is. A run that failed with retries left ends the wait first,
// with the places of the runs that gather starts again. Otherwise the wait is over when no run is open, and the output holds the priced outcomes of every run.
func (e *Engine) waitDone(ctx context.Context, rule gatherRule, looks []look, fired raiseResult) (gathered, bool, error) {
	if retry := retrying(looks); len(retry) > 0 {
		return gathered{Retry: retry}, true, nil
	}

	if slices.ContainsFunc(looks, func(l look) bool { return l.open }) {
		e.markChildWait(rule, looks)

		return gathered{}, false, nil
	}

	done, err := e.priced(ctx, rule.parent, looks, fired)

	return done, true, err
}

// priced builds the output of the gather step from the reads of runs that ended, with the spend of each attempt of each run and of every run below it.
// The spend is read once, when the wait is over, so a poll of the wait walks no tree.
func (e *Engine) priced(ctx context.Context, parent parentRun, used []look, fired raiseResult) (gathered, error) {
	priced := slices.Clone(used)

	for i := range priced {
		spent, err := e.attemptsSpend(ctx, priced[i].ref)
		if err != nil {
			return gathered{}, err
		}

		out := &priced[i].out
		out.CostUSD, out.CostEstimated, out.CostUnknown = spent.Cost, spent.Estimated, spent.Unknown
	}

	return settled(parent, priced, fired), nil
}

// attemptsSpend sums the spend of the run of ref and of each failed attempt before it.
func (e *Engine) attemptsSpend(ctx context.Context, ref spawnedRun) (agent.Spend, error) {
	var spent agent.Spend

	for _, run := range slices.Concat(ref.earlier, []string{ref.Run}) {
		own, err := e.runAndBelowSpend(ctx, run)
		if err != nil {
			return agent.Spend{}, fmt.Errorf("read the spend of run %s: %w", run, err)
		}

		spent = spent.Plus(own)
	}

	return spent, nil
}

// raiseResult is what a raise did: trigger is the index of the first run that ended without success, or -1, and canceled holds the ids of the runs the raise canceled.
type raiseResult struct {
	trigger  int
	canceled []string
}

// cancelOnFailure cancels the runs that are still open when a run ended without success. It cancels nothing, and its trigger is -1, when no run failed.
func (e *Engine) cancelOnFailure(project string, looks []look) (raiseResult, error) {
	trigger := slices.IndexFunc(looks, func(l look) bool { return !l.open && !l.out.OK && !l.retries() })
	if trigger < 0 {
		return raiseResult{trigger: trigger}, nil
	}

	canceled, err := e.cancelOpen(project, looks)

	return raiseResult{trigger: trigger, canceled: canceled}, err
}

// settled builds the output of the gather step from the reads of runs that all ended. fired.trigger is the index of the run that made failure="raise" cancel the others, or -1.
func settled(parent parentRun, looks []look, fired raiseResult) gathered {
	done := gathered{Outcomes: make([]childOutcome, len(looks)), Canceled: fired.canceled}

	for i, l := range looks {
		done.Outcomes[i] = l.out
	}

	if fired.trigger >= 0 {
		failed := looks[fired.trigger]
		done.Failed = fmt.Sprintf("item %s did not finish: %s. %s", failed.out.Item, failed.out.Error, childStep(parent, failed.out.Item, failed.canceled))
	}

	return done
}

// readRuns reads the rows of the runs in one call. It reads on a context that the stop of the engine does not end: the store is open while the runs drain,
// and the caller ends the wait itself.
func (e *Engine) readRuns(refs []spawnedRun) ([]look, error) {
	byID, err := e.rowsOf(refs)
	if err != nil {
		return nil, err
	}

	looks := make([]look, len(refs))

	for i, ref := range refs {
		row, found := byID[ref.Run]
		looks[i] = look{ref: ref, open: found && !(run{Status: row}).terminal(), canceled: found && row.Status == dbos.WorkflowStatusCancelled, out: e.outcome(ref, row, found)}
	}

	return looks, nil
}

// rowsOf reads the rows of the runs in one call and returns them by run id.
func (e *Engine) rowsOf(refs []spawnedRun) (map[string]dbos.WorkflowStatus, error) {
	if len(refs) == 0 {
		return map[string]dbos.WorkflowStatus{}, nil // a filter with no id would list every run
	}

	ids := make([]string, len(refs))
	for i, ref := range refs {
		ids[i] = ref.Run
	}

	rows, err := viewOf(dbos.WithoutCancel(e.ctx), e.dir).List(dbos.WithFilterWorkflowIDs(ids...), dbos.WithFilterLoadOutput(true))
	if err != nil {
		return nil, fmt.Errorf("read the runs of the spawned items: %w", err)
	}

	byID := make(map[string]dbos.WorkflowStatus, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}

	return byID, nil
}

// outcome reads how a run ended from its row. Only a run that finished with success is ok. The error text passes the redactor, as the error of a step does.
func (e *Engine) outcome(ref spawnedRun, row dbos.WorkflowStatus, found bool) childOutcome {
	out := childOutcome{Item: ref.Item}

	switch {
	case !found:
		out.Error = "run " + ref.Run + " is not in the store"
	case row.Status == dbos.WorkflowStatusSuccess:
		out = succeeded(ref, row)
	case row.Error != nil:
		out.Error = row.Error.Error()
	default:
		out.Error = endedAs + string(row.Status)
	}

	out.Error = e.redact(out.Error)

	return out
}

// succeeded reads the result of a run that finished with success. A result that cannot be read is a failed outcome.
func succeeded(ref spawnedRun, row dbos.WorkflowStatus) childOutcome {
	result, err := resultOf(row)
	if err != nil {
		return childOutcome{Item: ref.Item, Error: err.Error()}
	}

	return childOutcome{Item: ref.Item, OK: true, Merge: result.Merge, SentBack: result.SentBack, Closed: result.Closed, Stopped: result.Stopped, Value: result.Value}
}

// cancelOpen cancels the runs that are still open, as beehest cancel does: the cancel mark first, so an engine that stops before the release leaves it for the next start.
// The cancel reaches the phases of each run, so none waits in the queue. The tick of the engine ends each local run and gives its claim back.
// It cancels the children of a canceled run again, and returns the ids of the open runs it canceled.
func (e *Engine) cancelOpen(project string, looks []look) ([]string, error) {
	var (
		errs     []error
		canceled []string
	)

	for _, l := range looks {
		if err := e.cancelLook(project, l); err != nil {
			errs = append(errs, err)

			continue
		}

		if l.open {
			canceled = append(canceled, l.ref.Run)
		}
	}

	return canceled, errors.Join(errs...)
}

// cancelLook cancels an open run, and the children of a canceled run: a cancel that stopped between two levels of the tree left them open.
func (e *Engine) cancelLook(project string, l look) error {
	switch {
	case l.open:
		if err := e.cancelRun(project, l.ref); err != nil {
			return fmt.Errorf("cancel run %s: %w", l.ref.Run, err)
		}
	case l.canceled:
		if err := e.cancelTree(l.ref.Run); err != nil {
			return fmt.Errorf("cancel the children of run %s: %w", l.ref.Run, err)
		}
	}

	return nil
}

// cancelRun sets the cancel mark of one run and cancels the run with its children.
func (e *Engine) cancelRun(project string, ref spawnedRun) error {
	if _, err := markRunCancel(e.ctx, e.dir, ref.Run, ItemInput{Item: ref.Item, Project: project}); err != nil {
		return err
	}

	return e.cancelTree(ref.Run)
}

// cancelTree cancels a run and its children. The store walks the tree, a canceled run included, so a second call reaches the children that a first one left open.
func (e *Engine) cancelTree(id string) error {
	return dbos.CancelWorkflow(dbos.WithoutCancel(e.ctx), id, dbos.WithCancelChildren())
}
