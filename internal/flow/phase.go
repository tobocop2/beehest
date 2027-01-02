package flow

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// PhaseInput describes one agent phase of an item. Run is the id of the run that queued the phase.
// Prompt is the rendered prompt, which is the whole brief. Resume is the session to continue.
// Model, Timeout and IdleTimeout go to the agent as they are.
type PhaseInput struct {
	Run string `json:"run"`
	// finished are the ids of the ended agent runs that a resume kept of the call, and taken are the ids of the ones that the calls of the run took.
	// moved is true for the first try of a call that a changed workflow file put at another place. They are no part of the record.
	finished []string
	taken    []string
	moved    bool
	// limited is the id of the run whose limit moves the call to its fallback. It is no part of the record.
	limited string
	// Place is the place of the call. It is fixed when the agent run starts, and a resume finds the runs of the call by it.
	Place callPlace `json:"place,omitzero"`
	// Tree is the root run of the item tree of Run, which the spend row of the phase names. The script sets it before it queues the phase.
	Tree string `json:"tree,omitempty"`
	// Call is the name of the agent call, such as agent:fix#1. The stop at a cap and the error of a look name it.
	Call    string `json:"call,omitempty"`
	Item    string `json:"item"`
	Project string `json:"project"`
	Login   string `json:"login"`
	// StateID is the StateID of the run that queued the phase.
	StateID string `json:"state_id,omitempty"`
	// Severity is the severity of the item, which sets the place of the phase in its queue. It is left out for an item with none.
	Severity string `json:"severity,omitempty"`
	// Rerun is true for a phase that runs a call again: a new try after a bad output file, or the rerun after a provider limit. It is left out of the first run of a call.
	Rerun bool `json:"rerun,omitempty"`

	Prompt      string        `json:"prompt,omitempty"`
	Resume      string        `json:"resume,omitempty"`
	Model       string        `json:"model,omitempty"`
	Timeout     time.Duration `json:"timeout,omitempty"`
	IdleTimeout time.Duration `json:"idle_timeout,omitempty"`

	// MaxBudget is the max_budget_usd of the step. It is left out of a recorded phase for a step that sets none.
	MaxBudget float64 `json:"max_budget_usd,omitempty"`

	// MaxContextPercent is the max_context_percent of the step. It is left out of a recorded phase for a step that sets none.
	MaxContextPercent int `json:"max_context_percent,omitempty"`

	// TimeoutAsStop is the timeout_as_stop of the step: true ends a run that a timeout stopped as a result with the stop timeout. It is left out of a recorded phase for a step that does not ask.
	TimeoutAsStop bool `json:"timeout_as_stop,omitempty"`

	// NoEdits is true for a step with edits = False. Such a step runs on the review queue. It is left out of a recorded phase for a step that may edit, so a stored phase keeps its form.
	NoEdits bool `json:"no_edits,omitempty"`

	// At is the fetched head that a step with edits = False reads in its checkout. It is left out of a recorded phase for a step that reads the head of the item.
	At string `json:"at,omitempty"`

	// Subagents is true for a step with subagents = True. It is left out of a recorded phase for any other step, so a stored phase keeps its form and starts no subagent.
	Subagents bool `json:"subagents,omitempty"`

	// Sandbox is the sandbox of the step. It is left out of a recorded phase for a step with no sandbox, and a phase without it runs with no sandbox,
	// so a stored phase keeps its form and a replay never reads the current default of the project.
	Sandbox *model.Sandbox `json:"sandbox,omitempty"`

	// Skills are the skills that the prompt of the step declares. It is left out of a recorded phase for a step that declares none.
	Skills []string `json:"skills,omitempty"`

	// OutputFile is the file where the agent writes its declared outputs. Outputs names them. Outputs is left out for a call that declares none.
	OutputFile string   `json:"output_file,omitempty"`
	Outputs    []string `json:"outputs,omitempty"`
	// Shapes holds the JSON Schema of each typed output, by name. The agent reads none of it: the dry run writes a value that fits. It is left out for a call with no typed output.
	Shapes map[string]json.RawMessage `json:"shapes,omitempty"`

	// Data is the JSON text of the data keyword that the render step recorded, which the phase writes to the data file of the item and the call before each start
	// of the agent. It is left out of a recorded phase for a call with no data.
	Data string `json:"data,omitempty"`

	// ResetPassed is true for the rerun after a provider limit whose reset time had passed. A rerun that a limit with a past reset time stops again fails.
	// It is left out of a recorded phase for any other run.
	ResetPassed bool `json:"reset_passed,omitempty"`

	// BackoffOver is true for the rerun after the last wait of the backoff. A rerun that a limit with a backoff stops again fails.
	// It is left out of a recorded phase for any other run.
	BackoffOver bool `json:"backoff_over,omitempty"`

	// Limited is the run that a provider limit stopped, for the rerun after the reset, and is left out of a recorded phase for any other run.
	Limited *LostRun `json:"limited,omitempty"`

	// Refused is the run whose output file beehest refused, for the try that corrects the file, and is left out of a recorded phase for any other run.
	// Its session is empty when that run named none.
	Refused *LostRun `json:"refused,omitempty"`

	// StartHead is the commit of the item folder when the render step of the call ran. The record of a lost start holds the diff summary since that commit.
	// It is empty for a plain folder.
	StartHead string `json:"start_head,omitempty"`

	// TreeStart is the commit that the run made the worktree of a round item at. The diff of a lost start makes a removed worktree again there.
	// It is left out of a recorded phase for any other item.
	TreeStart string `json:"tree_start,omitempty"`

	// Base is the base branch of the round that spawned the run. A worktree that someone removed is cut there again. It is left out for any other run.
	Base string `json:"base,omitempty"`

	// FallbackRunner is the free runner that a spent limit moves the step to. It is left out for a call with no fallback.
	FallbackRunner string `json:"fallback_runner,omitempty"`
	// OnFallback says that this run is on the free fallback: its CLI must report no cost, and its session stays there. It is a fact of the start.
	// The file of a resume can name another fallback, so no code compares the login with the name of the file to know it.
	OnFallback bool `json:"on_fallback,omitempty"`

	// StartTracked is the start of the tracked files that the first try of a call with edits = False read. Each later try and each rerun after a limit carries it,
	// as they carry StartHead, so the end check of the call compares with the start of the call and not with the start of the try. It is nil until a try read it.
	StartTracked *TrackedStart `json:"start_tracked,omitempty"`
}

// movesToFallback says whether the limit that stopped a run moves the step to its fallback: the call names one, the run is not on it, and the limit is one that does not back off.
func (in PhaseInput) movesToFallback(limit agent.Limit) bool {
	// A pool can pick the runner that is also the fallback. The step does not move onto the runner that just hit its limit.
	return in.FallbackRunner != "" && !in.OnFallback && in.Login != in.FallbackRunner && !limit.BacksOff()
}

// freeRunCost is a run on the free fallback whose CLI reported dollars: the runner and the model of the run, and the dollars.
type freeRunCost struct {
	Login   string  `json:"login"`
	Model   string  `json:"model"`
	Dollars float64 `json:"dollars"`
}

// brokenPromise returns the run when it was on the free fallback of its call and its CLI reported dollars, and nil otherwise.
func (in PhaseInput) brokenPromise(result agent.Result) *freeRunCost {
	dollars := reportedDollars(result)
	if !in.OnFallback || !(dollars > 0) {
		return nil
	}

	return &freeRunCost{Login: in.Login, Model: in.Model, Dollars: dollars}
}

// reportedDollars is the dollars that the CLI itself wrote for the run, or 0. An estimate that beehest made is no report. The dollars that a CLI wrote
// after a stop are one, although the caps count them as an estimate.
func reportedDollars(result agent.Result) float64 {
	if result.Estimated {
		return result.ReportedAfterStop
	}

	return result.Cost
}

// PhaseOutput records how the agent of a phase ended. Session, Transcript, Text, Skills and Violations describe the session that ended.
// The phase is a recorded step, so a replay reads Violations from the record and scans no transcript again.
type PhaseOutput struct {
	Outcome    agent.Outcome `json:"outcome"`
	ExitCode   int           `json:"exit_code"`
	Note       string        `json:"note"`
	Session    string        `json:"session,omitempty"`
	Transcript string        `json:"transcript,omitempty"`
	Text       string        `json:"text,omitempty"`
	Skills     []string      `json:"skills,omitempty"`
	Violations []string      `json:"violations,omitempty"`
	// Denials lists the tool calls that the permission check of the agent CLI refused. It is left out of a recorded phase that has none.
	Denials []agent.Denial `json:"denials,omitempty"`
	// Stderr is the redacted tail of the error stream of the agent CLI. It is left out of a recorded phase whose CLI wrote none.
	Stderr string `json:"stderr,omitempty"`
	// Spend is the cost of the run: the dollars that the agent CLI reported, or an estimate that beehest made from the tokens, or the mark that the cost is unknown.
	agent.Spend
	// PaidOnFree is set for a run on the free fallback whose CLI reported dollars. It is left out of a recorded phase for any other run.
	PaidOnFree *freeRunCost `json:"paid_on_free,omitempty"`
	// Limit is the provider limit that stopped a run that ended as limited. It is left out of a recorded phase for any other run, so a stored phase keeps its form.
	Limit *agent.Limit `json:"limit,omitempty"`
	// Resumed is true for a run that resumed the session of a lost start or of a run that a provider limit stopped. It is left out of a recorded phase for any other run.
	Resumed bool `json:"resumed,omitempty"`
	// CapStop is the run cap or the tree cap that stopped the look of the phase, so no agent ran. It is left out of a recorded phase for any other run.
	CapStop *CapStop `json:"cap_stop,omitempty"`
	// ResumeOf is the session of the lost start or the limited run that this run was given to resume, and is left out of a recorded phase for any other run.
	ResumeOf string `json:"resume_of,omitempty"`
	// Execution is the id of the agent execution that the phase ran, which is the key of its spend row. It is left out of a recorded phase that ran no agent.
	Execution string `json:"execution,omitempty"`
	// Lost is the executions that ended with no record, whose cost Spend holds too. It is left out of a recorded phase that lost none.
	Lost []paidLost `json:"lost_runs,omitempty"`
	// StartTracked is the start of the tracked files of a call with edits = False: the one that the input carried, or the one this phase read.
	// It is left out of a recorded phase that read none.
	StartTracked *TrackedStart `json:"start_tracked,omitempty"`

	// run is the id of the phase. The waiting run sets it, and no record holds it.
	run string
}

// executions lists the ids of the agent executions whose cost the output holds.
func (o PhaseOutput) executions() []string {
	var ids []string
	if o.Execution != "" {
		ids = append(ids, o.Execution)
	}

	for _, lost := range o.Lost {
		ids = append(ids, lost.ID)
	}

	return ids
}

// phase runs the steps of the phase and adds the cost of its lost runs to the output, also when a step fails.
func (e *Engine) phase(ctx dbos.Context, in PhaseInput) (PhaseOutput, error) {
	out, err := e.phaseSteps(ctx, in)

	return e.withLost(in, out), err
}

// phaseSteps waits for a slot of the agent, then runs the phase in it. The wait comes before the claim, the look at the caps and the start mark,
// so each of them is read when the agent can start, and a step that only waited leaves no start mark.
func (e *Engine) phaseSteps(ctx dbos.Context, in PhaseInput) (PhaseOutput, error) {
	slot, err := e.takeAgentSlot(ctx, in)
	if err != nil {
		return PhaseOutput{}, err
	}

	defer e.slots.leaveUnstarted(slot)

	return e.slottedPhase(ctx, slot, in)
}

// slottedPhase waits for a trusted claim of its run, looks at the caps, then runs the agent as a step; a cap stop ends it with the stop and no agent run.
func (e *Engine) slottedPhase(ctx dbos.Context, slot *agentSlot, in PhaseInput) (PhaseOutput, error) {
	claim, _, err := e.awaitClaim(ctx, in)
	if err != nil {
		return PhaseOutput{}, err
	}

	e.priceLost(ctx, in)

	if check, err := e.lookAtCaps(ctx, in); err != nil || check.Stop != nil {
		return PhaseOutput{CapStop: check.Stop}, err
	}

	in, lost, err := e.markStarts(ctx, in)
	if err != nil {
		return PhaseOutput{}, err
	}

	in, earlier := in.correcting(cmp.Or(lost, in.Limited))

	return e.agentStep(ctx, claim, slot, in, earlier)
}

// correcting returns the input and the earlier run of a start, with later the lost or limited run that the start follows.
// The fault of a refused run that named no session goes into the prompt. A refused run with a session is resumed, or its later run is.
func (in PhaseInput) correcting(later *LostRun) (PhaseInput, *LostRun) {
	if in.Refused != nil && in.Refused.Session == "" {
		in.Prompt += "\n\n" + in.Refused.Note

		return in, later
	}

	return in, in.Refused.then(later)
}

// agentStep runs the agent of the phase as a step, under the claim of its run. The record of a failed step holds its output and its error, so the cost of the failed run is in the record.
// lost is the lost or limited run that the start follows, or nil.
func (e *Engine) agentStep(ctx dbos.Context, claim context.Context, slot *agentSlot, in PhaseInput, lost *LostRun) (PhaseOutput, error) { //nolint:revive // ctx of the workflow first, then the context of the claim
	return runStep(e, ctx, agentStepName, func(c context.Context) (PhaseOutput, error) {
		return e.runAgent(c, claim, slot, in, lost)
	})
}

// runAgent starts the agent of one phase under the context of the claim of its run, and waits for it, at most the stop limit after the agent was told to stop.
// The agent dies with its process group when the claim ends, or when the phase is canceled, times out or ends. A loss of the claim either comes first, and the
// start finds its context done, or comes after, and the end of the context kills the group: no lock and no list of groups to kill on a loss.
// ctx is the context of the step, which saves each session id that the agent names.
func (e *Engine) runAgent(ctx, claim context.Context, slot *agentSlot, in PhaseInput, lost *LostRun) (PhaseOutput, error) {
	agentCtx, cancel := context.WithCancelCause(claim)
	defer cancel(nil)

	defer context.AfterFunc(ctx, func() { cancel(context.Cause(ctx)) })()

	// The runner also stops its agent on its own, at a limit or a cap, and the stop limit starts there too.
	told, tell := context.WithCancel(agentCtx)
	defer tell()

	defer e.noticeAgentStop(told, in)()

	return e.endOrStopLimit(told, slot, func() (PhaseOutput, error) {
		return e.runPlaced(ctx, agentCtx, slot, in, lost, tell)
	})
}

// runPlaced runs the agent of a phase that has its slot, and judges its end. The process rows belong to this one agent run, so they stay until it returns,
// also when the attempt of its item ended before. stopped is called when the runner tells the agent to stop.
func (e *Engine) runPlaced(ctx, agentCtx context.Context, slot *agentSlot, in PhaseInput, lost *LostRun, stopped func()) (PhaseOutput, error) {
	holder := &attempt{in: ItemInput{Item: in.Item, Project: in.Project}}
	defer e.endGroups(holder)

	data, execution, err := e.prepareAgent(ctx, in)
	if err != nil {
		return PhaseOutput{}, err
	}

	// The running mark of the execution ends here at the latest. After a panic the row keeps its bound, and the sums count it.
	defer e.ledger.Release(execution)

	request := e.agentRequest(ctx, holder, in, data, lost)
	request.Started, request.Stopped = e.slotProcess(slot, request.Started), stopped
	defer e.watch(ctx, in, &request)()

	return e.runRequest(ctx, agentCtx, in, execution, lost, request)
}

// slotProcess returns a Started that notes the process in the slot, so that an error can name it, and then records it.
func (e *Engine) slotProcess(slot *agentSlot, record func(pid int, unit string)) func(pid int, unit string) {
	return func(pid int, unit string) {
		e.slots.ran(slot, pid)
		record(pid, unit)
	}
}

// noticeAgentStop says on the terminal that the agent of the phase still runs, a part of the stop limit after the end of ctx (stopNoticePart).
// The phase keeps its slot until the agent has stopped or the stop limit is over. An engine that stops says nothing. The returned function ends the notice.
func (e *Engine) noticeAgentStop(ctx context.Context, in PhaseInput) func() {
	ended := make(chan struct{})

	stop := context.AfterFunc(ctx, func() {
		select {
		case <-ended:
		case <-e.ctx.Done():
		case <-time.After(e.stopLimit() / stopNoticePart):
			e.progress.say("the agent of item %s in run %s was told to stop and still runs. The agent steps behind it wait for its end. %s after the order to stop, a step of the same item, or a step with no other place, ends with an error. Stop the process of that agent to go on", in.Item, in.Run, e.stopLimit())
		}
	})

	return func() {
		stop()
		close(ended)
	}
}

// runRequest runs the agent for a request and judges the end of the phase. A call with edits = False also gets the start of the tracked files in its output.
func (e *Engine) runRequest(ctx, agentCtx context.Context, in PhaseInput, execution string, lost *LostRun, request AgentRequest) (PhaseOutput, error) {
	start := e.trackStart(ctx, in, &request)
	result, err := e.deps.Agents.Run(e.noteLeft(agentCtx), request)

	out, err := e.finishAgent(ctx, in, execution, lost, result, err)
	out.StartTracked = start()

	return out, err
}

// prepareAgent makes the worktree of the item when it is missing, then writes the files of the call and the spend row of the execution that follows.
// It returns the data file and the id of the execution.
func (e *Engine) prepareAgent(ctx context.Context, in PhaseInput) (string, string, error) {
	if err := e.phaseTree(ctx, in); err != nil {
		return "", "", err
	}

	data, err := e.callFiles(in)
	if err != nil {
		return "", "", err
	}

	execution, err := e.startSpend(ctx, in)

	return data, execution, err
}

// finishAgent judges the end of the phase, names the execution and the run that it resumes in the output, and sets the cost of the execution in the ledger.
func (e *Engine) finishAgent(ctx context.Context, in PhaseInput, execution string, lost *LostRun, result agent.Result, runErr error) (PhaseOutput, error) {
	out, err := e.judgePhase(ctx, in, result, runErr)
	out.ResumeOf, out.Execution = lost.session(), execution
	out = e.settleSpend(in, out, reportedDollars(result))
	e.endSpend(ctx, execution, in, out)

	return out, err
}

// judgePhase returns the output of a phase from the result of its agent, and the error that ends the phase.
// A limit with no reset time gets the one that the usage read gives. The end of the phase is judged inside the step, so a phase that did not exit with code 0,
// and that no cap and no provider limit with an end to its wait stopped, is a failed step that beehest resume reruns.
func (e *Engine) judgePhase(ctx context.Context, in PhaseInput, result agent.Result, runErr error) (PhaseOutput, error) {
	out := phaseOutput(result)
	out.PaidOnFree = in.brokenPromise(result)

	if runErr != nil {
		return out, runErr
	}

	if err := e.dateLimit(ctx, in, &out); err != nil {
		return out, err
	}

	e.signalLimit(out)

	return out, phaseEnd(in, out, e.deps.Clock.wall())
}

// agentRequest is the request for the agent of a phase. Its process groups are rows of the attempt holder. data is the data file of the phase.
// Each request gets its own scope name, which the process row records with the group, when agents run in a scope (see Deps.Scoped). Otherwise the name and the unit of the row stay empty.
func (e *Engine) agentRequest(ctx context.Context, holder *attempt, in PhaseInput, data string, lost *LostRun) AgentRequest {
	unit := ""
	if e.deps.Scoped != nil && e.deps.Scoped() {
		unit = proc.NewUnit()
	}

	return AgentRequest{
		Run: in.Run, Call: in.Call, Item: in.Item, Project: in.Project, Login: in.Login, Started: e.recordGroup(ctx, holder, in), Replaced: e.dropGroup(ctx, holder, in), Scope: unit, Redact: e.redact, Warn: e.warnOf(in.Run), Lost: lost,
		Prompt: in.Prompt, Resume: in.Resume, Model: in.Model, Timeout: in.Timeout, IdleTimeout: in.IdleTimeout,
		MaxBudget: in.MaxBudget, MaxContextPercent: in.MaxContextPercent, NoEdits: in.NoEdits, At: in.At, Subagents: in.Subagents, Sandbox: in.Sandbox, Skills: in.Skills, OutputFile: in.OutputFile, Outputs: in.Outputs, Shapes: in.Shapes,
		DataFile: data, Paid: e.paid(ctx, in), StateID: in.StateID,
	}
}

// warnOf returns the function that shows one line about a step of the run on the terminal and writes it to the log.
func (e *Engine) warnOf(run string) func(context.Context, string) {
	return func(ctx context.Context, text string) {
		e.progress.say("%s warning: %s", run, model.OneLine(e.redact(text)))
		e.logger.WarnContext(ctx, text, "run", run)
	}
}

// phaseTree makes a removed worktree of the item again with the arguments of the render step, so the agent finds it whichever of the phase and its run starts first.
func (e *Engine) phaseTree(ctx context.Context, in PhaseInput) error {
	if _, err := e.deps.Trees.Ensure(ctx, in.Project, in.Item, in.TreeStart, in.Base); err != nil {
		return fmt.Errorf("find the folder of item %s: %w", in.Item, err)
	}

	return nil
}

// callFiles checks the output file of the phase and writes its data file, which it returns.
func (e *Engine) callFiles(in PhaseInput) (string, error) {
	if err := e.checkOutputFile(in); err != nil {
		return "", err
	}

	return e.writeData(in)
}

// checkOutputFile stops a phase that declares outputs and names an output file other than the one file of the folder of its call,
// because the sandbox opens the folder of the output file to the agent.
func (e *Engine) checkOutputFile(in PhaseInput) error {
	if derived := outputFile(e.dir, in.Item, in.Call); len(in.Outputs) > 0 && in.OutputFile != derived {
		return fmt.Errorf("the agent phase of item %s names the output file %s, and the output file of this item and step is %s. The agent did not start. %s",
			in.Item, in.OutputFile, derived, startOverStep(in.Run, in.Item, in.Project))
	}

	return nil
}

// writeData writes the recorded data of the phase, mode 0600, to the data file that the engine derives for the item and the call, and returns that file.
// A phase with no data writes nothing and returns "". A phase with data and no call name stops before the agent starts.
func (e *Engine) writeData(in PhaseInput) (string, error) {
	if in.Data == "" {
		return "", nil
	}

	if in.Call == "" {
		return "", fmt.Errorf("the agent phase of item %s has data and no step name, so beehest cannot find its data file. The agent did not start. Start a new run", in.Item)
	}

	file := dataFile(e.dir, in.Item, in.Call)

	err := errors.Join(os.MkdirAll(filepath.Dir(file), outputsMode), os.WriteFile(file, []byte(in.Data), dataMode), os.Chmod(file, dataMode))
	if err != nil {
		return "", fmt.Errorf("write the data file %s of the step: %w", file, err)
	}

	return file, nil
}

// phaseOutput records how the agent of a phase ended.
func phaseOutput(result agent.Result) PhaseOutput {
	return PhaseOutput{
		Outcome: result.Outcome, ExitCode: result.ExitCode, Note: result.Note, Session: result.Session, Transcript: result.Transcript,
		Text: result.Text, Skills: result.Skills, Violations: result.Violations, Denials: result.Denials, Stderr: result.Stderr, Spend: result.Spend, Limit: result.Limit, Resumed: result.Resumed,
	}
}

// sessionEvent is the key of the event in which a phase saves the session id of its agent while the agent runs. A lost step records no output,
// and the event outlives the loss.
const sessionEvent = "session"

// watch starts what goes with the agent while it runs, and connects the request to it: the saver of its session ids, the writer of its stream,
// and the messages of the people who follow the run. The function it returns writes what waits and ends all of them. The caller must call it once.
func (e *Engine) watch(ctx context.Context, in PhaseInput, request *AgentRequest) func() {
	saver, stream := e.saveSession(ctx, in), e.openStream(ctx, in)
	people := e.listen(ctx, in, stream)

	request.Said, request.Talk = stream.say, people.talk(cmp.Or(e.deps.Clock.Poll, followPoll))
	request.Named = func(session string) {
		saver.name(session)
		people.named(session)
	}

	return func() {
		people.finish()
		stream.finish()
		saver.finish()
	}
}

// saveSession starts the saver that writes the session ids of the agent as the event of the phase, from the context of the agent step.
// The library writes the event of a step at once, with no step of its own. Each write is logged. A refused write lets the run go on: a replay of a lost step then starts fresh.
// While the store is down, the library retries the write until the step ends. Only the saver waits then, so the agent and the reading of its output go on.
func (e *Engine) saveSession(ctx context.Context, in PhaseInput) *sessionSaver {
	// The library runs every step body with a context of its own. Any other context leaves step nil, and the write then fails and is logged.
	var step dbos.Context
	if c, isStep := ctx.(dbos.Context); isStep {
		step = c
	}

	return startSessionSaver(func(session string) {
		if err := dbos.SetEvent(step, sessionEvent, session); err != nil {
			e.logger.WarnContext(ctx, "cannot save the session of the agent", "item", in.Item, "session", session, "error", err)

			return
		}

		e.logger.InfoContext(ctx, "saved the session of the agent", "item", in.Item, "session", session)
	})
}

// sessionSaver writes the session ids of an agent on a goroutine of its own. The tap gives it each new id on the goroutine that reads the output of the agent,
// so a write that waits for the store never stops that reading. Only the newest id waits for a write: the event keeps only the last value,
// so an id that a newer one replaces before its write is not written.
type sessionSaver struct {
	write   func(session string)
	mu      sync.Mutex
	pending string
	// wake holds one signal that an id waits. stop ends the goroutine after it writes the id that waits, and done closes when it ended.
	wake, stop, done chan struct{}
}

// startSessionSaver starts the goroutine of a saver that writes each id with write. The caller must call finish once.
func startSessionSaver(write func(session string)) *sessionSaver {
	s := &sessionSaver{write: write, wake: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{})}

	go s.run()

	return s
}

// name gives a new session id to the saver. It never waits for the write.
func (s *sessionSaver) name(session string) {
	s.mu.Lock()
	s.pending = session
	s.mu.Unlock()

	select {
	case s.wake <- struct{}{}:
	default: // a signal waits already, and the write that it starts reads the newest id
	}
}

// run writes the id that waits after each signal. Each turn checks the stop first: once finish closed it, the next turn writes the id that waits
// and ends, even when a signal waits too.
func (s *sessionSaver) run() {
	defer close(s.done)

	for {
		select {
		case <-s.stop:
			s.flush()

			return
		default:
		}

		select {
		case <-s.wake:
			s.flush()
		case <-s.stop: // the next turn writes the id that waits
		}
	}
}

// flush writes the id that waits, if one waits.
func (s *sessionSaver) flush() {
	s.mu.Lock()
	session := s.pending
	s.pending = ""
	s.mu.Unlock()

	if session != "" {
		s.write(session)
	}
}

// finish waits until the saver wrote the newest id and its goroutine ended, so the event is written before the step records its output.
func (s *sessionSaver) finish() {
	close(s.stop)
	<-s.done
}

// recordGroup returns the function that writes the process group of an agent, or of a server of its CLI, to the process file with its scope, as a row of a.
// A failed write is logged. The file serves the next start of beehest run: the next worker kills the groups that a crash left.
func (e *Engine) recordGroup(ctx context.Context, a *attempt, in PhaseInput) func(pid int, unit string) {
	return func(pid int, unit string) {
		if err := e.procs.add(ctx, a, pid, unit); err != nil {
			e.logger.WarnContext(ctx, "cannot record the agent process", "item", in.Item, "error", err)
		}
	}
}

// dropGroup returns the function that removes the row of a server which the run stopped before the agent ended. A failed write is logged.
func (e *Engine) dropGroup(ctx context.Context, a *attempt, in PhaseInput) func(pid int) {
	return func(pid int) {
		if err := e.procs.drop(a, pid); err != nil {
			e.logger.WarnContext(ctx, "cannot remove the agent process", "item", in.Item, "error", err)
		}
	}
}

// trackJobs returns a context that writes the process group and the scope of each program that starts under it on this machine to the process file, and the
// function that forgets those rows. The next worker stops what a crash left before it runs a call again, so no program of a call runs twice at once.
func (e *Engine) trackJobs(ctx context.Context) (context.Context, func()) {
	holder := &attempt{}

	return proc.WithStarted(e.noteLeft(ctx), func(pid int, scope string) {
		if err := e.procs.add(ctx, holder, pid, scope); err != nil {
			e.logger.WarnContext(ctx, "cannot record the process of a command", "error", err)
		}
	}), func() { e.endGroups(holder) }
}

// noteLeft returns a context under which the stop of a program logs the processes that it could not end.
func (e *Engine) noteLeft(ctx context.Context) context.Context {
	return proc.WithLeft(ctx, func(err error) {
		e.logger.WarnContext(ctx, "processes may still run after the stop of a step", "error", err)
	})
}

// endGroups forgets the process groups of a in the process file.
func (e *Engine) endGroups(a *attempt) {
	if err := e.procs.release(a); err != nil {
		e.logger.Warn("cannot update the agent process file", "error", err)
	}
}

// agentQueueName is the queue of an agent step: a read-only step (edits = False) runs on the reviews queue, a step that edits on the agents queue.
func agentQueueName(noEdits bool) string {
	if noEdits {
		return reviewsQueueName
	}

	return queueName
}

// agentQueue is the registered queue that agentQueueName names for a step.
func (e *Engine) agentQueue(noEdits bool) dbos.Queue { //nolint:ireturn // the queue type of the workflow library
	if agentQueueName(noEdits) == reviewsQueueName {
		return e.reviewQueue
	}

	return e.queue
}

// queuePhase runs a phase as a child workflow on the queue of its step, keyed by the login, and waits for it. It returns how the agent ended.
func (e *Engine) queuePhase(ctx dbos.Context, in PhaseInput) (PhaseOutput, error) {
	in.Run, in.StateID = workflowID(ctx), stateID(ctx)

	if _, err := e.claimed(in.Run, in.Item, in.Project); err != nil {
		return PhaseOutput{}, err
	}

	handle, err := e.startPhase(ctx, in)
	if err != nil {
		return PhaseOutput{}, fmt.Errorf("queue the agent step of item %s: %w", in.Item, cmp.Or(engineStop(e.ctx, err), err))
	}

	out, err := awaitResult(ctx, e.ctx, handle, e.deps.Clock.resultOptions())
	out.run = handle.GetWorkflowID()

	return out, err
}

// startPhase puts the phase on its queue under the first free id of this step.
func (e *Engine) startPhase(ctx dbos.Context, in PhaseInput) (dbos.WorkflowHandle[PhaseOutput], error) {
	id, err := e.nextPhaseID(ctx, in)
	if err != nil {
		return nil, err
	}

	return dbos.RunWorkflow(ctx, e.phase, in, dbos.WithWorkflowID(id), dbos.WithQueue(e.agentQueue(in.NoEdits)), dbos.WithQueuePartitionKey(in.Login), dbos.WithPriority(placeOf(model.Severity(in.Severity), false))) //nolint:wrapcheck // the caller names the item
}

// childResult is how a child workflow ended.
type childResult[T any] struct {
	out T
	err error
}

// settle returns the result of a child. The child run sees the stop of the engine before the context of the waiting run is canceled, and its error can arrive first.
// An error that arrives after the engine stopped is the stop, not a failure of the phase: the run stays open for the next start.
// An error that arrives with a cancel of the waiting run is the stop too, so the record is the same whichever branch of the select ran.
func (r childResult[T]) settle(ctx, engine dbos.Context) (T, error) { //nolint:ireturn // the result is the type of the child workflow
	if stop := engineStop(engine, r.err); stop != nil {
		var none T

		return none, stop
	}

	if r.err != nil && ctx.Err() != nil {
		var none T

		return none, stopError(ctx)
	}

	return r.out, r.err
}

// engineStop is the stop error when err is set and the engine has stopped, and nil otherwise. It reads the context of the engine, which the library cancels before the context of any run.
func engineStop(engine context.Context, err error) error {
	if err != nil && engine.Err() != nil {
		return stopError(engine)
	}

	return nil
}

// awaitResult waits for the result of a child workflow. A stop of the engine (its context) ends the wait without a failure, even when the error of the child comes first. A cancel of ctx ends the wait at once:
// the polling handle of the workflow library does not watch the context, so a stopped engine would wait for the phase to end.
func awaitResult[T any](ctx, engine dbos.Context, handle dbos.WorkflowHandle[T], options []dbos.GetResultOption) (T, error) { //nolint:ireturn // the result is the type of the child workflow
	done := make(chan childResult[T], 1)

	go func() {
		out, err := handle.GetResult(options...)
		done <- childResult[T]{out: out, err: err}
	}()

	return awaitDone(ctx, engine, done)
}

// awaitDone ends the wait for the result on done, or at the cancel of ctx, whichever the select takes first.
func awaitDone[T any](ctx, engine dbos.Context, done <-chan childResult[T]) (T, error) { //nolint:ireturn // the result is the type of the child workflow
	select {
	case finished := <-done:
		return finished.settle(ctx, engine)
	case <-ctx.Done():
		var none T

		return none, stopError(ctx)
	}
}

// stopError is the error of a step that stops because ctx is done. It wraps context.Canceled as well as the cause. The library records a run as failed
// when a step returns a plain cause in the instant between the close of the context and its own cancel hook, and as stopped only when the error is a cancel.
// Every wait inside a step returns this error when its context ends.
func stopError(ctx context.Context) error {
	return errors.Join(ctx.Err(), context.Cause(ctx))
}

// endedByTimeout is true for a run that the timeout or the idle_timeout of the step ended.
func endedByTimeout(outcome agent.Outcome) bool {
	return outcome == agent.OutcomeTimedOut || outcome == agent.OutcomeIdle
}

// phaseEnd turns a phase that did not exit with code 0 into an error that names the step.
// A run that a cap stopped (turns or dollars) is not a failure: the output `stop` names the cap and the workflow decides what follows.
// A run that a provider limit stopped is not a failure either: the item run waits for the reset and runs the call again, so the wait holds no slot of the queue.
// A run that a timeout ended is not a failure either when the step asks with timeout_as_stop: the output `stop` is then `timeout`.
// Only a limit that no wait ends fails the phase (see limitEnd). now is the wall clock at the end of the run.
func phaseEnd(in PhaseInput, out PhaseOutput, now time.Time) error {
	if out.Outcome == agent.OutcomeLimited && out.Limit != nil {
		return limitEnd(in, *out.Limit, now)
	}

	if out.Outcome == agent.OutcomeTurnCap || out.Outcome == agent.OutcomeBudgetCap || out.Outcome == agent.OutcomeContextCap {
		return nil
	}

	if in.TimeoutAsStop && endedByTimeout(out.Outcome) {
		return nil
	}

	if out.Outcome != agent.OutcomeExited || out.ExitCode != 0 {
		return fmt.Errorf("%s of item %s ended as %s (exit %d): %s", failedStep(in, out.Outcome), in.Item, out.Outcome, out.ExitCode, noteAndNext(in, out.Note))
	}

	return nil
}

// noteAndNext is the note of a failed phase with the command that works after it. A note that ends with the advice of a refused step cap names that command itself.
func noteAndNext(in PhaseInput, note string) string {
	next, isPass := failedPassStep(in.Run, in.Item, in.Project)

	switch {
	case strings.Contains(note, agent.StepCapResume) && isPass:
		return strings.Replace(note, agent.StepCapResume, next, 1)
	case strings.Contains(note, agent.StepCapResume):
		return strings.ReplaceAll(note, "<item>", in.Item)
	}

	return strings.TrimSuffix(note, ".") + ". " + causeStep(in.Run, in.Item, in.Project)
}

// failedStep names the step in the error of a phase. A run that a limit ended has the name of its call too, because the limit of one step is what the owner changes.
func failedStep(in PhaseInput, outcome agent.Outcome) string {
	if endedByTimeout(outcome) {
		return "the agent step " + in.Call
	}

	return "the agent step"
}
