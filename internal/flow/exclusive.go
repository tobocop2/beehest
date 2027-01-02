package flow

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/config"
	forgepkg "github.com/tobocop2/beehest/internal/forge"
	gatepkg "github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/review"
)

const (
	exclusiveName      = "exclusive"
	exclusiveQueueName = "exclusive"
	// gateTipName is the step that reads the standing of the pull request before a gate is queued. The per-run view names a waiting gate from it.
	gateTipName = "gate:tip"
	// gateJobName is the step that records the host job of a gate, or the earlier pass that the gate reuses, before the gate waits.
	gateJobName = "gate:job"
	// gateReuseName is the step that reuses an earlier pass before a gate that runs on a build host waits for the host.
	gateReuseName = "gate:reuse"

	kindGate  = "gate"
	kindMerge = "merge"
	// kindCommand is a command call that names a slot class. It runs as a host job on the queue of its class and never on the exclusive queue.
	kindCommand = "command"
)

// ExclusiveInput is one gate or one merge of a repository, or the host job of a command call with a slot class. Kind is "gate", "merge" or "command".
// Request belongs to a command call. Request and Head belong to a gate. Head and Settings belong to a merge.
// Run is the id of the run that queued the merge or the command, and RunItem is the item whose claim that run holds. A call with no Run is refused.
type ExclusiveInput struct {
	Kind    string `json:"kind"`
	Run     string `json:"run,omitempty"`
	RunItem string `json:"run_item,omitempty"`
	Project string `json:"project"`
	Item    string `json:"item"`
	Head    string `json:"head,omitempty"`
	// Severity is the severity of the item of a gate, which sets its place in the queue. It is empty for a merge.
	Severity string `json:"severity,omitempty"`
	// Tip is the head of the pull request that a gate judges, set when the gate is queued. A gate of a newer head stops a gate whose Tip is another head.
	Tip string `json:"tip,omitempty"`
	// Priority is the place of the gate in the queue, set when the gate is queued. The build job of the gate takes the same place on the slot queue of the class gate.
	Priority uint `json:"priority,omitempty"`
	// HostKey is the partition of the slot queue that holds the build job of the gate. It is set when the gate is queued, so a replay uses the host that the first
	// run chose even when the project file changed since. It is empty for a gate that runs on this machine. A reopened job goes back to the same partition.
	HostKey string `json:"host_key,omitempty"`
	// Hosts are the declared build hosts that the gate may go to, set when the gate is queued for a project with more than one host and a run that recorded none.
	// The step gate:place picks one when the gate leaves the exclusive queue, and the gate then holds it in HostKey. It is empty for every other call.
	Hosts []string `json:"hosts,omitempty"`
	// SlotCount is the count of the slot class of a command call or a gate, set when the job is queued. A gate reads it to name its queue, and the rewind of a reopened job reads it too.
	// The record of a queued job keeps it, so a change of the host block changes only later jobs.
	SlotCount int `json:"slot_count,omitempty"`
	// WholeHost is true for a command call whose slot class takes the whole host, set when the job is queued. The record of a queued job keeps it, as it keeps SlotCount.
	WholeHost bool `json:"whole_host,omitempty"`
	// Call is the key of the gate call, such as gate:check, which a dry run reads to script the gate. It is empty in a real run and for a merge, so the record of a real run has no such field.
	Call     string         `json:"call,omitempty"`
	Request  CommandRequest `json:"request"`
	Settings MergeSettings  `json:"settings"`
	// StateID is the StateID of the run that queued the call.
	StateID string `json:"state_id,omitempty"`
}

// ExclusiveOutput is what a gate or a merge returned. Outputs is the record of a gate. Merge is the result of a merge.
// Failure is set when the call failed: the run itself ends with no error, see Failure.
type ExclusiveOutput struct {
	Outputs map[string]any `json:"outputs,omitempty"`
	Merge   merge.Result   `json:"merge"`
	// Command is the output of a command call with a slot class.
	Command CommandOutput `json:"command"`
	Failure *Failure      `json:"failure,omitempty"`
	// Lost is the host job of a gate whose wait ended as lost, after the wait for its proof. It is nil for every other run.
	Lost *LostJob `json:"lost,omitempty"`
	// HostStarted is the cluster that this gate started because host_up had left it for the first gate. It is empty for every other run.
	HostStarted string `json:"host_started,omitempty"`
}

// exclusive runs one gate or one merge. The exclusive queue holds one run for each repository at a time,
// so a merge never starts while a gate of the same repository runs, and the other way round.
// The step inside runs once: a failed step is recorded as the failure of the call, and only a resume runs the call again (see endedOnRefusal).
func (e *Engine) exclusive(ctx dbos.Context, in ExclusiveInput) (ExclusiveOutput, error) {
	return e.stoppable(ctx, in, exclusiveQueueName+"/"+in.Project, partitionLimit, e.exclusiveCall)
}

// callEnd is what a call of an exclusive run or a host job left when it returned.
type callEnd struct {
	out ExclusiveOutput
	err error
	// panicked is the error of a call that panicked, and nil for a call that returned.
	panicked error
}

// errStillStops ends a canceled run whose program did not stop within the stop limit.
var errStillStops = errors.New("the job was canceled and its program did not stop")

// errProgramRuns is the kind of the failure of a job that did not run because the program of a canceled job still runs. A person can stop that program, so a resume runs the job again.
var errProgramRuns = errors.New("the program of a canceled job still runs")

// programRuns is a failure of the kind errProgramRuns with the text. It ends with the sentence that names the command which works for the run of the refused job.
func (e *Engine) programRuns(refused, format string, args ...any) error {
	next, readErr := e.stuckJobStep(refused)
	text := strings.TrimSpace(fmt.Sprintf(format, args...) + ". " + next)

	return errors.Join(rebuiltError{text: text, kinds: []error{errProgramRuns}}, readErr)
}

// stoppable runs the call and returns when it ends, or at the stop limit after the cut of a canceled run. The library counts a run for its queue until the function
// returns, so a program that never stops would keep the place of its run, and each job behind it would wait with no error. The attempt ends with the call and not
// with this function, so a run that reopens the job still waits for the program and reports the limit (stopJob), and the next job that comes to the place
// does not run beside the program: it ends with an error. place is the queue and the partition of the run, and count is how many jobs it runs at once.
func (e *Engine) stoppable(ctx dbos.Context, in ExclusiveInput, place string, count int, call func(dbos.Context, ExclusiveInput, *ExclusiveOutput) error) (ExclusiveOutput, error) {
	run, a, stop := e.trackGate(withStateID(ctx, in.StateID), in)
	a.place = place

	if err := e.takePlace(a, count); err != nil {
		stop()

		return e.endCall(&ExclusiveOutput{}, err)
	}

	ends := make(chan callEnd, 1)
	returned := e.outliving.begin(fmt.Sprintf("the %s of item %s in run %s", in.Kind, in.Item, in.Run))

	go func() {
		defer returned()
		defer stop()

		ends <- callToEnd(run, in, call)
	}()

	return e.endOrLimit(ctx, a, ends)
}

// endOrLimit waits for the end of the call of the attempt, or for the stop limit after its cut, whichever comes first.
func (e *Engine) endOrLimit(ctx dbos.Context, a *attempt, ends <-chan callEnd) (ExclusiveOutput, error) {
	select {
	case <-a.ended:
	case <-a.cutOff:
		if err := e.waitForStop(ctx, a); err != nil {
			return ExclusiveOutput{}, err
		}
	}

	return e.endStoppable(<-ends)
}

// endStoppable is the result of a run whose call ended. A panic fails the run, and an error of the call is the Failure of the output.
func (e *Engine) endStoppable(end callEnd) (ExclusiveOutput, error) {
	if end.panicked != nil {
		return ExclusiveOutput{}, end.panicked
	}

	return e.endCall(&end.out, end.err)
}

// callToEnd runs the call. A call that panics ends its own run with an error and not the engine, as in the goroutine of the library.
func callToEnd(run dbos.Context, in ExclusiveInput, call func(dbos.Context, ExclusiveInput, *ExclusiveOutput) error) (end callEnd) {
	defer func() {
		if cause := recover(); cause != nil {
			end.panicked = fmt.Errorf("the call of kind %s panicked: %v\n%s", in.Kind, cause, debug.Stack()) //nolint:err113 // a fault of the engine, not a state that a caller tests
		}
	}()

	end.err = call(run, in, &end.out)

	return end
}

// takePlace lists the attempt with the runs that the tick cancels. It refuses an attempt whose place is taken by a canceled job whose program still runs.
func (e *Engine) takePlace(a *attempt, count int) error {
	if a.id == "" {
		return nil
	}

	if stuck := e.cancels.enter(a, count); stuck != "" {
		return e.programRuns(a.id, "the job %s was canceled, its program did not stop within %s and still runs, so this job does not start beside it. Stop the program of that job", stuck, e.stopLimit())
	}

	return nil
}

// waitForStop waits for the end of an attempt that was cut, for at most the stop limit.
func (e *Engine) waitForStop(ctx context.Context, a *attempt) error {
	if e.awaitStop(context.WithoutCancel(ctx), a.id, []*attempt{a}) == nil {
		return nil
	}

	e.logger.WarnContext(ctx, "the program of a canceled job still runs at the stop limit. No job starts beside it: the next one in its place ends with an error. Stop the program", "job", a.id, "limit", e.stopLimit())

	return errStillStops
}

// endCall ends an exclusive run or a host job: the error of its call is the Failure of the output, unless the engine stopped.
func (e *Engine) endCall(out *ExclusiveOutput, err error) (ExclusiveOutput, error) {
	if stop := engineStop(e.ctx, err); stop != nil {
		return ExclusiveOutput{}, stop
	}

	out.Failure = e.failureOf(err)

	return *out, nil
}

// trackGate makes the attempt of a gate, a merge or a command job. The tick cancels it, and a run that reopens the job waits for its end first (stopJob).
// DBOS does not interrupt a step that runs, so a gate that a newer head or a person canceled stops when the tick cancels its context, and a wait
// for the proof of a lost job reads the proof once more (lostStopped). The tick cancels a gate with the cause that stops the job on the host.
// A stop of the engine ends the context with no such cause, so the job goes on for the next engine. The tick cancels a command that runs as a host job too,
// with a cause that ends the wait and leaves the job. A merge and any other command keep their context. The returned function ends the run: it cancels
// the context that the tick can cancel and marks the run as ended.
func (e *Engine) trackGate(parent dbos.Context, in ExclusiveInput) (dbos.Context, *attempt, func()) { //nolint:ireturn // the context of a run is the interface of the workflow library
	cut := e.cutCause(in)
	run, cancel := parent, context.CancelCauseFunc(func(error) {})
	if cut != nil {
		run, cancel = dbos.WithCancelCause(parent)
	}

	a := &attempt{ended: make(chan struct{}), cutOff: make(chan struct{}), gate: true}
	a.cancel = func() {
		cancel(cut)
		close(a.cutOff)
	}

	if id, err := dbos.GetWorkflowID(parent); err == nil {
		a.id = id
	}

	return run, a, func() {
		cancel(nil)
		close(a.ended)
	}
}

// cutCause is the cause with which the tick cancels the context of the exclusive run of in, or nil for a run that keeps its context.
func (e *Engine) cutCause(in ExclusiveInput) error {
	switch {
	case in.Kind == kindGate:
		return errGateCut
	case in.Kind == kindCommand && splitsHostJob(e.deps.Commands.HostJobs(), in):
		return errWaitCut
	}

	return nil
}

// exclusiveCall runs the call of one kind and stores its result in out. A gate that runs on a build host runs as a job on the slot queue of the class gate,
// unless an earlier pass stands in for it: that check comes first, so a gate that needs no build never waits for a host.
func (e *Engine) exclusiveCall(ctx dbos.Context, in ExclusiveInput, out *ExclusiveOutput) error {
	if in.HostKey == "" {
		return e.runCall(ctx, in, out)
	}

	if reused, err := e.reuseBeforeHost(ctx, in, out); reused || err != nil {
		return err
	}

	return e.onHost(ctx, in, out)
}

// reuseBeforeHost reuses a green beehest/gate status of the head, in a recorded step, and says whether it did. Only a project gate has a key.
// The job checks again when it starts, so a status that lands while the gate waits for the host still stands in for the gate.
func (e *Engine) reuseBeforeHost(ctx dbos.Context, in ExclusiveInput, out *ExclusiveOutput) (bool, error) {
	if in.Kind != kindGate || len(in.Request.Run) > 0 {
		return false, nil
	}

	start, err := runStep(e, ctx, gateReuseName, func(c context.Context) (gateStart, error) {
		return e.reuseProjectGate(c, in.Request)
	})
	if err != nil || start.Reused == nil {
		return false, err
	}

	out.Outputs = start.Reused

	return true, nil
}

// queuedClaim is the claim read of an exclusive call: it waits for the claim of the run that queued the call.
func (e *Engine) queuedClaim(in ExclusiveInput) func(context.Context) (context.Context, error) {
	return func(ctx context.Context) (context.Context, error) {
		claim, _, err := e.awaitClaim(ctx, PhaseInput{Run: in.Run, Item: in.RunItem})

		return claim, err
	}
}

// claimedMerge merges under the claim of the run that queued the merge. It waits for a forge that still gives the head from before the push of the gated head.
func (e *Engine) claimedMerge(ctx context.Context, in ExclusiveInput) (result merge.Result, err error) {
	err = claimedCall(ctx, e.queuedClaim(in), func(c context.Context) error {
		want := pushedHead{project: in.Project, item: in.Item, head: in.Head}
		result, err = settledMerge(c, e, want, func(c context.Context) (merge.Result, error) {
			return e.deps.Merge.Merge(c, in.Project, in.Item, in.Head, in.Settings)
		})

		return err
	})

	return result, err
}

// claimedCommand runs the program of a command job under the claim of the run that queued it.
func (e *Engine) claimedCommand(ctx context.Context, in ExclusiveInput) (out CommandOutput, err error) {
	request := in.placed()
	request.SlotCount, request.WholeHost = in.SlotCount, in.WholeHost

	err = claimedCall(ctx, e.queuedClaim(in), func(c context.Context) error {
		out, err = e.deps.Commands.Run(c, request)

		return err
	})

	return out, err
}

// runCall runs the call of one kind as recorded steps and stores its result in out.
func (e *Engine) runCall(ctx dbos.Context, in ExclusiveInput, out *ExclusiveOutput) (err error) {
	switch in.Kind {
	case kindGate:
		out.Outputs, err = e.gateCall(ctx, in, out)
	case kindMerge:
		out.Merge, err = runStep(e, ctx, mergeStep, func(c context.Context) (merge.Result, error) { return e.claimedMerge(c, in) })
	case kindCommand:
		out.Command, err = e.commandCall(ctx, in)
	default:
		err = fmt.Errorf("an exclusive run has no kind %q", in.Kind) //nolint:err113 // a fault of the engine, not a state that a caller tests
	}

	return err
}

// gateCall runs the gate of a call as recorded steps. A call that names a program is one step.
// A project gate is two: "gate:job" reuses an earlier pass or submits the host job, and "gate" waits for that job. DBOS cannot record from inside a step,
// so the job id is the output of a step of its own. A crash between the two leaves the id on record: the replay skips the first step and the second
// reads the same job, so the host gets one job. A second submit after a crash inside the first step carries the same key, so the host returns the job that it holds.
// The key is set only when the step runs here: a replay reads the recorded outputs and sets no key, so it can only reuse less.
func (e *Engine) gateCall(ctx dbos.Context, in ExclusiveInput, out *ExclusiveOutput) (map[string]any, error) {
	if len(in.Request.Run) > 0 {
		return runStep(e, ctx, kindGate, func(c context.Context) (map[string]any, error) { return e.runProgramGate(c, in) })
	}

	return e.projectGateCall(ctx, in, out)
}

// runProgramGate is the one step of a program gate, see gateCall. A program gate that names a cluster runs there, so this machine does not refuse it.
func (e *Engine) runProgramGate(ctx context.Context, in ExclusiveInput) (map[string]any, error) {
	if err := e.refuseMoved(in); err != nil {
		return nil, err
	}

	if in.HostKey == "" || in.HostKey == localKey {
		if err := e.refuseGate(in.Request.Project, true); err != nil {
			return nil, err
		}
	}

	return e.programGateOutputs(ctx, in.placed(), in.gateSlot())
}

// errGateMoved is the refusal of a gate that was queued for another host, in a project that builds on this machine now.
var errGateMoved = errors.New("the project now builds on this machine")

// refuseMoved refuses a gate that waited for a slot of another host and would start on this machine, because the project file changed while it waited.
// It runs inside the recorded step that starts the gate, so a replay of a started gate is never refused.
func (e *Engine) refuseMoved(in ExclusiveInput) error {
	if in.HostKey == "" || in.HostKey == localKey || cmp.Or(in.Request.BuildHost, e.facts(in.Project).BuildHost) != config.LocalHost {
		return nil
	}

	return fmt.Errorf("%w, and this gate was queued for the host %s: start a new run of the item", errGateMoved, strings.TrimPrefix(in.HostKey, hostKeyPrefix))
}

// refuseGate asks Deps.RefuseGate whether a gate may run on this machine. It runs inside the recorded step that starts the gate, before the gate key,
// an earlier pass or any program, so a replay of a recorded step returns the record and is never refused. A nil RefuseGate refuses nothing.
func (e *Engine) refuseGate(project string, program bool) error {
	if e.deps.RefuseGate == nil {
		return nil
	}

	return e.deps.RefuseGate(project, program)
}

// projectGateCall is the two steps of a project gate, see gateCall. A gate step that recorded a lost job is followed by the wait for its proof (endLost),
// in this run, so the host slot and the exclusive slot of the project stay held while the job may still run.
// A gate that was canceled or held and goes on finds its recorded job canceled. It then takes both steps again, and the new step id gives the new job a key of its own.
func (e *Engine) projectGateCall(ctx dbos.Context, in ExclusiveInput, out *ExclusiveOutput) (map[string]any, error) {
	for {
		start, replayed, err := e.gateJobStep(ctx, in)
		if err != nil || start.Reused != nil {
			return start.Reused, err
		}

		finished, err := runStep(e, ctx, kindGate, func(c context.Context) (gateFinish, error) {
			return e.finishProjectGate(c, in, start, replayed)
		})

		switch {
		case err == nil && finished.Again:
		case err == nil && finished.Lost != nil:
			return e.endLost(ctx, in, *finished.Lost, out)
		default:
			return finished.Outputs, err
		}
	}
}

// gateJobStep is the first step of a project gate (gate:job): it reuses a green beehest/gate status of the head, or submits the host job
// after the end of each canceled job of the host (stopLeftJobs). Replayed says that the step came from the record and did not run here.
func (e *Engine) gateJobStep(ctx dbos.Context, in ExclusiveInput) (start gateStart, replayed bool, err error) {
	replayed = true

	start, err = runStep(e, ctx, gateJobName, func(c context.Context) (gateStart, error) {
		replayed = false

		if err := e.refuseMoved(in); err != nil {
			return gateStart{}, err
		}

		if err := e.stopLeftJobs(c, workflowOf(ctx), in); err != nil {
			return gateStart{}, err
		}

		return e.startProjectGate(c, in.Request, in.gateSlot())
	})

	return start, replayed, err
}

// hostJobName is the child workflow that runs the build job of a gate on a build host.
const hostJobName = "host_job"

// hostKeyPrefix starts the partition key of a host on a slot queue.
const hostKeyPrefix = "host:"

// localKey is the partition key of this machine on a slot queue.
const localKey = hostKeyPrefix + config.LocalHost

// gateHost is the build host whose slots the gate of in takes, or empty when the gate takes none or the run is not a gate.
// A gate that runs on this machine takes a slot only when the project has a host block for it.
// A run that never called host_up names none, so the project file gives its default host (Deps.Facts), which is a host that takes gates.
// The engine reads it once, when the gate is queued, and the gate keeps it in HostKey.
func (e *Engine) gateHost(in ExclusiveInput) string {
	host, runsOnHost := in.recordedHost()
	if !runsOnHost {
		return ""
	}

	project := e.facts(in.Project)
	if host == "" {
		host = project.GateHost()
	}

	if host == config.LocalHost && project.LocalBlock() == nil {
		return ""
	}

	return host
}

// placed is the request of the call with the place of the call in the queue, which the wait for the host job carries to the disk guard.
func (in ExclusiveInput) placed() CommandRequest {
	request := in.Request
	request.Place = in.Priority

	return request
}

// gateSlot is the limit that the build job of a gate takes on its host: the class gate with the count that the gate recorded when it was queued.
// A gate that takes no slot recorded none, and has no limit.
func (in ExclusiveInput) gateSlot() model.Slot {
	if in.SlotCount < 1 {
		return model.Slot{}
	}

	return model.Slot{Class: model.GateClass, Count: in.SlotCount}
}

// recordedHost is the host that the run recorded in host_up, and whether the call runs on a build host at all.
func (in ExclusiveInput) recordedHost() (string, bool) {
	if in.Kind == kindGate && (len(in.Request.Run) == 0 || in.Request.Host != "") {
		return in.Request.BuildHost, true
	}

	return "", false
}

// hostJob runs the build job of a gate on the slot queue of the class gate, keyed by the host.
// The exclusive queue keeps one gate or merge for each project, so a merge never starts while a gate of its project runs.
// The slot queue keeps as many build jobs for each host as host.gate_slots says, so the gates of all projects on one host share those slots.
// The two queues cannot deadlock: a gate holds its slot in the exclusive queue while it waits for its job, and no job on the slot queue waits for a slot
// of the exclusive queue, because a job queues nothing.
func (e *Engine) hostJob(ctx dbos.Context, in ExclusiveInput) (ExclusiveOutput, error) {
	in.Priority = e.currentPlace(ctx, in.Priority)

	count := max(in.SlotCount, 1)

	return e.stoppable(ctx, in, slotQueueName(cmp.Or(in.Request.SlotClass, model.GateClass), count)+"/"+in.HostKey, count, e.runCall)
}

// onHost runs the call of a gate as a job on the slot queue of the class gate, under the HostKey of the gate, and waits for it. The job is a child run of the gate,
// so every cancel of the gate reaches it: WithCancelChildren of DBOS cancels each level before it lists the children of that level, so a job that starts
// during the cancel is listed and canceled, or refused by the owner check of its start. A queued job never starts, and a running one stops at the next tick. The wait itself never cancels the job: a cancel by id from a wait that stopped could land after a resume
// reopened the job, and fail the replay of the gate. A stop of the engine leaves the job for the next start.
func (e *Engine) onHost(ctx dbos.Context, in ExclusiveInput, out *ExclusiveOutput) error {
	handle, started, err := e.placedJob(ctx, in)
	out.HostStarted = started

	if err != nil {
		return err
	}

	err = e.awaitJob(ctx, handle, slotQueueName(model.GateClass, cmp.Or(in.SlotCount, 1)), out)
	out.HostStarted = started

	return err
}

// placedJob places the gate of in when it has hosts to choose from, and queues its host job. The placement lock is held from the read of the free slots
// until the job is queued. One engine owns one state folder, so the lock covers every gate that can read the same host slots.
func (e *Engine) placedJob(ctx dbos.Context, in ExclusiveInput) (handle dbos.WorkflowHandle[ExclusiveOutput], started string, err error) {
	held := len(in.Hosts) > 0
	if held {
		e.placement.Lock()
		defer e.placement.Unlock()
	}

	in, err = e.place(ctx, in)
	if err != nil {
		return nil, "", err
	}

	if started, err = e.startGateHost(ctx, in, held); err != nil {
		return nil, "", err
	}

	handle, err = e.slottedJob(ctx, in)

	return handle, started, err
}

// slottedJob queues the host job of a gate in the slot queue of its host.
func (e *Engine) slottedJob(ctx dbos.Context, in ExclusiveInput) (dbos.WorkflowHandle[ExclusiveOutput], error) {
	queue, err := e.slotQueue(model.GateClass, cmp.Or(in.SlotCount, 1))
	if err != nil {
		return nil, err
	}

	return e.queueJob(ctx, in, queue)
}

// runJob queues the host job of in on queue, under the HostKey of in, and waits for it. The error and the stop of the wait are those of onHost.
func (e *Engine) runJob(ctx dbos.Context, in ExclusiveInput, queue dbos.Queue, out *ExclusiveOutput) error {
	handle, err := e.queueJob(ctx, in, queue)
	if err != nil {
		return err
	}

	return e.awaitJob(ctx, handle, queue.GetName(), out)
}

// queueJob queues the host job of in on queue, under the HostKey of in.
func (e *Engine) queueJob(ctx dbos.Context, in ExclusiveInput, queue dbos.Queue) (dbos.WorkflowHandle[ExclusiveOutput], error) {
	in.StateID = stateID(ctx)

	handle, err := dbos.RunWorkflow(ctx, e.hostJob, in, dbos.WithQueue(queue), dbos.WithQueuePartitionKey(in.HostKey), dbos.WithPriority(e.currentPlace(ctx, in.Priority)))
	if err != nil {
		return nil, fmt.Errorf("queue the build job of item %s on host %s: %w", in.Item, strings.TrimPrefix(in.HostKey, hostKeyPrefix), err)
	}

	return handle, nil
}

// awaitJob waits for the host job of handle, which runs on queue, and stores its output in out. A job that a person holds is reopened when the gate starts again (see awaitHeld).
func (e *Engine) awaitJob(ctx dbos.Context, handle dbos.WorkflowHandle[ExclusiveOutput], queue string, out *ExclusiveOutput) error {
	done, err := e.awaitHeld(ctx, handle, queue)
	if err != nil {
		return err
	}

	*out = done
	out.Failure = nil

	return done.Failure.err(e.knownErrors())
}

// queueExclusive runs a gate or a merge as a child workflow on the exclusive queue, keyed by the repository, and waits for it.
// The error is the error that the call returned, rebuilt from the failure that the child recorded.
// The batch package passes the context of the run through unchanged, so a context that is not a run is refused: a child run starts only from a run.
func (e *Engine) queueExclusive(ctx context.Context, in ExclusiveInput) (ExclusiveOutput, error) {
	run, ok := ctx.(dbos.Context)
	if !ok {
		return ExclusiveOutput{}, errNotRunContext
	}

	handle, in, err := e.enqueueExclusive(run, in) //nolint:contextcheck // run is ctx, asserted to the context of the run
	if err != nil {
		return ExclusiveOutput{}, err
	}

	return e.awaitExclusive(run, handle, in) //nolint:contextcheck // the wait takes the context of the run; only the generic wait helper trips the check
}

// enqueueExclusive queues the child and stops the old gates of a gate. It returns the input with the tip that the child got.
func (e *Engine) enqueueExclusive(run dbos.Context, in ExclusiveInput) (dbos.WorkflowHandle[ExclusiveOutput], ExclusiveInput, error) {
	plan, err := e.planOf(run, in)
	if err != nil {
		return nil, in, err
	}

	in.Tip, in.Priority = plan.Tip, plan.Priority

	if in, err = e.placeOnHost(in); err != nil {
		return nil, in, err
	}

	in.StateID = stateID(run)

	handle, err := dbos.RunWorkflow(run, e.exclusive, in, dbos.WithQueue(e.exclusiveQueue), dbos.WithQueuePartitionKey(in.Project), dbos.WithPriority(plan.Priority))
	if err != nil {
		return nil, in, fmt.Errorf("queue the %s of item %s: %w", in.Kind, in.Item, err)
	}

	return handle, in, e.stopOlderGates(run, in)
}

// placeOnHost records the host and the gate slot count in a gate that takes a slot of a host (see gateHost). Any other call stays as it is.
// A gate whose default build host takes no gates names its host in the request, because a request with no host runs on that default.
func (e *Engine) placeOnHost(in ExclusiveInput) (ExclusiveInput, error) {
	host := e.gateHost(in)
	if host == "" {
		return in, nil
	}

	count, err := e.gateSlots(in.Project, host)
	if err != nil {
		return in, fmt.Errorf("queue the %s of item %s: %w", in.Kind, in.Item, err)
	}

	recorded, _ := in.recordedHost()
	in.HostKey, in.SlotCount, in.Hosts = hostKeyPrefix+host, count, e.placeCandidates(in, recorded)

	if recorded == "" && host != e.facts(in.Project).BuildHost {
		return in.withHost(host), nil
	}

	return in, nil
}

// gateSlots asks the build how many gates host builds at once for project. A build with no Slots gives one, the default of `host.gate_slots`.
func (e *Engine) gateSlots(project, host string) (int, error) {
	if e.deps.Slots == nil {
		return 1, nil
	}

	grant, err := e.deps.Slots(project, host, model.GateClass)
	if err != nil {
		return 0, err
	}

	return grant.Count, nil
}

// awaitExclusive waits for the queued run. The error of a gate that was canceled names the head that replaced it.
func (e *Engine) awaitExclusive(run dbos.Context, handle dbos.WorkflowHandle[ExclusiveOutput], in ExclusiveInput) (ExclusiveOutput, error) {
	var (
		out ExclusiveOutput
		err error
	)

	// A resume leaves a canceled or refused merge and command job for their run to reopen (leaveForRun).
	if in.Kind == kindGate {
		out, err = awaitResult(run, e.ctx, handle, e.deps.Clock.resultOptions())
	} else {
		out, err = e.awaitHeld(run, handle, exclusiveQueueName)
	}

	if errors.Is(err, dbos.ErrAwaitedWorkflowCancelled) && in.Kind == kindGate {
		return ExclusiveOutput{}, e.supersededError(run, in, err)
	}

	if err != nil {
		return ExclusiveOutput{}, err
	}

	return out, out.Failure.err(e.knownErrors())
}

// errSuperseded is the cause of a gate that stopped because a newer head of its pull request has a gate. It is not a result of the code of the old head.
var errSuperseded = errors.New("superseded")

// tipOf is the head that a gate judges: the head the call names, else the head of the pull request when the gate is queued.
// It reads no gate key, so the order of the key reads that gate reuse depends on does not change. A gate with neither has no tip.
func tipOf(in ExclusiveInput, standing review.Standing, read bool) string {
	switch {
	case in.Kind != kindGate:
		return ""
	case in.Head != "" || !read:
		return in.Head
	}

	return standing.Head
}

// queuePlan is what a call reads from the forge before it queues: the head that a gate judges and the place of the gate in the queue.
// A step records it, so a replay queues the child with the same input and the same place.
type queuePlan struct {
	Tip      string `json:"tip,omitempty"`
	Priority uint   `json:"priority"`
}

// planOf reads the pull request of a gate in a recorded step. A merge reads nothing and has the last place (6).
// The step refuses a folder with changes that are not committed, so such a gate takes no place in a queue, and a resume of the failed step reads the folder again.
func (e *Engine) planOf(run dbos.Context, in ExclusiveInput) (queuePlan, error) {
	if in.Kind != kindGate {
		return queuePlan{Priority: priorityNormal}, nil
	}

	plan, err := runStep(e, run, gateTipName, func(c context.Context) (queuePlan, error) {
		return e.readPlan(c, in)
	})
	if errors.Is(err, gatepkg.ErrTreeChanged) {
		return queuePlan{}, err
	}

	if err != nil {
		return queuePlan{}, fmt.Errorf("record the head of the pull request of item %s: %w", in.Item, err)
	}

	return plan, nil
}

// readPlan is the work of the step of planOf.
func (e *Engine) readPlan(ctx context.Context, in ExclusiveInput) (queuePlan, error) {
	if err := e.refuseUncommitted(ctx, in); err != nil {
		return queuePlan{}, err
	}

	standing, read := e.gateStanding(ctx, in)

	return queuePlan{Tip: tipOf(in, standing, read), Priority: priorityOf(in, standing, read)}, nil
}

// refuseUncommitted refuses the gate of an item folder that has changes that are not committed.
// It leaves every other problem of the folder to the gate, which reads the folder again and reports it. A gate with an At judges a fresh checkout, which has no changes.
func (e *Engine) refuseUncommitted(ctx context.Context, in ExclusiveInput) error {
	if in.Request.At != "" || !e.hasRepository(in.Project) || e.ensureGateTree(ctx, in.Request) != nil {
		return nil
	}

	_, _, err := e.cleanTree(ctx, in.Request)
	if !errors.Is(err, gatepkg.ErrTreeChanged) {
		return nil
	}

	return err
}

// droppedNoRed reports whether the refusal of a folder proves that the gate had no red result: the gate did not run, or it passed.
// The refusal of an older build after a run does not say which result it dropped, so it proves nothing.
func droppedNoRed(err error) bool {
	return errors.Is(err, gatepkg.ErrTreeChanged) && (errors.Is(err, gatepkg.ErrChangedAfterPass) || strings.Contains(err.Error(), gatepkg.Uncommitted))
}

// hidesRed reports whether the failure of a gate can stand in the place of a red result: a refusal of the folder that does not prove the opposite (see droppedNoRed).
func hidesRed(err error) bool {
	return errors.Is(err, gatepkg.ErrTreeChanged) && !droppedNoRed(err)
}

// stopOlderGates cancels the old gates of a gate that has a tip, in a recorded step: a replay reads the recorded list and cancels nothing again.
func (e *Engine) stopOlderGates(run dbos.Context, in ExclusiveInput) error {
	if in.Kind != kindGate || in.Tip == "" {
		return nil
	}

	_, err := runStep(e, run, "gate:stop", func(c context.Context) ([]string, error) { return e.stopSuperseded(c, in), nil })
	if err != nil {
		return fmt.Errorf("record the stop of the old gates of item %s: %w", in.Item, err)
	}

	return nil
}

// stopSuperseded cancels each gate of the same pull request that is queued or runs for another head than the tip of in, and returns their ids.
// It reads the head again, because the read at queue time can be old: a gate cancels only while its tip is the head the forge reports now, so it never cancels
// the gate of the head. The queue then starts the gate of the new head at once: a queued gate never starts, and a running gate stops at the next tick of this engine.
// The cancel reaches the build job of each old gate, a job that starts during the cancel included, so the host frees its slot too.
// A cancel that fails is logged, and the gate of a later head cancels again (see docs/design/gate.md).
func (e *Engine) stopSuperseded(ctx context.Context, in ExclusiveInput) []string {
	// The list comes before the head read: a gate is queued after its head moves, so every listed gate was queued before the read and none belongs to a newer head.
	old, err := e.olderGates(ctx, in)

	standing, read := e.gateStanding(ctx, in)
	if !read || standing.Head != in.Tip {
		return nil
	}

	if err == nil && len(old) > 0 {
		err = dbos.CancelWorkflows(dbos.WithoutCancel(e.ctx), old, dbos.WithCancelChildren())
	}

	if err != nil {
		e.logger.WarnContext(ctx, "cannot stop the old gates of the pull request; the gate of the next head tries again", "item", in.Item, "error", err)

		return nil
	}

	return old
}

// olderGates lists the ids of the gates of the pull request of in that judge another head than the tip of in: the queued and running ones,
// and a canceled one whose build job is still queued or running.
func (e *Engine) olderGates(ctx context.Context, in ExclusiveInput) ([]string, error) {
	view := viewOf(dbos.WithoutCancel(e.ctx), e.dir).withPlaces(e.places)

	rows, err := view.Open(ctx, "", dbos.WithFilterName(exclusiveName), dbos.WithFilterLoadInput(true))
	if err == nil {
		var stranded []dbos.WorkflowStatus

		stranded, err = canceledGatesWithAJob(ctx, view)
		rows = append(rows, stranded...)
	}

	if err != nil {
		return nil, err //nolint:wrapcheck // stopSuperseded logs the error with its context
	}

	return gatesOfOtherHeads(rows, in), nil
}

// canceledGatesWithAJob lists the canceled gates whose build job is still queued or running.
func canceledGatesWithAJob(ctx context.Context, view storeView) ([]dbos.WorkflowStatus, error) {
	jobs, err := view.Open(ctx, "", dbos.WithFilterName(hostJobName))

	parents := parentsOf(jobs)
	if err != nil || len(parents) == 0 {
		return nil, err //nolint:wrapcheck // stopSuperseded logs the error with its context
	}

	return view.List(dbos.WithFilterWorkflowIDs(parents...), dbos.WithFilterName(exclusiveName), dbos.WithFilterLoadInput(true), //nolint:wrapcheck // stopSuperseded logs the error with its context
		dbos.WithFilterStatus(dbos.WorkflowStatusCancelled))
}

// parentsOf returns the parent ids of the rows.
func parentsOf(rows []dbos.WorkflowStatus) []string {
	parents := make([]string, len(rows))

	for i, row := range rows {
		parents[i] = row.ParentWorkflowID
	}

	return parents
}

// gatesOfOtherHeads returns the ids of the gate rows of the pull request of in that judge another head than the tip of in.
func gatesOfOtherHeads(rows []dbos.WorkflowStatus, in ExclusiveInput) []string {
	var old []string

	for _, row := range rows {
		if other, ok := gateInputOf(row.Input); ok && other.Project == in.Project && other.Item == in.Item && other.Tip != "" && other.Tip != in.Tip {
			old = append(old, row.ID)
		}
	}

	return old
}

// gateInputOf reads the input of a queued run when it is the input of a gate.
func gateInputOf(input any) (ExclusiveInput, bool) {
	var in ExclusiveInput

	text, ok := input.(string)

	return in, ok && json.Unmarshal([]byte(text), &in) == nil && in.Kind == kindGate
}

// supersededError names the head that replaced the gate of in when the pull request now has another head. A gate that a person canceled keeps the error of the cancel.
func (e *Engine) supersededError(ctx context.Context, in ExclusiveInput, canceled error) error {
	standing, read := e.gateStanding(ctx, in)
	if !read || standing.Head == "" || standing.Head == in.Tip {
		return canceled
	}

	return fmt.Errorf("%w by %s", errSuperseded, standing.Head)
}

// The queue starts the lowest number first. Every number is above zero so that the queue never mixes them with a run that sets no priority.
// One rule gives the place of a gate, an agent step and a run of the items queue (see placeOf): P0 first, then a person who waits, then P1, P2, P3 and no severity.
const (
	priorityP0          uint = 1
	priorityPersonWaits uint = 2
	priorityNormal      uint = 6 // no severity: the place after P3, which has 5
)

// placeOf is the one rule of the place in a queue. An item of severity P0 comes first. A person who waits on the pull request of the item comes next
// (an open pull request with an open change request or an unresolved review thread). The rest follow in the order of their severity, P1 to P3, and an item with none comes last.
func placeOf(severity model.Severity, personWaits bool) uint {
	switch {
	case severity == model.SeverityP0:
		return priorityP0
	case personWaits:
		return priorityPersonWaits
	}

	index := slices.Index(model.Severities(), severity)
	if index < 0 {
		return priorityNormal
	}

	return priorityPersonWaits + uint(index)
}

// severityOfItem reads the severity that the tracker gave the item in its fields. A field that is absent or not a severity is P?.
func severityOfItem(fields map[string]string) model.Severity {
	severity, err := model.ParseSeverity(fields[severityField])
	if err != nil {
		return model.SeverityUnknown
	}

	return severity
}

// priorityOf gives a gate its place from the severity of its item and the standing of its pull request. The merges keep the normal place.
// The standing is the read that the lifecycle makes already. A pull request that cannot be read counts as one that nobody waits on, and a line says so.
// A P0 with nobody waiting comes before a person who waits.
func priorityOf(in ExclusiveInput, standing review.Standing, read bool) uint {
	if in.Kind != kindGate {
		return priorityNormal
	}

	return placeOf(model.Severity(in.Severity), read && personWaits(standing))
}

// gateStanding reads the pull request of a gate once. The second value is false for a call that is not a gate, a project with no forge and a pull request that cannot be read:
// nobody then waits, and the gate takes the place of its severity alone. A project with no forge and an item with no pull request yet say nothing, and a failed read of a forge logs a line.
func (e *Engine) gateStanding(ctx context.Context, in ExclusiveInput) (review.Standing, bool) {
	if in.Kind != kindGate || e.deps.Forge == nil {
		return review.Standing{}, false
	}

	standing, err := e.deps.Forge.Pull(ctx, in.Project, in.Item)
	if errors.Is(err, forgepkg.ErrNoForge) || errors.Is(err, forgepkg.ErrNoPull) {
		return review.Standing{}, false
	}

	if err != nil {
		e.logger.WarnContext(ctx, "cannot read the pull request, so nobody counts as waiting and its gate takes the place of its severity", "item", in.Item, "error", err)

		return review.Standing{}, false
	}

	return standing, true
}

// personWaits is true for an open pull request with an open change request or an unresolved review thread.
func personWaits(standing review.Standing) bool {
	return !standing.Merged && !standing.Closed && (len(standing.ChangeRequests) > 0 || standing.UnresolvedThreads > 0)
}

var errNotRunContext = errors.New("a gate or a merge runs only with the context of a workflow run")

// registerExclusiveQueue adds the queue of the gates and the merges: one run for each repository, no limit across repositories.
func (e *Engine) registerExclusiveQueue() error {
	queue, err := dbos.RegisterQueue(e.ctx, exclusiveQueueName, e.ownLimits(dbos.WithPartitionWorkerConcurrency(partitionLimit))...)
	if err != nil {
		return fmt.Errorf("register the exclusive queue: %w", err)
	}

	e.exclusiveQueue = queue

	return nil
}
