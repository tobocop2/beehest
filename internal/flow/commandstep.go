package flow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/agent"
	gatepkg "github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
	trackerstore "github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/workflow"
)

// commandPlan is a command call after its check: the request, the stop codes, the label, and the policy of its tries.
type commandPlan struct {
	request CommandRequest
	stops   []int
	label   string
	tries   tries
}

// commandArgs unpacks the arguments of the command builtin. A keyword that the call leaves out holds its default.
func commandArgs(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (commandRaw, error) {
	c := commandRaw{failure: string(workflow.FailureRaise), atGiven: gave(kwargs, atKeyword)}

	err := unpack(b, args, kwargs, map[string]any{
		runKeyword: &c.run, hostKeyword: &c.host, "stdin": &c.stdin, "env": &c.own, timeoutKeyword: &c.timeout, maxNewProcessesKeyword: &c.processes, slotsKeyword: &c.slots, "stop_on_rc": &c.codes, string(sandboxKeyword): &c.sandbox, atKeyword: &c.at, nameKeyword: &c.label,
		retriesKeyword: &c.retries, backoffKeyword: &c.backoff, failureKeyword: &c.failure,
	})

	return c, err
}

// commandCall unpacks and checks the arguments of the command builtin.
func (s *script) commandCall(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (commandPlan, error) {
	c, err := commandArgs(b, args, kwargs)
	if err != nil {
		return commandPlan{}, err
	}

	if err := workflow.HostWord(c.host); err != nil {
		return commandPlan{}, fmt.Errorf("%s: %w", builtinCommand, err)
	}

	pinned := s.pinCall(&c.host)

	plan := commandPlan{label: c.label}
	if plan.request, plan.stops, err = s.commandRequest(c); err != nil {
		return plan, s.pinRefusal(pinned, err)
	}

	plan.tries, err = triesOf(c)

	return plan, err
}

// triesOf reads the retry policy and the failure mode of a call.
func triesOf(c commandRaw) (tries, error) {
	policy, err := workflow.Retry(c.retries, c.backoff)
	if err != nil {
		return tries{}, err
	}

	if err := workflow.RetrySlots(c.retries, c.slots != nil && c.slots != starlark.None); err != nil {
		return tries{}, err
	}

	if !slices.Contains(workflow.FailureModes(), c.failure) {
		return tries{}, fmt.Errorf("failure is %q. Use \"raise\" or \"return\"", c.failure)
	}

	return tries{policy: policy, failure: workflow.FailureMode(c.failure)}, nil
}

// commandRaw are the arguments of a command call as the file wrote them.
type commandRaw struct {
	label, timeout, host, stdin string
	backoff, failure            string
	retries                     int
	run, own, codes             starlark.Value
	// processes is max_new_processes as the file wrote it. It stays a value so that a text or a fraction is refused with its own message.
	processes starlark.Value
	// slots is the slot class as the file wrote it. It stays a value so that an empty text and None are refused with their own message.
	slots starlark.Value
	// sandbox is the sandbox keyword as the file wrote it.
	sandbox starlark.Value
	// at is the commit of a fetched pull request. atGiven is true when the call has the keyword, also with an empty text.
	at      string
	atGiven bool
}

// commandRequest checks the arguments of a command call and makes its request and its stop codes.
func (s *script) commandRequest(c commandRaw) (CommandRequest, []int, error) {
	request, err := s.request(c.run, c.host, c.timeout)
	if err != nil {
		return request, nil, err
	}

	request.Stdin = c.stdin

	if request.MaxNewProcesses, request.SlotClass, err = limitsOf(c); err != nil {
		return request, nil, err
	}

	if err = errors.Join(s.confine(&request, c), s.setCommit(&request, builtinCommand, c.at, c.atGiven)); err != nil {
		return request, nil, err
	}

	stops, err := workflow.StopCodes(c.codes)

	return request, stops, err
}

// setCommit sets the commit of a gate or a command call from its at keyword, with the rule of checkCommit. After a pr_fetch it refuses a call with no at,
// which tests the item folder and not the pull request. An empty at says that this is meant.
// A command on a host runs in a clone at the commit. A program gate on a host takes no commit, because its verdict is about the item folder.
func (s *script) setCommit(request *CommandRequest, builtin, at string, given bool) error {
	switch {
	case !given && len(s.fetched) > 0:
		return fmt.Errorf("this run fetched a pull request, and a %s call with no at tests the item folder, not the pull request. Pass at = <the result of pr_fetch>.head to test the pull request, or at = \"\" to use the item folder on purpose", builtin)
	case at == "":
		return nil
	case builtin != builtinCommand && len(request.Run) > 0 && request.Host != "":
		return fmt.Errorf("%s keyword at cannot be used together with run and host: the program of a gate on a host gets no checkout of the pull request. Use gate with at and no run, which tests the pull request with the gate of the project. If the call sets host, you can remove host instead", builtin)
	case s.e.deps.GateAt == nil:
		return fmt.Errorf("%s keyword at: this build of beehest has no gate for the head of a fetched pull request. Use a build that has one", builtin)
	}

	request.At = at

	return s.checkCommit(builtin, at)
}

// checkCommit refuses a commit that this run did not judge. A gate takes only the head of a pr_fetch (see checkFetched), and a command also takes the head
// of a gate that this run recorded, so it can test the code that the gate tested.
func (s *script) checkCommit(builtin, at string) error {
	if builtin != builtinCommand {
		return s.checkFetched(builtin, at)
	}

	for _, gate := range s.gates {
		if gate.Head == at {
			return nil
		}
	}

	if slices.Contains(s.fetched, at) {
		return nil
	}

	return fmt.Errorf("%s keyword at names the commit %s, which no gate and no pr_fetch of this run returned. Pass the head of one of them, such as at = tested.head for tested = gate()", builtin, at)
}

// confine sets the environment and the sandbox of the request from the arguments of the call.
func (s *script) confine(request *CommandRequest, c commandRaw) (err error) {
	if request.Env, err = s.environment(*request, c.own); err != nil {
		return err
	}

	request.Sandbox, err = sandboxOf(c.sandbox, *request)

	return err
}

// sandboxOf reads the sandbox keyword of a command call. A call that leaves it out, or gives None, runs with no sandbox: the project default of the sandbox
// is for agent steps. A sandbox value cannot go with a host, stdin or a process cap.
func sandboxOf(value starlark.Value, request CommandRequest) (*model.Sandbox, error) {
	choice, err := readSandbox(value)
	if err != nil || choice.box == nil {
		return nil, err
	}

	return choice.box, workflow.SandboxWith(request.Host, request.Stdin, request.MaxNewProcesses)
}

// limitsOf reads the two settings that limit a call: the cap of its processes and the slot class of its host job. Each one refuses the other host rule on its own.
func limitsOf(c commandRaw) (processes int, class string, err error) {
	if processes, err = workflow.ProcessCap(c.processes, c.host); err != nil {
		return 0, "", err
	}

	class, err = workflow.SlotClass(c.slots, c.host)

	return processes, class, err
}

// request makes the request of a call from its program, host and timeout. The caller adds stdin and the environment.
func (s *script) request(run starlark.Value, host, timeout string) (CommandRequest, error) {
	request := CommandRequest{Project: s.in.Project, Item: s.in.Item, Host: host, TreeStart: s.treeStart, TreeBase: s.in.Base}

	var err error
	if request.BuildHost, err = s.buildCluster(); err != nil {
		return request, err
	}

	if request.Run, err = workflow.Words("run", run); err != nil {
		return request, err
	}

	request.Timeout, err = workflow.Duration("timeout", timeout)

	return request, err
}

// environment returns the whole environment of the program: the allowed names of the caller, then the variables of the call.
// No other variable of the caller reaches the program. A call with a host gets none, because a host job takes a command line only.
func (s *script) environment(request CommandRequest, own starlark.Value) ([]string, error) {
	pairs, err := workflow.EnvAssignments(own)
	if err != nil {
		return nil, err
	}

	if request.Host == "" {
		return append(agent.LoginEnv(s.e.env, agent.Profile{}, ""), pairs...), nil
	}

	if request.Stdin != "" || len(pairs) > 0 {
		return nil, errors.New("stdin and env cannot be used together with host. A host job takes a command line only. Remove them or host")
	}

	return nil, nil
}

// command runs a program. A code in stop_on_rc ends the item: the step records it, so a replay stops at the same call.
func (s *script) command(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	plan, err := s.commandCall(b, args, kwargs)
	if err != nil {
		return nil, err
	}

	s.defaultSlot(&plan)

	if plan.request.SlotClass != "" {
		return s.slotCommand(plan)
	}

	if plan.tries.policy.Retries > 0 {
		return s.retriedCommand(plan)
	}

	return s.durable(builtinCommand, plan.label, func(ctx context.Context, name string) (stepResult, error) {
		return s.runCommand(ctx, name, plan, 1)
	})
}

// retriedCommand runs a command call with retries. Each try is a recorded step `<call>/try<n>`, with a recorded wait before the next try,
// and the step of the call records the result or the error of the try that ended the call.
func (s *script) retriedCommand(plan commandPlan) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	final, err := s.tryAll(s.nextName(builtinCommand, plan.label), plan)

	return s.durable(builtinCommand, plan.label, func(context.Context, string) (stepResult, error) { return final, err })
}

// tryAll runs the tries of the call until one ends it, and returns the record or the error of that try. A crash during try n resumes at try n,
// because the tries before it are recorded steps.
func (s *script) tryAll(call string, plan commandPlan) (stepResult, error) {
	for n := 1; ; n++ {
		done, err := runStep(s.e, s.ctx, call+tryMark+strconv.Itoa(n), func(ctx context.Context) (stepResult, error) {
			return s.tryOnHost(ctx, call, plan, n)
		})
		if err != nil || !done.Again {
			return done, err
		}

		if _, err := s.e.sleep(s.ctx, retryWait(plan.tries.policy, n)); err != nil {
			return stepResult{}, err
		}
	}
}

// askedEvent and the name of a try is the event of the run that says the try passed the question for the default class.
const askedEvent = "beehest.asked:"

// tryOnHost runs try n of a call with retries. The try takes no slot, so it first asks whether the host takes the default class. A refusal ends the call, because no later try can cure it.
func (s *script) tryOnHost(ctx context.Context, call string, plan commandPlan, n int) (stepResult, error) {
	err, unknown := s.askTry(ctx, call+tryMark+strconv.Itoa(n), plan.request)
	if unknown != nil {
		return stepResult{}, fmt.Errorf("command %q could not run: %w", plan.label, unknown)
	}

	switch {
	case err == nil:
		return s.runCommand(ctx, call, plan, n)
	case plan.tries.returned(ctx, plan.tries.policy.Retries+1, err, s.e.retryable):
		return stepResult{Outputs: s.e.failedOutputs(err, n), At: plan.request.At}, nil
	default:
		return stepResult{}, fmt.Errorf("command %q could not run: %w", plan.label, err)
	}
}

// askTry asks for the default class once for a try, before its job can start. A try that passed the question has a job or is about to have one, so after
// a restart it goes to that job and asks nothing, also when the config changed. unknown says that the store did not answer, which is no refusal.
func (s *script) askTry(ctx context.Context, try string, request CommandRequest) (refusal, unknown error) {
	if !s.inDefaultClass(request) {
		return nil, nil
	}

	if started, err := s.tryStarted(try); started || err != nil {
		return nil, err
	}

	if _, refusal := s.e.deps.Slots(request.Project, request.BuildHost, model.DefaultClass); refusal != nil {
		return refusal, nil
	}

	step, _ := ctx.(dbos.Context) //nolint:errcheck // the workflow library runs every step body with a DBOS context

	if err := dbos.SetEvent(step, askedEvent+try, true); err != nil {
		return nil, fmt.Errorf("record that the try starts: %w", err)
	}

	return nil, nil
}

// tryStarted says that the try passed the question of askTry before.
func (s *script) tryStarted(try string) (bool, error) {
	// The library answers a read of an event that does not exist with a timeout, so the read waits for no time.
	_, err := dbos.GetEvent[bool](dbos.WithoutCancel(s.e.ctx), workflowID(s.ctx), askedEvent+try, 0)

	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, context.DeadlineExceeded):
		return false, nil
	default:
		return false, fmt.Errorf("read whether the try started: %w", err)
	}
}

// inDefaultClass says whether request is a host job that names no slot class. A library build with no slots resolver has no classes.
func (s *script) inDefaultClass(request CommandRequest) bool {
	return request.Host != "" && request.SlotClass == "" && s.e.deps.Slots != nil
}

// defaultSlot gives a host job of the default class its slot class, so it waits at the cap of the host like any other job. A call with retries takes no slot: each try asks for the class (see tryOnHost).
func (s *script) defaultSlot(plan *commandPlan) {
	if plan.tries.policy.Retries == 0 && s.inDefaultClass(plan.request) {
		plan.request.SlotClass = model.DefaultClass
	}
}

// slotCommand runs a command call that names a slot class as a job on the queue of the class, then records its output as the step of the call.
// DBOS records a child run from the run, never from inside a step, so the queue wait comes first and the step records what it returned.
// A replay reads the recorded result of the child run and queues nothing again. With failure "return", a job that could not run is the recorded result.
// A call with slots has no retries, so its one try is the last.
func (s *script) slotCommand(plan commandPlan) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	out, err := s.e.queueSlotCommand(s.ctx, plan.request)
	if err != nil && !plan.tries.returned(s.ctx, 1, err, s.e.retryable) {
		return nil, fmt.Errorf("command %q could not run: %w", plan.label, err)
	}

	return s.durable("command", plan.label, func(_ context.Context, name string) (stepResult, error) {
		if err != nil {
			return stepResult{Outputs: s.e.failedOutputs(err, 1), Class: plan.request.SlotClass, At: plan.request.At}, nil
		}

		recorded := commandRecord(name, out, plan, 1)
		recorded.Class = plan.request.SlotClass

		return recorded, nil
	})
}

// runCommand runs try n of the program of the command call named call, with the job key of the step of the try. A code in stops adds the stop to the record.
// A try that a retry may cure records Again. With failure "return", an error that ends the tries is the recorded result.
func (s *script) runCommand(ctx context.Context, call string, plan commandPlan, n int) (stepResult, error) {
	out, err := s.writes().Run(ctx, plan.request)

	switch {
	case err != nil && plan.tries.returned(ctx, n, err, s.e.retryable):
		return stepResult{Outputs: s.e.failedOutputs(err, n), At: plan.request.At}, nil
	case err != nil && plan.tries.again(ctx, n, err, s.e.retryable):
		return s.again(call, err), nil
	case err != nil:
		return stepResult{}, err
	case plan.tries.retry(n, out.RC, plan.stops):
		return s.again(call, &retriedRC{rc: out.RC}), nil
	}

	return commandRecord(call, out, plan, n), nil
}

// again is the record of a try that asks for another try. The log names the reason.
func (s *script) again(call string, reason error) stepResult {
	s.e.logger.Warn("a try of a command failed; the next try starts after the wait", "item", s.in.Item, "step", call, "error", reason)

	return stepResult{Again: true}
}

// commandRecord is the record of a command step: the output, the commit that the plan names, and the stop when the exit code is one of the stops of the plan.
func commandRecord(name string, out CommandOutput, plan commandPlan, attempts int) stepResult {
	recorded := stepResult{Outputs: commandOutputs(out, attempts), At: plan.request.At}
	if slices.Contains(plan.stops, out.RC) {
		recorded.Stopped = &Stopped{Step: name, RC: out.RC, Output: out.Stdout}
	}

	return recorded
}

// errStopped unwinds the run when a command stops the item. It is not a failure: runStar turns it into a result.
var errStopped = errors.New("a command stopped the item")

// gateArgs is the arguments of a gate call.
type gateArgs struct {
	run                                           starlark.Value
	host, timeout, head, base, pinBase, at, label string
}

// unpackGate reads the arguments of a gate call and refuses a host that is no build host.
func unpackGate(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (gateArgs, error) {
	var in gateArgs

	if err := unpack(b, args, kwargs, map[string]any{
		runKeyword: &in.run, hostKeyword: &in.host, timeoutKeyword: &in.timeout, headKeyword: &in.head, baseKeyword: &in.base, pinBaseKeyword: &in.pinBase, atKeyword: &in.at, nameKeyword: &in.label,
	}); err != nil {
		return in, err
	}

	if err := workflow.HostWord(in.host); err != nil {
		return in, fmt.Errorf("%s: %w", kindGate, err)
	}

	return in, nil
}

// gateCall reads a gate call: the request, the head and the label.
func (s *script) gateCall(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (request CommandRequest, head, label string, err error) {
	in, err := unpackGate(b, args, kwargs)
	if err != nil {
		return request, "", in.label, err
	}

	named := in.host != ""
	pinned := s.pinCall(&in.host)
	request, err = s.request(in.run, in.host, in.timeout)
	request.Base, request.PinBase = in.base, in.pinBase

	if err == nil {
		if ruleErr := workflow.GateProgramOnly(len(request.Run) > 0, in.timeout != "", named); ruleErr != nil {
			return request, "", in.label, ruleErr
		}

		head, err = s.gateHead(&request, in.head, in.at, gave(kwargs, atKeyword))
	}

	return request, head, in.label, s.pinRefusal(pinned, err)
}

// gateHead sets the commit of a gate call and returns the head that the call runs for: the commit in at when the call names one. A head that names another commit is refused.
func (s *script) gateHead(request *CommandRequest, head, at string, given bool) (string, error) {
	if err := s.setCommit(request, kindGate, at, given); err != nil {
		return "", err
	}

	if head != "" && at != "" && head != at {
		return "", fmt.Errorf("gate keyword head names the commit %s and at names %s. The gate tests the commit in at. Remove head", head, at)
	}

	return cmp.Or(at, head), nil
}

// gate runs the project gate when the call names no program, and the program otherwise. The gate passes when the program exits with zero.
func (s *script) gate(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	request, head, label, err := s.gateCall(b, args, kwargs)
	if err != nil {
		return nil, err
	}

	outputs, err := s.exclusiveGate(request, head, label)
	if err != nil {
		return nil, err
	}

	return s.recordGate(label, outputs)
}

// scriptKey is the key of a call for the fixture of a dry run. A real run has no fixture, so its key is empty and its records and gate jobs stay as they were.
func (s *script) scriptKey(builtin, label string) string {
	if s.e.deps.Waits == nil {
		return ""
	}

	return callKey(builtin, label)
}

// exclusiveGate runs the gate of a call as a child workflow on the exclusive queue, so no merge of the repository starts while it runs,
// and returns its outputs. The gate call records them as its own step, so a replay reads them and runs no gate again.
func (s *script) exclusiveGate(request CommandRequest, head, label string) (map[string]any, error) {
	in := ExclusiveInput{Kind: kindGate, Call: s.scriptKey(kindGate, label), Project: request.Project, Item: request.Item, Head: head, Request: request, Severity: string(s.severity)}

	ran, err := s.e.queueExclusive(s.ctx, in)
	s.noteGateHost(ran)

	if err != nil {
		return nil, fmt.Errorf("gate %q could not run: %w%s", label, err, folderAdvice(err, workflowID(s.ctx), in.Item, in.Project))
	}

	// A lost job with no proof at the limit asks the owner here, in the item run, under the name of the gate call that comes next.
	outputs, err := s.lostOutputs(in, s.nextName(kindGate, label), ran)
	if err != nil {
		return nil, fmt.Errorf("gate %q lost its job: %w", label, err)
	}

	return outputs, nil
}

// programGateOutputs runs the program that a gate call names, with the exit code as the verdict. It has no key: no pass of it stands in for a later gate.
// It records the head and the tree of the worktree of the item that the program ran on, and never the head keyword of the call.
func (e *Engine) programGateOutputs(ctx context.Context, request CommandRequest, slot model.Slot) (map[string]any, error) {
	request.Gate = true
	request.SlotClass, request.SlotCount = slot.Class, slot.Count

	state, out, err := e.programOnTree(ctx, request)
	if err != nil {
		return nil, err
	}

	status := passStatus
	if out.RC != 0 {
		status = failStatus
	}

	return e.judgedOutputs(out.RC == 0, state.Head, state.Tree, strings.Join(request.Run, " "), out.Stdout, out.Printed, []GateStep{{Name: gatepkg.StepCommand, Status: status}}, e.requiredSteps(request.Project)), nil
}

// programOnTree reads the worktree of the item before and after the program, as the project gate does. A worktree with changes that are not committed
// is refused before the program. A program that passes while the head or the tree changes is refused after it, and a red one keeps its result (see gate.Settle). A project with no repository has no
// worktree: the program runs, and the state it returns has no head and no tree.
func (e *Engine) programOnTree(ctx context.Context, request CommandRequest) (gatepkg.State, CommandOutput, error) {
	if !e.hasRepository(request.Project) {
		out, err := e.deps.Commands.Run(ctx, request)

		return gatepkg.State{}, out, err
	}

	dir, before, err := e.cleanTree(ctx, request)
	if err != nil {
		return gatepkg.State{}, CommandOutput{}, err
	}

	out, err := e.deps.Commands.Run(ctx, request)
	if err != nil {
		return gatepkg.State{}, out, err
	}

	return e.settleProgram(ctx, request, dir, before, out)
}

// settleProgram reads the worktree again after the program and returns the state and the output to record.
func (e *Engine) settleProgram(ctx context.Context, request CommandRequest, dir string, before gatepkg.State, out CommandOutput) (gatepkg.State, CommandOutput, error) {
	result := gatepkg.Result{Passed: out.RC == 0, Report: out.Stdout}

	_, after, err := e.stateOf(ctx, request)
	if err != nil {
		result, err = gatepkg.SettleUnread(ctx, dir, result, err)
	} else {
		result, err = gatepkg.Settle(dir, result, before, after)
	}

	out.Stdout = result.Report

	return before, out, err
}

// errOtherCommit is the error of a gate that did not test the commit that its call names in at.
var errOtherCommit = errors.New("the gate did not test the commit in at")

// tested refuses a head that a gate reports when it is not the commit that the request names.
func (r CommandRequest) tested(head string) error {
	if r.At == "" || head == r.At {
		return nil
	}

	return fmt.Errorf("%w: at is %s, and the gate reports %s. Run the gate again", errOtherCommit, r.At, head)
}

// gateOf is the gate of the request: the gate of the item folder, or the gate of the commit that the request names.
func (e *Engine) gateOf(request CommandRequest) gate { //nolint:ireturn // the gate contract of the engine
	if request.At == "" {
		return e.deps.Gate
	}

	return e.deps.GateAt(request.At)
}

// stateOf reads the folder that the gate of the request judges, and refuses one at another commit than the request names.
func (e *Engine) stateOf(ctx context.Context, request CommandRequest) (string, gatepkg.State, error) {
	dir, state, err := e.gateOf(request).State(ctx, request.Project, request.Item)
	if err == nil {
		err = request.tested(state.Head)
	}

	return dir, state, err
}

// cleanTree reads the worktree of the item and refuses one with changes that are not committed.
func (e *Engine) cleanTree(ctx context.Context, request CommandRequest) (string, gatepkg.State, error) {
	dir, state, err := e.stateOf(ctx, request)
	if err == nil {
		err = gatepkg.RequireClean(dir, state)
	}

	return dir, state, err
}

// gateStart is what the first step of a project gate records: the pass that the forge status of the head gives, or the host job that the gate submitted.
// A replay reads it and submits nothing.
// The job holds the Plan of the gate: the gate, the list, the test report, the build host and the pin check, all fixed here with the job text.
// Required is the list of the gate in that Plan. The wait and the finish read the record, and read nothing from the project.
type gateStart struct {
	Job      GateJob        `json:"job"`
	Reused   map[string]any `json:"reused,omitempty"`
	Key      GateKey        `json:"key"`
	Required []string       `json:"required,omitempty"`
}

// reuseProjectGate reads the key of the project gate and reuses a green beehest/gate status of the head on the forge. With no such status, the start has the key and no Reused.
func (e *Engine) reuseProjectGate(ctx context.Context, request CommandRequest) (gateStart, error) {
	if err := e.refuseGate(request.Project, false); err != nil {
		return gateStart{}, err
	}

	if err := e.ensureGateTree(ctx, request); err != nil {
		return gateStart{}, err
	}

	key := e.gateKey(ctx, request)

	// A candidate gate gives its steps the base commit, which a status does not record, so it reuses none.
	if request.Base == "" {
		if reused, ok := e.reusedStart(ctx, request, key); ok {
			return reused, nil
		}
	}

	return gateStart{Key: key}, nil
}

// reusedStart gives the start of a gate that reuses the green status of the head with the digest of the key. ok is false when no such status stands.
func (e *Engine) reusedStart(ctx context.Context, request CommandRequest, key GateKey) (gateStart, bool) {
	steps, ok := e.earlierPass(ctx, key, request.Project)
	if !ok {
		return gateStart{}, false
	}

	line := fmt.Sprintf("reused the green beehest/gate status of the commit %s. The gate did not run.", key.Head)
	e.logger.InfoContext(ctx, line, "item", request.Item)

	outputs := gateOutputs(true, key.Head, key.Tree, line, steps, e.requiredSteps(request.Project))
	outputs[gateKeyField] = model.GateKeyDigest(key.ID)

	return gateStart{Reused: outputs, Key: key}, true
}

// startProjectGate reuses a green beehest/gate status of the head, and submits the host job of the project gate when there is none.
func (e *Engine) startProjectGate(ctx context.Context, request CommandRequest, slot model.Slot) (gateStart, error) {
	start, err := e.reuseProjectGate(ctx, request)
	if err != nil || start.Reused != nil {
		return start, err
	}

	start.Job, err = e.gateOf(request).Submit(ctx, request.Project, request.Item, request.BuildHost, request.Base, request.PinBase, start.Key.BaseSHA, slot)
	start.Required = e.requiredOf(start.Job, request.Project)

	return start, err
}

// requiredOf is the names that a merge needs from the gate of job: the list of its plan. A job with no plan (a gate that is not the project gate of beehest)
// takes the list of the project now, once, here in the step that records it.
func (e *Engine) requiredOf(job GateJob, project string) []string {
	if job.Plan.Empty() {
		return e.requiredSteps(project)
	}

	return job.Plan.Required()
}

// finishProjectGate waits for the host job of the project gate and judges it.
// A wait that ended as lost while the run still runs gives the lost job and no outputs. A wait that a cancel stopped stays an error.
// A job that an earlier execution submitted (replayed) and that was canceled since then gives Again. A cancel of a job that this execution submitted
// came from the host, so it is an error and starts no second job.
func (e *Engine) finishProjectGate(ctx context.Context, in ExclusiveInput, start gateStart, replayed bool) (gateFinish, error) {
	request := in.Request
	if err := e.ensureGateTree(ctx, request); err != nil {
		return gateFinish{}, err
	}

	gated, err := e.awaitGate(ctx, in, start.Job)
	if errors.Is(err, host.ErrLost) && ctx.Err() == nil {
		return gateFinish{Lost: lostJobOf(in, start, e.scrub(err))}, nil
	}

	if errors.Is(err, gatepkg.ErrJobCanceled) && replayed && ctx.Err() == nil {
		return gateFinish{Again: true}, nil
	}

	if err != nil {
		return gateFinish{}, err
	}

	return gateFinish{Outputs: e.recordPass(ctx, request, gated, start)}, nil
}

// awaitGate waits for the job of the project gate of in and judges it. The programs of a gate that runs on this machine are in the process file until it ends.
func (e *Engine) awaitGate(ctx context.Context, in ExclusiveInput, job GateJob) (GateResult, error) {
	job.Call = in.Call

	tracked, forget := e.trackJobs(withPlace(ctx, in.Priority))
	defer forget()

	gated, err := e.gateOf(in.Request).Run(tracked, in.Request.Project, in.Request.Item, in.Request.BuildHost, job)
	if err == nil {
		err = in.Request.tested(gated.Head)
	}

	return gated, err
}

// recordPass gives the outputs of a judged project gate. A gate that passed on the tree of its key carries the digest of the key, and a gate with no base also posts the green status.
func (e *Engine) recordPass(ctx context.Context, request CommandRequest, gated GateResult, start gateStart) map[string]any {
	outputs := e.judgedOutputs(gated.Passed, gated.Head, gated.Tree, gateText(e.facts(request.Project)), gated.Report, gated.Printed, gated.Steps, start.Required)
	if gated.Log != "" || gated.Host != "" {
		outputs[gateHostField], outputs[gateLogField] = gated.Host, gated.Log
	}

	id := recordedKey(gated, start.Key)

	if id == "" {
		return outputs
	}

	outputs[gateKeyField] = model.GateKeyDigest(id)

	if request.Base == "" {
		e.postPassed(ctx, request.Project, gated.Head, id)
	}

	return outputs
}

// recordedKey gives the key id for a gate that passed on every step and judged the tree that its key names, and an empty text for any other gate.
func recordedKey(gated GateResult, key GateKey) string {
	if gated.Passed && everyStepIsAPass(gated.Steps) && gated.Head == key.Head && gated.Tree == key.Tree {
		return key.ID
	}

	return ""
}

// ensureGateTree makes the worktree of the item when it has none, so the project gate, which reads the folder by its path, finds it. A round item gets
// it at its tree start. A project with no repository has no worktree to make.
func (e *Engine) ensureGateTree(ctx context.Context, request CommandRequest) error {
	if !e.hasRepository(request.Project) {
		return nil
	}

	if _, err := e.deps.Trees.Ensure(ctx, request.Project, request.Item, request.TreeStart, request.TreeBase); err != nil {
		return fmt.Errorf("find the folder of item %s: %w", request.Item, err)
	}

	return nil
}

// gateKey reads the key of the project gate. A key that cannot be read is an empty key: the gate then runs and reports the same problem.
func (e *Engine) gateKey(ctx context.Context, request CommandRequest) GateKey {
	key, err := e.gateOf(request).Key(ctx, request.Project, request.Item, request.BuildHost, request.Base, request.PinBase)
	if err != nil || request.tested(key.Head) != nil {
		return GateKey{}
	}

	return key
}

// waitArgs reads the arguments of a wait: its question, its label, its deadline, the people it asks, its quorum and its choices.
// No timeout is a deadline of zero. A call that names no people has a quorum of one.
func waitArgs(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (waitPlan, error) {
	plan := waitPlan{question: "The workflow waits for your answer."}

	var kw waitKeywords

	if err := unpack(b, args, kwargs, map[string]any{
		"question": &plan.question, "timeout": &kw.timeout, nameKeyword: &plan.label, "to": &kw.to, "quorum": &kw.quorum, "choices": &kw.choices, "remind": &kw.remind, "schema": &kw.schema, "holds": &plan.holds, "via": &kw.via,
	}); err != nil {
		return waitPlan{}, err
	}

	if err := errors.Join(plan.ask(kw, gave(kwargs, "quorum")), plan.limit(kw, gave(kwargs, "timeout")), plan.reminders(kw, gave(kwargs, "timeout")), plan.forgeItem(kw.via, gave(kwargs, "via"))); err != nil {
		return waitPlan{}, fmt.Errorf("wait: %w", err)
	}

	if plan.holds != "" && !plan.addressed() {
		return waitPlan{}, errors.New("wait: holds needs `to`, `choices` or `schema`: the item goes on hold when the wait can take an answer, and a plain wait takes any text. Add choices = [...] to the call, or leave holds out")
	}

	return plan, nil
}

// holdWhileOpen puts the item that the wait holds on hold, once the wait is open and takes an answer. A wait that holds no item does nothing.
// The write is a step, so a replay reads it back and sets the status once.
func (s *script) holdWhileOpen(plan waitPlan) error {
	if plan.holds == "" {
		return nil
	}

	status := trackerstore.StatusHold

	_, err := s.write("item_status", plan.label+"-hold", func(ctx context.Context) (map[string]any, error) {
		return statusOutputs(plan.holds, string(status)), s.writes().SetStatus(ctx, s.in.Project, plan.holds, status)
	})

	return err
}

// reminders reads the shares of the window at which a wait reminds its people. A wait that sets none sends none.
func (p *waitPlan) reminders(kw waitKeywords, timeoutGiven bool) error {
	if kw.remind == nil {
		return nil
	}

	var err error
	if p.remind, err = workflow.Remind(kw.remind); err != nil {
		return err
	}

	return workflow.CheckRemind(timeoutGiven, len(p.asked.From) > 0)
}

// forgeItem keeps the number that the call gave for via, and checks it. A call without the keyword names no item.
func (p *waitPlan) forgeItem(via int, viaGiven bool) error {
	if !viaGiven {
		return nil
	}

	p.via = via

	return workflow.CheckViaNumber(via)
}

// limit reads the deadline of a wait. A timeout that the call gives is a deadline above zero, even as an empty text. A call without the keyword has no deadline.
func (p *waitPlan) limit(kw waitKeywords, timeoutGiven bool) error {
	if !timeoutGiven {
		return nil
	}

	var err error
	p.deadline, err = workflow.Deadline("timeout", kw.timeout)

	return err
}

// waitKeywords are the keywords of a wait as the call gave them. A keyword that the call leaves out holds its zero value.
type waitKeywords struct {
	timeout string
	to      starlark.Value
	choices starlark.Value
	remind  starlark.Value
	schema  starlark.Value
	quorum  int
	via     int
}

// gave reports whether the call sets a keyword, whatever its value.
func gave(kwargs []starlark.Tuple, keyword string) bool {
	return slices.ContainsFunc(kwargs, func(pair starlark.Tuple) bool { return pair[0] == starlark.String(keyword) })
}

// ask reads the people, the choices and the quorum of a wait with the rules of the check.
func (p *waitPlan) ask(kw waitKeywords, quorumGiven bool) error {
	var err error

	if p.asked.From, err = workflow.OptionalNames("to", kw.to); err != nil {
		return err
	}

	if p.asked.Choices, err = workflow.OptionalNames("choices", kw.choices); err != nil {
		return err
	}

	if err = p.answerSchema(kw.schema); err != nil {
		return err
	}

	return p.needs(kw.quorum, quorumGiven)
}

// answerSchema reads the schema keyword of a wait: the schema that an answer must fit. A wait that sets none checks no answer.
func (p *waitPlan) answerSchema(v starlark.Value) error {
	text, err := workflow.WaitSchema(v)
	p.asked.Schema = text

	return err
}

// needs reads the quorum of a wait. A wait that names people and sets no quorum needs one answer.
func (p *waitPlan) needs(quorum int, given bool) error {
	if given {
		if _, err := workflow.Quorum(starlark.MakeInt(quorum)); err != nil {
			return err
		}
	}

	if err := workflow.CheckQuorum(quorum, p.asked.From); err != nil {
		return err
	}

	p.asked.Quorum = quorum
	if len(p.asked.From) > 0 {
		p.asked.Quorum = max(quorum, 1)
	}

	return nil
}

// wait asks the owner a question and returns the answer. The wait is durable and holds no queue slot.
// A wait that names people or choices counts their answers; any other wait takes the first plain answer.
func (s *script) wait(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	plan, err := waitArgs(b, args, kwargs)
	if err != nil {
		return nil, err
	}

	got, err := s.hearAnswer(plan)
	if err != nil {
		return nil, err
	}

	return s.durableWith("wait", plan.label, waitZeros(), func(context.Context, string) (stepResult, error) {
		return stepResult{Outputs: answerOutputs(got.answer, got.answers, got.verified, got.timedOut)}, nil
	})
}

// hearAnswer takes the answer of a wait. A build with Waits asks it, after the record of the deadline, and asks no one; any other build listens for the owner.
// A wait that names people or a forge item takes the route that the patch of the run allows.
func (s *script) hearAnswer(plan waitPlan) (heard, error) {
	if s.e.deps.Waits == nil {
		return s.hearPeople(plan)
	}

	end, err := s.endOf(plan.deadline)
	if err == nil {
		err = s.holdWhileOpen(plan)
	}

	answer, askErr := s.e.deps.Waits.Wait(plan.label, plan.deadline > 0)

	switch {
	case askErr != nil:
	case answer.timedOut:
		s.reached(end)
	default:
		askErr = plan.asked.refusesText(answer.answer)
	}

	return answer, errors.Join(err, askErr)
}

// refuseEnv returns an error for a variable that a file cannot read: one of the engine, or a secret by its name or its value.
func (e *Engine) refuseEnv(name string) error {
	switch {
	case workflow.AgentSocketRead(name) != nil:
		return workflow.AgentSocketRead(name)
	case workflow.ReservedEnvName(name):
		return fmt.Errorf("env cannot read `%s`. %s", name, workflow.ReservedEnvAdvice())
	case workflow.SecretEnv(name, e.env[name]):
		return fmt.Errorf("env cannot read `%s`, because the variable is a secret. Pass secrets to the runner, not to the workflow", name)
	}

	return nil
}

// variable returns the redacted value of a variable of the engine. A name that is not set is an error that names it.
func (e *Engine) variable(name string) (string, error) {
	raw, set := e.env[name]
	if !set {
		return "", fmt.Errorf("the environment variable %s is not set. Set it for the engine, or remove env(%q) from the file", name, name)
	}

	return e.redact(raw), nil
}

// variableOr returns the variable, or the default text of the call when the variable is not set. A call with no default gets the error of variable.
func (e *Engine) variableOr(name string, fallback starlark.Value) (string, error) {
	if text, given := starlark.AsString(fallback); given {
		if _, set := e.env[name]; !set {
			return text, nil
		}
	}

	return e.variable(name)
}

// now reads the clock of the run in a step and returns it as RFC 3339 text in UTC. DBOS records the text, so a replay returns the first reading.
func (s *script) now(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	if err := unpack(b, args, kwargs, map[string]any{}); err != nil {
		return nil, err
	}

	value, err := countedStep(s, "now", "", func(context.Context) (string, error) {
		return s.reading().UTC().Format(time.RFC3339), nil
	})

	return starlark.String(value), err
}

// env reads a variable of the engine in a step, so a replay sees the value of the first run. It refuses the names of secrets and of the engine.
func (s *script) env(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	var name string

	var fallback starlark.Value

	if err := unpack(b, args, kwargs, map[string]any{nameKeyword: &name, "default": &fallback}); err != nil {
		return nil, err
	}

	if err := s.e.refuseEnv(name); err != nil {
		return nil, err
	}

	value, err := countedStep(s, "env", name, func(context.Context) (string, error) { return s.e.variableOr(name, fallback) })
	if err != nil {
		return nil, err
	}

	return starlark.String(value), nil
}
