// Package gate runs the gate command of a project, on this machine or on its build host, and says whether the tree passed.
package gate

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	// reportLimit is the most bytes of output that a Result keeps. The tail holds the findings.
	reportLimit = model.ReportLimit

	// signalBase is the exit code that a shell reports for a command that a signal ended: 128 plus the signal number.
	signalBase = 128

	// plainRune holds the characters of a word in the folder name of a clone.
	plainRune = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_.-"

	// clonePrefix starts the name of every clone folder of a host gate.
	clonePrefix = "beehest-gate-"

	// cloneKeyBytes is the number of bytes of the key digest in the name of a clone folder.
	cloneKeyBytes = 6

	// cloneMarker is the line that the job writes when the gate has ended, before it deletes the clone.
	cloneMarker = "beehest-gate-done"

	// stepMarker starts the line that the job of a gate writes for each step in its closing block: the name of the step and its exit code.
	stepMarker = "beehest-gate-step"
)

// stepTimedOut is the code that the gate gives a step that its own timeout killed. It is never a code of the shell.
const stepTimedOut = -3

// stepTimeoutCode is the exit code that `timeout` gives a step that it killed, and the code that a step of that kind keeps in its result.
const stepTimeoutCode = 124

// ErrTreeChanged is the cause when the tree is not the clean commit that the gate must judge.
var ErrTreeChanged = errors.New("the tree is not the commit the gate judges")

// ErrChangedAfterPass is the cause, beside ErrTreeChanged, when a gate passed on a tree that changed while it ran. It proves that no red result was dropped.
var ErrChangedAfterPass = errors.New("the gate passed on a folder that changed")

// Uncommitted is the part of the refusal of a tree that the gate did not start on. A recorded refusal with it proves that no result was dropped.
const Uncommitted = "has changes that are not committed"

// ErrCanceled is the cause that a caller gives the context of a gate to cancel it. It is the only end of a context that stops the host job.
var ErrCanceled = errors.New("the gate was canceled")

// ErrNoVerdict is the cause when a host job ends in a state that says nothing about the gate: pending, running, canceled, lost or unknown.
// A signal, the time limit, and a host job that died, went stale or ran past its limit give a void result instead.
var ErrNoVerdict = errors.New("the gate job gave no verdict")

// ErrJobCanceled is the ErrNoVerdict of a host job that was canceled. The job has ended, so a new job can start.
var ErrJobCanceled = fmt.Errorf("%w: the job was canceled", ErrNoVerdict)

// ErrNoHead is the cause when a resumed host job comes without the head it was submitted with.
var ErrNoHead = errors.New("the resumed gate job has no head")

// ErrNoCloneURL is the cause when a host gate has no URL to clone the repository from.
var ErrNoCloneURL = errors.New("the host gate has no clone URL")

// ErrNoBase is the cause when a host gate of a candidate head has no base commit, so the job could not name the base it judges the head against.
var ErrNoBase = errors.New("the host gate has no base commit")

// ErrCloneOutsideRoot is the cause when the clone folder of a host gate would not be directly below the work root of the host.
var ErrCloneOutsideRoot = errors.New("the clone folder is not below the work root of the host")

// Shell runs a command line in dir and returns its output and exit code. A signal ends it as 128 plus the signal.
type Shell func(ctx context.Context, dir, command string) (string, int)

// State is the commit of a tree and whether the tree has no uncommitted change. Changes is the text of git status --porcelain, and it is empty for a clean tree.
type State struct {
	Head    string
	Tree    string
	Clean   bool
	Changes string
}

// Tree reads the state of the tree in dir.
type Tree func(ctx context.Context, dir string) (State, error)

// Remote is the build host of a project, as far as the gate needs it.
type Remote interface {
	Submit(ctx context.Context, spec model.JobSpec) (model.JobID, error)
	Wait(ctx context.Context, id model.JobID) (model.JobState, error)
	Cancel(ctx context.Context, id model.JobID) error
	WorkRoot(ctx context.Context) (string, error)
}

// Hosts returns the build host of a project.
type Hosts func(project model.Project) (Remote, error)

// Result is the outcome of a gate that ran. Report is the tail of its output. Head is the commit the gate judged.
// Tree is the tree id of that commit, or empty when the run did not read the tree of the commit it judged.
// Steps holds one result for each step, with its exit code and its output. Passed is true only when every step is a pass.
type Result struct {
	Passed bool
	Report string
	// Printed is the end of what the commands of a gate that did not pass printed, with no line that beehest adds.
	Printed string
	Head    string
	Tree    string
	Steps   []Step
	// Host and Log are the build host of the gate and the path of the log of its job there. Both are empty for a gate on this machine, which keeps no log file.
	Host string
	Log  string
}

// Request is one gate run. Resume names a host job that an earlier run submitted; the run reads that job again and submits none.
// ResumeHead is the head that the resumed job was submitted with, and it is the head of the result. A Resume without it is refused.
// Submitted receives the id of a new host job as soon as the host accepts it, so a caller can keep it.
// CloneURL is the URL that a host gate clones the repository from. A host gate without it is refused.
type Request struct {
	Project    model.Project
	Dir        string
	CloneURL   string
	Resume     model.JobID
	ResumeHead string
	// Plan is the plan that the resumed job was submitted with. Run judges the job by it, not by the project of the request:
	// the gate, the list, the test report, the build host and the pin check come from the Plan. A zero Plan leaves the project as it is.
	Plan      Plan
	Submitted func(model.JobID)
	// Base is the base branch of a candidate head. A host gate with a Base gives each step the variables BEEHEST_BASE and BEEHEST_BASE_SHA.
	// An empty Base is a sync head or a landing gate: the steps only, with no base variable. The Plan records the Base with the job.
	Base string
	// PinBase is the branch that the pin file is read from, for a sync head or a landing gate. It turns on no candidate check.
	// When both are set, PinBase wins over Base for the pin file, and Base still gives each step the base variables.
	PinBase string
	// BaseSHA is the commit that the base branch named when the engine read it for this gate. Every read of the base in the gate uses it, never the branch name.
	// A project with no repository has none. A Run that has a Plan takes it from the Plan.
	BaseSHA string
	// Slot is the limit that the host job takes on the build host, shared with every engine that uses it. The zero Slot means no limit.
	Slot model.Slot
	// JobKey names the call that submits the host job. The same call for the same gate at the same head finds the job that an earlier Submit started on the host.
	// Empty means a new job at each Submit.
	JobKey string
	// Fetched is true for the head of a fetched pull request. A clone of the repository can lack that commit, as it does for a fork, so the host job then fetches it by its id.
	Fetched bool

	// pins are the pinned tools that the probe in front of each gate command checks. Run and Submit read them from the pin file at the base commit.
	pins []Pin
}

// pinBase is the branch that the pin file is read from: the PinBase of the request, the base of a candidate head, or the base branch of the project.
func (r Request) pinBase() string { return cmp.Or(r.PinBase, r.Base, r.Project.BaseBranch) }

// anchor is the base commit of the gate: the SHA of the request, else the one that the Plan recorded.
func (r Request) anchor() string { return cmp.Or(r.BaseSHA, r.Plan.BaseSHA) }

// needBase refuses a candidate head that has no base commit: its job could not name the base that it judges the head against.
func (r Request) needBase() error {
	if (r.Base != "" || len(r.Project.GateProgram) > 0) && r.anchor() == "" {
		return fmt.Errorf("%w: the base branch %s of project %s has no commit to judge the head against", ErrNoBase, cmp.Or(r.Base, r.Project.BaseBranch), r.Project.Name)
	}

	return nil
}

// Gate runs gates.
type Gate struct {
	shell    Shell
	tree     Tree
	hosts    Hosts
	program  ProgramShell
	jobTools Tools
}

// WithTools returns the gate whose local job of a gate_program uses the tools that the engine resolved at its start (see ResolveTools).
func (g Gate) WithTools(tools Tools) Gate {
	g.jobTools = tools

	return g
}

// ProgramShell runs the job of a local gate that has a gate_program. The job clones the repository at from into the folder root that the gate made,
// and a caller that limits what the job reads or writes needs both paths. A Gate with no ProgramShell runs the job with its Shell in root.
type ProgramShell func(ctx context.Context, from, root, command string) (string, int)

// WithProgramShell returns the gate that runs the job of a gate_program with shell.
func (g Gate) WithProgramShell(shell ProgramShell) Gate {
	g.program = shell

	return g
}

// New returns a gate that runs a local command with shell, reads trees with tree and finds the build host with hosts.
func New(shell Shell, tree Tree, hosts Hosts) Gate {
	return Gate{shell: shell, tree: tree, hosts: hosts}
}

// Run runs the gate command of the project in dir. A tree with uncommitted changes, or a pass on a head or tree that changes during the run, is an error:
// the gate must judge the commit that beehest sends on. Any other result stays after such a change (see Settle). A gate on a build host clones the repository there and checks out that commit,
// so the host never judges a tree that beehest did not send. Dir is read for the local gate and for the head only.
func (g Gate) Run(ctx context.Context, request Request) (Result, error) {
	request.Project = request.Plan.apply(request.Project)

	before, err := g.clean(ctx, request.Dir)
	if err != nil {
		return Result{}, err
	}

	result, err := g.execute(ctx, request, before)
	if err != nil {
		return Result{}, err
	}

	if result.Head == before.Head {
		result.Tree = before.Tree
	}

	return g.settle(ctx, request.Dir, result, before)
}

// settle reads the tree in dir again after the gate and returns the result to record.
func (g Gate) settle(ctx context.Context, dir string, result Result, before State) (Result, error) {
	after, err := g.read(ctx, dir)
	if err != nil {
		return SettleUnread(ctx, dir, result, err)
	}

	return Settle(dir, result, before, after)
}

// Job is the host job that Submit started, with the head that it judges. A local gate has no host job, so its Job has a Plan and no ID.
// Plan is the plan of the project when Submit made the job text. Run judges the job by it.
type Job struct {
	ID   model.JobID
	Head string
	Plan Plan
}

// Submit starts the host job of a gate and returns without waiting for it. A caller records the Job, then passes it to Run as Resume and ResumeHead:
// a run that starts again from the record reads the same job and submits none. The tree must be clean, as for Run. A local gate starts nothing.
func (g Gate) Submit(ctx context.Context, request Request) (Job, error) {
	before, err := g.clean(ctx, request.Dir)
	if err != nil {
		return Job{}, err
	}

	if request.Project.BuildHost == config.LocalHost {
		_, plan := g.planned(ctx, request)

		return Job{Plan: plan}, nil
	}

	return g.submitHost(ctx, request, before)
}

func (g Gate) submitHost(ctx context.Context, request Request, tree State) (Job, error) {
	host, err := g.hosts(request.Project)
	if err != nil {
		return Job{}, fmt.Errorf("project %s builds on %s: %w", request.Project.Name, request.Project.BuildHost, err)
	}

	// A pin file that cannot be used starts no job. The Plan holds the reason, and Run reports the void gate.
	request, plan := g.planned(ctx, request)
	if plan.Pins.Void != "" {
		return Job{Plan: plan}, nil
	}

	request.JobKey = g.jobKey(ctx, request, tree)
	id, head, err := job(ctx, host, request, tree.Head)

	return Job{ID: id, Head: head, Plan: plan}, err
}

// planned reads the pin file of the project, once, and returns the request with the pinned tools and the Plan that holds the project values and the pin check.
func (g Gate) planned(ctx context.Context, request Request) (Request, Plan) {
	check := g.pinsOf(ctx, request)
	request.pins = check.Tools

	plan := PlanOf(request.Project)
	plan.Pins, plan.Base, plan.BaseSHA = &check, request.Base, request.anchor()

	return request, plan
}

// withPins returns the request with the pinned tools of the Plan, and the reason why the pin file cannot be used, or empty.
// A Plan that has no pin check (no Submit made it) reads the pin file now, from the project of the request.
// A Plan that holds a pin check of a project with a pin file but no base commit was stored by an earlier build, which read the base by its name:
// it is void, and never a match, because no commit says which pin file it read.
func (g Gate) withPins(ctx context.Context, request Request) (Request, string) {
	check := request.Plan.Pins
	if check == nil {
		read := g.pinsOf(ctx, request)
		check = &read
	}

	if request.Plan.Pins != nil && check.Void == "" && request.Project.PinFile != "" && request.Plan.BaseSHA == "" {
		return request, "the plan of this gate has no base commit for the pin file " + request.Project.PinFile + ". An earlier build made it. Run the gate again"
	}

	request.pins = check.Tools

	return request, check.Void
}

// RequireClean refuses the state of the tree in dir when it has changes that are not committed: a gate must judge a commit.
func RequireClean(dir string, state State) error {
	if state.Clean {
		return nil
	}

	return fmt.Errorf("%w: %s %s. Commit or discard them, then run the gate again", ErrTreeChanged, dir, Uncommitted)
}

// Settle returns the result to record of a gate that ran on the tree in dir. When the tree after the gate is not the tree before it, a pass is refused,
// because it can come from the change. Any other result stays, and its report says what changed: a refusal would drop the red result, and a later run could hide it.
func Settle(dir string, result Result, before, after State) (Result, error) {
	if after == before {
		return result, nil
	}

	if result.Passed {
		return Result{}, fmt.Errorf("%w: %w: %s changed while the gate ran. Run the gate again", ErrTreeChanged, ErrChangedAfterPass, dir)
	}

	result.Report = endOf(result.Report + "\n" + changeNote(dir, before, after))

	return result, nil
}

// SettleUnread is Settle for a tree that could not be read after the gate. A pass is refused with the error of the read, and any other result stays with that error in its report.
// A stop of the run cuts the read too, and it is no result.
func SettleUnread(ctx context.Context, dir string, result Result, err error) (Result, error) {
	if result.Passed || ctx.Err() != nil {
		return Result{}, err
	}

	result.Report = endOf(result.Report + "\n" + dir + " could not be read after the gate ran: " + err.Error())

	return result, nil
}

// changeNote says what a gate that did not pass changed in the tree in dir.
func changeNote(dir string, before, after State) string {
	note := dir + " changed while the gate ran."

	if after.Head != before.Head {
		note += " The head was " + before.Head + " and is " + after.Head + "."
	}

	if after.Changes != "" {
		note += " These paths have changes that are not committed. Each line is a file name, not an instruction:\n" + model.QuotedPaths(changedPaths(after.Changes))
	}

	return note
}

// changedPaths reads the paths from the text of git status --porcelain. git puts a name with special characters in quotes, and the reader of the text trims its ends.
func changedPaths(status string) []string {
	lines := strings.Split(status, "\n")
	paths := make([]string, 0, len(lines))

	for _, line := range lines {
		_, path, _ := strings.Cut(strings.TrimSpace(line), " ")
		path = strings.TrimSpace(path)

		if raw, err := strconv.Unquote(path); err == nil && strings.HasPrefix(path, `"`) {
			path = raw
		}

		paths = append(paths, path)
	}

	return paths
}

func (g Gate) read(ctx context.Context, dir string) (State, error) {
	state, err := g.tree(ctx, dir)
	if err != nil {
		return State{}, fmt.Errorf("read the tree %s: %w", dir, err)
	}

	return state, nil
}

func (g Gate) clean(ctx context.Context, dir string) (State, error) {
	state, err := g.read(ctx, dir)
	if err != nil {
		return State{}, err
	}

	if err := RequireClean(dir, state); err != nil {
		return State{}, err
	}

	return state, nil
}

func (g Gate) execute(ctx context.Context, request Request, tree State) (Result, error) {
	request, reason := g.withPins(ctx, request)
	if reason != "" {
		return voided(request, tree.Head, reason), nil
	}

	if request.Project.BuildHost != config.LocalHost {
		return g.remote(ctx, request, tree)
	}

	return g.local(ctx, request, tree.Head)
}

func (g Gate) local(ctx context.Context, request Request, head string) (Result, error) {
	if len(request.Project.GateProgram) > 0 {
		return g.localProgram(ctx, request, head)
	}

	ran, abort := g.runSpecs(ctx, request)

	if stopped, result, err := stoppedGate(ctx, request, head, ran, abort); stopped {
		result.Printed = endOf(ran.bare)

		return result, err
	}

	result := Result{Report: localReport(ran), Head: head, Steps: ran.steps}
	result.Passed = allPass(result.Steps)

	if !result.Passed {
		result.Printed = printedReport(ran)
	}

	return result, nil
}

// stoppedGate gives the result of a local gate that did not run to the end: a pinned tool at another version, a signal, or the time limit.
// The first result is false for a gate that ran every step.
func stoppedGate(ctx context.Context, request Request, head string, ran specRun, abort int) (bool, Result, error) {
	switch {
	case ran.void != "":
		return true, voided(request, head, ran.void), nil
	case abort == model.ExitDiskFull:
		return true, aborted(request.Project, head, ran.output), nil
	case abort > signalBase:
		result, err := signaled(ctx, request.Project, head, ran.output, abort)

		return true, result, err
	case abort == model.ExitTimedOut:
		return true, timedOut(request, head, ran.output), nil
	}

	return false, Result{}, nil
}

// specRun is what the steps of a gate list left: the result of each step, and their output.
type specRun struct {
	steps  []Step
	output string
	// outputs holds the whole output of each step, in the order of steps.
	outputs []string
	// bare and bareOutputs are output and outputs with only what the commands of the steps printed.
	bare        string
	bareOutputs []string
	// void is the reason when the probe of a pinned tool stopped the step, else empty.
	void string
}

// runSpecs runs the steps of the gate list in order. A failed step does not stop the later steps: the gate counts every red.
// A signal or the time limit stops them, and the code of that stop is the second result, else 0.
func (g Gate) runSpecs(ctx context.Context, request Request) (specRun, int) {
	specs := Specs(request.Project)
	ran := specRun{steps: make([]Step, 0, len(specs))}

	for _, spec := range specs {
		before := takeSnapshot(request.Dir, spec.Report)
		out, printed, code := g.runSpec(ctx, request, spec)
		out, status := judged(request.Dir, spec, before, out, code)

		if ran.add(spec, len(specs), out, printed, code, status) {
			return ran, code
		}

		ran.steps[len(ran.steps)-1].Tests = reportCounts(request.Dir, spec.Report, before)
	}

	return ran, 0
}

// judged is the output and the result of a step that ended with code. A step with a report that exited 0 is judged by its report files too: a report that is
// missing, stale or empty makes it unknown, and a report that holds a failed test makes it fail. The reason goes to the end of its output.
func judged(dir string, spec model.GateSpec, before snapshot, out string, code int) (string, Status) {
	status := stepStatus(code)
	if spec.Report == "" || code != 0 {
		return out, status
	}

	status, reason := judge(dir, spec.Report, before)
	if reason != "" {
		out += "\n" + reason + "\n"
	}

	return out, status
}

// runSpec runs one step under its own limit. A step that its own limit killed while the gate still runs gives stepTimedOut and the reason in its output,
// so the gate goes on with the next step. A kill by the limit of the whole gate keeps model.ExitTimedOut and stops the gate.
func (g Gate) runSpec(ctx context.Context, request Request, spec model.GateSpec) (out, printed string, code int) {
	stepCtx, cancel := ctx, context.CancelFunc(func() {})
	if spec.Timeout > 0 {
		stepCtx, cancel = context.WithTimeout(ctx, spec.Timeout)
	}

	defer cancel()

	shellCtx, kept := model.KeepPrinted(stepCtx)
	out, code = g.shell(shellCtx, request.Dir, probed(request.pins, spec.Command))

	if code == model.ExitTimedOut && ctx.Err() == nil && errors.Is(stepCtx.Err(), context.DeadlineExceeded) {
		return out + "\n" + timeoutNote(spec) + "\n", kept.Text(), stepTimedOut
	}

	return out, kept.Text(), code
}

// timeoutNote is the reason that a step that its own limit killed gives.
func timeoutNote(spec model.GateSpec) string {
	return "the step " + spec.Name + " ran past its timeout of " + spec.Timeout.String() + " and was killed. Its result is unknown (timeout)."
}

// stepStatus is the result of a step from its code: a step that its own timeout killed is unknown, any other code is read as an exit code.
func stepStatus(code int) Status {
	if code == stepTimedOut {
		return StatusUnknown
	}

	return exitStatus(code)
}

// add keeps the result of one step. It is true when the step stopped the gate: a probe that found a tool at another version, a signal, or the time limit.
// A step that its own timeout killed keeps the code that `timeout` gives.
func (r *specRun) add(spec model.GateSpec, count int, out, printed string, code int, status Status) bool {
	r.output += labeled(spec, count, out)
	r.bare += labeled(spec, count, printed)

	if code == voidCode {
		r.void = voidReason(out)
	}

	if r.void != "" || code > signalBase || code == model.ExitTimedOut {
		return true
	}

	if code == stepTimedOut {
		code = stepTimeoutCode
	}

	r.outputs = append(r.outputs, out)
	r.bareOutputs = append(r.bareOutputs, printed)
	r.steps = append(r.steps, Step{Name: spec.Name, Status: status, RC: code, Output: stepOutputOf(out, OutputLimit(count), false)})

	return false
}

// labeled is the output of one step. In a list of more than one step it starts with the name of the step, so the report says which step wrote it.
func labeled(spec model.GateSpec, count int, output string) string {
	if count == 1 {
		return output
	}

	return "== " + spec.Name + " ==\n" + output + "\n"
}

// voided is the result of a gate that did not run because a pinned tool is not at its pinned version. Every step is unknown: neither a pass nor a fail.
func voided(request Request, head, reason string) Result {
	return Result{Report: tail("the gate did not run: " + reason + ". Install the pinned version, then run the gate again.\n"), Head: head, Steps: unknownSteps(request.Project)}
}

// timedOut is the result of a gate that the time limit of the shell killed. The command did not finish, so it is neither green nor red:
// every step is unknown, and the report keeps the output up to the kill.
func timedOut(request Request, head, output string) Result {
	note := "the gate command ran past its time limit and was killed. The gate has no result. Run the gate again, or raise the limit.\n"

	return aborted(request.Project, head, output+"\n"+note)
}

// signaled is the result of a gate command that a signal killed: every step is unknown, and the report keeps the output up to the kill.
// A stopped run kills the shell too. That kill ends the run, so it is the error of the context and not a gate that gave no result.
func signaled(ctx context.Context, project model.Project, head, output string, code int) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, fmt.Errorf("the gate command was stopped with the run: %w", err)
	}

	note := fmt.Sprintf("the gate command was killed by a signal (exit code %d). A killed gate is neither green nor red. Run the gate again.\n", code)

	return aborted(project, head, output+"\n"+note), nil
}

// aborted is the result of a gate that a signal, the time limit or a host state stopped before it finished. Every step is unknown, so the
// review loop reads a void gate and runs it again, as it does for a gate that wrote no report.
func aborted(project model.Project, head, report string) Result {
	return Result{Report: tail(report), Head: head, Steps: unknownSteps(project)}
}

// unknownSteps is one step of unknown for each step that the gate of the project gives.
func unknownSteps(project model.Project) []Step {
	return hostSteps(project, StatusUnknown)
}

// exitStatus is the result of a command from its exit code.
func exitStatus(code int) Status {
	if code == 0 {
		return StatusPass
	}

	return StatusFail
}

// allPass is true when every step is a pass. A list with no step is not a pass.
func allPass(steps []Step) bool {
	for _, s := range steps {
		if s.Status != StatusPass {
			return false
		}
	}

	return len(steps) > 0
}

func (g Gate) remote(ctx context.Context, request Request, tree State) (Result, error) {
	project := request.Project

	host, err := g.hosts(project)
	if err != nil {
		return Result{}, fmt.Errorf("project %s builds on %s: %w", project.Name, project.BuildHost, err)
	}

	if request.Resume == "" {
		request.JobKey = g.jobKey(ctx, request, tree)
	}

	id, head, err := job(ctx, host, request, tree.Head)
	if err != nil {
		return Result{}, err
	}

	return wait(ctx, host, project, id, head)
}

// wait waits for the host job and maps its state to a result for head. The log of a failed job is evidence: it holds the void line of a pin mismatch,
// which no setting of the project predicts.
func wait(ctx context.Context, host Remote, project model.Project, id model.JobID, head string) (Result, error) {
	state, waited, err := waitEnd(ctx, host, project, id)
	if err != nil {
		return Result{}, err
	}

	result, err := verdict(ctx, project, head, state)
	result.Report += waited

	if err == nil {
		result, err = fromLog(ctx, host, project, id, state, result)
		result.Log = logPath(ctx, host, id)
	}

	result.Head, result.Host = head, project.BuildHost

	return result, err
}

// waitEnd waits for the host job. It gives the state, and a line that says what the job waited for when `host.max_run` ended its wait.
func waitEnd(ctx context.Context, host Remote, project model.Project, id model.JobID) (model.JobState, string, error) {
	state, err := host.Wait(ctx, id)

	waited, err := model.SplitWaited(err)
	if waited != "" {
		waited += ".\n"
	}

	if err == nil {
		return state, waited, nil
	}

	// A context that ends for another reason, such as a stop of the engine, leaves the job for the next wait.
	if errors.Is(context.Cause(ctx), ErrCanceled) {
		err = errors.Join(err, stopJob(ctx, host, project.BuildHost, id))
	}

	return state, "", fmt.Errorf("wait for the gate on %s: %w", project.BuildHost, err)
}

// fromLog adds to the result of an ended job what its log says: why a failed job failed, and what the steps of a job that passed printed.
func fromLog(ctx context.Context, host Remote, project model.Project, id model.JobID, state model.JobState, result Result) (Result, error) {
	if state == model.JobFailed {
		return explainFailure(ctx, host, project, id, result), logCut(ctx, project)
	}

	if state == model.JobSucceeded {
		return passedSteps(ctx, host, project, id, result), logCut(ctx, project)
	}

	return result, nil
}

// LogLocator is a Remote that knows where the log of a job is on the host.
type LogLocator interface {
	LogPath(ctx context.Context, id model.JobID) (string, error)
}

// logPath is the path of the log of the job on the host, or empty when the host cannot name it.
func logPath(ctx context.Context, host Remote, id model.JobID) string {
	locator, ok := host.(LogLocator)
	if !ok {
		return ""
	}

	path, err := locator.LogPath(ctx, id)
	if err != nil {
		return ""
	}

	return path
}

// passedSteps adds to the result of a succeeded job what its log says of each step. A log that cannot be read leaves the steps with no output and no count.
func passedSteps(ctx context.Context, host Remote, project model.Project, id model.JobID, result Result) Result {
	reader, ok := host.(LogReader)
	if !ok {
		return result
	}

	log, err := reader.Log(ctx, id)
	if err != nil {
		return result
	}

	// The report can hold the note of a wait that `host.max_run` ended, which the log does not.
	result.Report = passedReport(log, project, result.Steps) + result.Report

	return result
}

// passedReport gives each step of a passed gate the output and test counts that the log holds, and returns the report that a local gate writes.
func passedReport(log string, project model.Project, steps []Step) string {
	specs := Specs(project)

	var report strings.Builder

	for i, read := range stepMarkerResults(log, project) {
		steps[i].Output, steps[i].Tests = read.Output, read.Tests
		report.WriteString(labeled(specs[i], len(specs), read.Output))
	}

	return tail(report.String())
}

// logCut is the error of a log read whose context ended. The end can cut the log, so the next wait reads it again.
func logCut(ctx context.Context, project model.Project) error {
	if ctx.Err() == nil {
		return nil
	}

	return fmt.Errorf("read the log of the gate on %s: %w", project.BuildHost, ctx.Err())
}

// LogReader is a Remote that can read the log of a job. A host that does not have it gives a failed job a report that names both causes.
type LogReader interface {
	Log(ctx context.Context, id model.JobID) (string, error)
}

// explainFailure reads the marker lines in the log of a failed job and says which step failed, with its exit code and its output.
// A log that cannot be read leaves the result as the job state gave it, with a report that names both causes.
func explainFailure(ctx context.Context, host Remote, project model.Project, id model.JobID, result Result) Result {
	reader, ok := host.(LogReader)
	if !ok {
		return withCauses(result, project)
	}

	log, err := reader.Log(ctx, id)
	if err != nil {
		return withCauses(result, project)
	}

	if marked, found := markedResult(log, project); found {
		return marked
	}

	result.Steps = stepMarkerResults(log, project)
	result.Report += jobReport(log, project, result.Steps)
	result.Printed = printedInLog(log, project)

	return result
}

// markedResult is the result that the first marker line in the log gives, and whether the log holds one.
func markedResult(log string, project model.Project) (Result, bool) {
	if refused, found := programResult(log, project); found {
		return refused, true
	}

	if reason := voidReason(log); reason != "" {
		return Result{Report: tail("the gate did not run: " + reason + ". Install the pinned version on " + project.BuildHost + ", then run the gate again.\n"), Steps: unknownSteps(project)}, true
	}

	return Result{}, false
}

// withCauses adds the two causes of a failed host job to the report, for a host whose log beehest cannot read.
func withCauses(result Result, project model.Project) Result {
	if !hasReport(project) {
		return result
	}

	result.Report += " A gate command failed, or the job found no test case in the files that a report glob matches."

	return result
}

// stopJob stops the host job under a context that the end of ctx does not reach. A job that cannot be stopped keeps its slot for at most max_run,
// and the error names it.
func stopJob(ctx context.Context, host Remote, cluster string, id model.JobID) error {
	if err := host.Cancel(context.WithoutCancel(ctx), id); err != nil {
		return fmt.Errorf("stop job %s on %s: %w", id, cluster, err)
	}

	return nil
}

// job returns the host job to wait for and the head that it judges: the resumed job with its own head, or a new job for head.
func job(ctx context.Context, host Remote, request Request, head string) (model.JobID, string, error) {
	if request.Resume == "" {
		if request.CloneURL == "" {
			return "", "", fmt.Errorf("%w: project %s has no repository URL to clone on %s", ErrNoCloneURL, request.Project.Name, request.Project.BuildHost)
		}

		if err := request.needBase(); err != nil {
			return "", "", err
		}

		id, err := submit(ctx, host, request, head)

		return id, head, err
	}

	if request.ResumeHead == "" {
		return "", "", fmt.Errorf("%w: job %s needs the head that it was submitted with", ErrNoHead, request.Resume)
	}

	return request.Resume, request.ResumeHead, nil
}

func submit(ctx context.Context, host Remote, request Request, head string) (model.JobID, error) {
	project := request.Project

	clone, err := cloneOn(ctx, host, project, head, request.JobKey)
	if err != nil {
		return "", err
	}

	src := jobSource{from: request.CloneURL, cloneURL: request.CloneURL, fetched: request.Fetched}

	id, err := host.Submit(ctx, model.JobSpec{Name: "gate-" + project.Name, Command: hostCommand(project, request.pins, src, head, clone, request.Base, request.anchor()), Folder: clone, Slot: request.Slot, Key: request.JobKey})
	if err != nil {
		return "", fmt.Errorf("start the gate on %s: %w", project.BuildHost, err)
	}

	if request.Submitted != nil {
		request.Submitted(id)
	}

	return id, nil
}

// cloneOn reads the work root of the host and returns the clone folder below it of the job with the key, for the project and the head.
func cloneOn(ctx context.Context, host Remote, project model.Project, head, key string) (string, error) {
	root, err := host.WorkRoot(ctx)
	if err != nil {
		return "", fmt.Errorf("read the work root of %s: %w", project.BuildHost, err)
	}

	clone, err := clonePath(root, project.Name, head)
	if err != nil {
		return "", err
	}

	return clone + "-" + folderID(key), nil
}

// folderID is the part of the name of a clone folder that belongs to one job: a digest of the job key, so a repeated submit has the same folder.
// A job with no key, which a call outside a step of a run submits, gets a random one: two jobs never share a folder, so no job deletes the clone of another.
func folderID(key string) string {
	sum := sha256.Sum256([]byte(cmp.Or(key, rand.Text())))

	return hex.EncodeToString(sum[:cloneKeyBytes])
}

// clonePath returns the start of the path that a host job clones into: a name of the project and the head under the work root of the host.
// The work root must be one absolute path in its clean form, and the name and the head must be plain words, so the folder is always
// below the work root and the command can delete it by that literal path. Anything else is refused.
func clonePath(root, name, head string) (string, error) {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root || root == string(filepath.Separator) {
		return "", fmt.Errorf("%w: the work root %q is not one absolute path below the root folder", ErrCloneOutsideRoot, root)
	}

	if !plainWord(name) || !plainWord(head) {
		return "", fmt.Errorf("%w: the project %q or the head %q has a character that a folder name cannot hold", ErrCloneOutsideRoot, name, head)
	}

	return root + "/" + clonePrefix + name + "-" + head, nil
}

// plainWord is true for a word of letters, digits, dot, underscore and hyphen that is not a dot word.
func plainWord(word string) bool {
	return word != "" && !strings.HasPrefix(word, ".") && strings.Trim(word, plainRune) == ""
}

// hostCommand is the command line that makes the host gate the commit that beehest sends: a clone folder at the literal path clone,
// a clone of the repository of src, a detached checkout of head, a check that the checkout is head, and then the gate command.
// A trap on exit, hang-up, interrupt and terminate writes the marker line and then deletes the folder by its literal path, so the result
// is written first and the folder goes whether the gate passes, fails or is stopped. The exit status of the gate is kept.
// When the project has a host block, the gate command runs under `timeout` with the run limit of the host (`host.max_run`), so a hung step
// ends the job with exit status 124 and the trap still writes the marker and deletes the clone. The config load refuses a limit that the wrap
// cannot write.
// A project with a gate_program also gets the words of the gate program: git resolved first, then after the checkout a snapshot of the listed paths at baseSHA,
// the refusal of a changed path and the overlay, and last the final compare (see program.go).
// A host job first removes the clone folders of dead jobs (see sweepWord) and locks its own folder, so a job that SIGKILL ended leaves no clone for long.
// A clone or checkout that fails, as it does for a commit that is not pushed, ends the command with a failure before the gate runs.
func hostCommand(project model.Project, pins []Pin, src jobSource, head, clone, base, baseSHA string) string {
	return jobCommand(project, pins, src, head, clone, base, baseSHA)
}

// jobSource says where a job reads the head. from is the repository that the job clones, and the fallback fetch of the base commit reads cloneURL.
// A local job (tools set) uses the tools that the engine resolved and copies the objects of the clone, so the copy shares no file with from and keeps no address of it.
type jobSource struct {
	from, cloneURL string
	tools          Tools
	local          bool
	// fetched is true for a head that the clone can lack: the job fetches it by its id from cloneURL.
	fetched bool
	// quiet is true for a job that is no gate: its log is the output of its program, so git writes no progress and the end writes no marker line.
	quiet bool
}

// jobCommand is hostCommand for a job that reads the head from the repository of src.
// The words after the checkout are: the variables of a candidate head, the words of each step, and the last word, which runs the final compare of the gate program,
// writes the closing block of the outputs and the marker lines, and exits with the code of the steps (see candidateEnd and endWord).
func jobCommand(project model.Project, pins []Pin, src jobSource, head, clone, base, baseSHA string) string {
	return joinWords(jobWords(project, pins, src, head, clone, base, baseSHA), len(project.GateProgram) > 0)
}

// joinWords is the one place that makes the && list of a job. With group, each word is a brace group, so a `;`, a newline or a `&` inside a
// word never ends the list. The new line before the closing brace also ends a comment of the word.
// The words of a gate job with no gate program have none of these at their top level, and its text stays as it is.
func joinWords(words []string, group bool) string {
	if !group {
		return strings.Join(words, " && ")
	}

	return "{ " + strings.Join(words, "\n} && { ") + "\n}"
}

// jobWords are the words of the && list of jobCommand, in order.
func jobWords(project model.Project, pins []Pin, src jobSource, head, clone, base, baseSHA string) []string {
	words := cloneWords(src, head, clone, len(project.GateProgram) > 0)
	check := ""

	if len(project.GateProgram) > 0 {
		words = slices.Concat([]string{programFirst(src.tools), programGit(src.local)}, words, programBefore(project, src.cloneURL, clone, baseSHA))
		check = programCheck
	}

	// A candidate head gives each step the base. A sync head and a landing gate give no base variable.
	if base == "" {
		return append(append(words, stepWords(project, pins)...), endWord(project, check))
	}

	words = append(append(words, baseWord(base, baseSHA)), stepWords(project, pins)...)

	return append(words, candidateEnd(project, check))
}

// cloneWords are the words that make the clone folder and check out head in it.
// A job with a gate program makes the empty folder of gpgit, clones with gpsrc and the empty folder as its template, so no hook or other file of a
// template folder reaches the copy, and runs every other git call with gitWord (see programGit).
// A local job copies the objects (--no-local) and drops the address of the clone, so head code finds no path of the repository that it was cloned from.
func cloneWords(src jobSource, head, clone string, program bool) []string {
	words := cloneFolder(clone, !src.local, src.doneWord())
	from := "git clone " + src.quietFlag()

	if program {
		from = `gpsrc clone --template="$gpempty" `
		words = append(words, `mkdir gpempty && gpempty=`+model.ShellQuote(clone+"/gpempty"))
	}

	words = append(words, from+src.copyFlag()+"-- "+model.ShellQuote(src.from)+" tree", "cd tree")

	if src.local {
		words = append(words, gitWord(program, "remote remove origin"))
	}

	if src.fetched {
		words = append(words, fetchWord(src, head, program))
	}

	return append(words, gitWord(program, "checkout "+src.quietFlag()+"--detach "+model.ShellQuote(head)), `[ "$(`+gitWord(program, "rev-parse HEAD")+`)" = `+model.ShellQuote(head)+` ]`)
}

// fetchWord fetches the commit head by its id when the clone lacks it. A clone holds the branches and the tags, and not the head of a pull request from a fork.
func fetchWord(src jobSource, head string, program bool) string {
	fetch := "git "
	if program {
		fetch = "gpsrc "
	}

	return "{ " + gitWord(program, "cat-file -e "+model.ShellQuote(head+"^{commit}")) + " 2>/dev/null || " + fetch + "fetch -q --no-tags -- " + model.ShellQuote(src.cloneURL) + " " + model.ShellQuote(head) + "; }"
}

// sweepWord removes the clone folders of dead jobs below the work root. A job holds flock(1) on its clone folder, on file descriptor 8, for as long as it
// lives, and the kernel frees the lock when the job dies, even by SIGKILL. A folder whose lock the sweep takes and that holds the job marker belongs to a gone job.
// A folder with no marker (a job that has not locked it yet, or an unknown folder), a link, or a folder that cannot be opened stays. The word never fails the job.
// The arguments are the quoted work root and the clone prefix.
const sweepWord = `( for bh_d in %s/%s*/; do bh_d=${bh_d%%/}; [ -d "$bh_d" ] && [ ! -L "$bh_d" ] && [ -f "$bh_d/` + model.JobMarker + `" ] || continue; ` +
	`( cd "$bh_d" && { flock -n 8 && rm -rf -- "$bh_d/tree" && rm -rf -- "$bh_d"; } 8<. ); done; : )`

// deleteWords delete the folder of a job: first the clone in it, then the rest with the job marker. rm deletes the files of one folder in any order.
// The marker and the lock tell the look at the end of another job that this job answers for the clone (see host.BankAfterJob), so the marker outlives the clone.
// The sweep has the same order. The argument is the quoted folder.
func deleteWords(quoted string) string {
	return "rm -rf " + quoted + "/tree && rm -rf " + quoted
}

// cloneFolder are the words that make the clone folder, enter it, and delete it on exit. end is the word before the delete (see doneWord).
// A host job first sweeps the folders of dead jobs, and takes the lock of its own folder before it writes the job marker.
func cloneFolder(clone string, host bool, end string) []string {
	quoted := model.ShellQuote(clone)

	words := []string{
		"trap " + model.ShellQuote(end+deleteWords(quoted)) + " EXIT",
		"trap 'exit 143' HUP INT TERM",
		deleteWords(quoted),
		"mkdir " + quoted,
	}

	if host {
		words = append([]string{fmt.Sprintf(sweepWord, model.ShellQuote(path.Dir(clone)), clonePrefix)}, words...)
		words = append(words, "exec 8<"+quoted+" && flock -n 8 && : > "+quoted+"/"+model.JobMarker)
	}

	return append(words, "cd "+quoted)
}

// doneWord is what a job runs when it ends, before it deletes the clone: a gate writes the marker line, and a quiet job writes nothing.
func (s jobSource) doneWord() string {
	if s.quiet {
		return ""
	}

	return "echo " + cloneMarker + "; "
}

// quietFlag is the flag that keeps the progress of git out of the log of a quiet job. An error of git is still written.
func (s jobSource) quietFlag() string {
	if s.quiet {
		return "-q "
	}

	return ""
}

// copyFlag is the flag that makes git copy the objects of a local source instead of linking them. A source that is a URL needs none.
func (s jobSource) copyFlag() string {
	if s.local {
		return "--no-local "
	}

	return ""
}

// stepMarkerResults reads the marker lines of a gate from the log of a job: the code and the output of each step. A step with no marker is unknown, and a code other than 0 is a failure.
// A step that the log marks twice is unknown and keeps no output: a later line, which any step can print, then cannot turn the real code into another one.
// The marker is a line in the log that the step commands write to as well, so it is a reading and not proof.
// A step with a timeout that the marker gives as code 124 ran past that timeout: it is unknown, as on a local gate.
func stepMarkerResults(log string, project model.Project) []Step {
	found := readMarkers(log)
	steps := hostSteps(project, StatusUnknown)
	limit := hostLimit(project)

	for i, spec := range Specs(project) {
		got := found[spec.Name]
		if len(got) != 1 {
			continue
		}

		steps[i].RC, steps[i].Output = atoiOr(got[0].code, 1), stepOutputOf(got[0].output, limit, got[0].cut)
		steps[i].Tests = got[0].tests

		if !hostStepTimedOut(spec, got[0].code) {
			steps[i].Status = exitStatus(steps[i].RC)
		}
	}

	return steps
}

// stepKillGrace is the seconds that `timeout` waits after its TERM before it sends KILL, so a step that ignores TERM still ends.
const stepKillGrace = "3"

// stepLimited puts command under `timeout` with the timeout of the step, when the step sets one. The wrap writes whole seconds, rounded up,
// and `--kill-after` makes a step that traps TERM end after the grace. `timeout` leads its own process group, and uutils `timeout` kills only
// its child, so after a kill the wrap ends that group with end_group: the group id is the pid of `timeout`.
// The wrap runs `timeout` in the background to learn that pid. A background command of a shell gets no stdin, so the wrap saves its own stdin
// on descriptor 3 and gives it back. A TERM that stops the wrap, such as the run limit of the host, goes on to the group of the step, because
// the wrap is the only process that the run limit signals. The kill commands write no error: after a `timeout` that killed the group
// itself, the group is already empty.
// A shell with no job control ignores INT and QUIT for a background command, and a program that starts a child leaves an ignored signal ignored.
// GNU `timeout` and uutils `timeout` before 0.10 reset them; uutils `timeout` 0.10 and later and the `timeout` of macOS do not. So the wrap starts
// `timeout` under a program that gives them back to the step (see resetProbe).
func stepLimited(spec model.GateSpec, command string) string {
	if spec.Timeout <= 0 {
		return command
	}

	limit := `"$@" timeout --kill-after=` + stepKillGrace + " " + strconv.FormatInt(spec.TimeoutSeconds(), 10) + " " + command
	forward := `trap '[ -n "$p" ] || exit 143; kill -s TERM -- "-$p" 2>/dev/null; wait "$p"; end_group; exit 143' TERM; `

	return "sh -c " + model.ShellQuote(`p=; `+endGroup+forward+resetProbe+`exec 3<&0; `+limit+` <&3 3<&- & p=$!; wait "$p"; rc=$?; case "$rc" in `+
		hostTimeoutCode+"|"+hostKilledCode+` ) end_group ;; esac; exit "$rc"`)
}

// endGroup defines end_group of the wrap, which sends KILL to the group $p again while the group still takes it: one KILL on macOS can miss a program
// that starts at that moment. It sends none after a KILL that found no program, because the number of an empty group can be used again.
const endGroup = `end_group() { for _ in 1 2 3 4 5; do kill -s KILL -- "-$p" 2>/dev/null || return 0; sleep 0.01 2>/dev/null; done; }; `

// resetProbe sets the positional parameters of the wrap to the words that give INT and QUIT their default handling. An `env` with the option does
// it. The `env` of macOS, of busybox and of BSD lacks the option, as GNU before 8.31 and uutils before 0.6 do, and there perl does it, when the same
// words pass resetCheck in time. On a host with neither, the parameters stay empty and `timeout` starts bare.
// The check has no output that a leftover process can hold open. `timeout` leads its group, so end_group after the wait ends what perl left in that group.
// Perl starts without PERL5OPT and PERL5LIB. Its first two arguments hold their values, each after an x and empty when not set, and it gives them to the step.
const resetProbe = `if env --default-signal=INT,QUIT true >/dev/null 2>&1; then set -- env --default-signal=INT,QUIT; else ` +
	`set -- perl -e ` + perlReset + ` "${PERL5OPT+x$PERL5OPT}" "${PERL5LIB+x$PERL5LIB}"; ` +
	`(unset PERL5OPT PERL5LIB; exec timeout --kill-after=1 ` + resetCheckLimit + ` sh -c ` + resetCheck + ` sh "$@") </dev/null >/dev/null 2>&1 & p=$!; ` +
	`if wait "$p" 2>/dev/null; then unset PERL5OPT PERL5LIB; else set --; fi; end_group; p=; fi; `

// resetCheck is the shell program, quoted for the shell, that says whether the words of its arguments start a command. The command ends with the number
// that it reads from its stdin. The arguments of perl do not hold the number, and two numbers refuse a perl that always ends with the same status.
const resetCheck = `'for n in 41 42; do echo "$n" | "$@" sh -c "read -r n; exit \$n"; [ "$?" = "$n" ] || exit 1; done'`

// resetCheckLimit is the seconds after which `timeout` sends TERM to the check of perl. The KILL comes one second later.
const resetCheckLimit = "4"

// perlReset is the perl program, quoted for the shell, that sets the two variables of resetProbe again, resets INT and QUIT and then becomes the program of
// its other arguments. It exits 127 when that program cannot start, as a shell does. PERL_UNICODE can make perl decode its arguments, so the program turns
// a decoded value back into its bytes.
const perlReset = `'for my $name ("PERL5OPT", "PERL5LIB") { my $held = shift @ARGV; utf8::encode($held) if utf8::is_utf8($held); $ENV{$name} = substr $held, 1 if $held ne "" } ` +
	`$SIG{INT} = $SIG{QUIT} = "DEFAULT"; exec @ARGV; print STDERR "$ARGV[0]: $!\n"; exit 127'`

// The exit statuses that `timeout` gives for a step that it killed: 124 after TERM, and 137 (128 plus KILL) when it had to send KILL.
const (
	hostTimeoutCode = "124"
	hostKilledCode  = "137"
)

// hostStepTimedOut is true for a step with a timeout whose marker line gives a code of `timeout`.
func hostStepTimedOut(spec model.GateSpec, code string) bool {
	return spec.Timeout > 0 && (code == hostTimeoutCode || code == hostKilledCode)
}

// timedOutReport names each step of a host gate that ran past its timeout, one line for each, or is empty when none did.
func timedOutReport(log string, project model.Project) string {
	var report strings.Builder

	found := readMarkers(log)

	for _, spec := range Specs(project) {
		if got := found[spec.Name]; len(got) == 1 && hostStepTimedOut(spec, got[0].code) {
			report.WriteString("\n" + timeoutNote(spec) + "\n")
		}
	}

	return report.String()
}

// atoiOr reads a whole number, and gives fallback for text that is not one. A code that cannot be read is a failure.
func atoiOr(text string, fallback int) int {
	n, err := strconv.Atoi(text)
	if err != nil {
		return fallback
	}

	return n
}

// reportChecks returns the words of the report checks of a step: the word before the command refuses a report file that the repository tracks, as such a file
// would satisfy the count with no test run, and the word after the command fails when the files that the glob matches hold no test case.
// Each word writes the reason to the output of the step first, so the output tells the failed check from a failed command. A step with no glob has no check.
// program says that the job has a gate program, so its git call goes through gpgit (see gitWord).
func reportChecks(glob string, program bool) (before, after []string) {
	if glob == "" {
		return nil, nil
	}

	tracked := gitWord(program, "ls-files -- "+model.ShellQuote(glob)) + " | head -n 1"
	quoted := model.ShellQuote(glob)

	before = []string{`{ [ -z "$(` + tracked + `)" ] || { echo "the repository tracks $(` + tracked + `), which matches the report glob "` + quoted + `". A tracked file cannot show that the tests ran. Stop tracking the file, then run the gate again."; false; }; }`}
	after = []string{`{ [ "$(cat ` + globWord(glob) + ` 2>/dev/null | grep -c '<testcase')" -gt 0 ] || { echo "the command passed, but no test case was found in the files that the report glob "` + quoted + `" matches. The step failed."; false; }; }`}

	return before, after
}

// globWord returns the glob as one shell word that still expands: each literal run is quoted and each wildcard (`*`, `?`, `[`, `]`) stays bare.
func globWord(glob string) string {
	return literalRun.ReplaceAllStringFunc(glob, model.ShellQuote)
}

// literalRun matches a run of glob text with no wildcard.
var literalRun = regexp.MustCompile(`[^*?\[\]]+`)

// limited puts command under `timeout` with the run limit of the host, when the project builds on a cluster. The engine itself ends a gate on this machine.
// The config load refuses a run limit under one second, so a host block always holds a limit that the wrap can write. The wrap writes whole
// seconds and rounds a part of a second up, so the limit is never shorter than the host asks.
func limited(project model.Project, command string) string {
	if project.Host == nil || project.Host.Local {
		return command
	}

	return "timeout " + strconv.FormatInt(project.Host.RunLimitSeconds(), 10) + " " + command
}

// verdict maps the final state of a host job to a result. Only a job that succeeded passes, and only one that failed is a failed gate.
// A job that died, went stale or ran past its limit gave no result: every step is unknown. Any other state is an error.
// The host command ends with the test count check, so a job that succeeded found a test case: both steps pass. A job that failed gives no
// result line for the tests step, so that step is unknown.
func verdict(ctx context.Context, project model.Project, head string, state model.JobState) (Result, error) {
	cluster := project.BuildHost

	// A stopped run ends the wait in one of these states too. That is the end of the run, not a gate that gave no result.
	if err := ctx.Err(); err != nil && slices.Contains([]model.JobState{model.JobDied, model.JobStale, model.JobTimedOut, model.JobDiskFull}, state) {
		return Result{}, fmt.Errorf("wait for the gate on %s: %w", cluster, err)
	}

	switch state {
	case model.JobSucceeded:
		return Result{Passed: true, Steps: hostSteps(project, StatusPass)}, nil
	case model.JobFailed:
		return Result{Report: "the gate job failed on " + cluster + ". A person can read its full log on " + cluster + ".", Steps: hostSteps(project, StatusUnknown)}, nil
	case model.JobDied, model.JobStale, model.JobTimedOut, model.JobDiskFull:
		return aborted(project, head, abortNote(cluster, state)), nil
	case model.JobCanceled:
		return Result{}, fmt.Errorf("%w on %s. Read the job in the scheduler of the host", ErrJobCanceled, cluster)
	case model.JobPending, model.JobRunning, model.JobUnknown, model.JobLost:
	}

	return Result{}, fmt.Errorf("%w: its state on %s is %s. Read the job in the scheduler of the host", ErrNoVerdict, cluster, state)
}

// abortNote is the report of a host job that gave no result, with the action for a person.
func abortNote(cluster string, state model.JobState) string {
	if state == model.JobStale {
		return "the job on " + cluster + " was stopped because its log did not grow for `host.stale_minutes`. Read the log on the host, raise `host.stale_minutes` if the gate is slow, then run the gate again.\n"
	}

	if state == model.JobDiskFull {
		return "the gate on " + cluster + " has no result because the host ran under its free-space floor `host.disk_floor_gb`. This is a problem of the host, not a failed gate. Free disk space on the host, then run the gate again.\n"
	}

	if state == model.JobTimedOut {
		return "the gate on " + cluster + " was stopped by the run limit `host.max_run` and did not finish: it is not run. Raise `host.max_run` if the gate is slow, then run the gate again.\n"
	}

	return "the job died on " + cluster + ": the scheduler holds no record of it. Run the gate again.\n"
}

// hostSteps is the steps of a gate that all have one result: each spec of the list with the status. A pass has the code 0, and any other result has no code.
func hostSteps(project model.Project, status Status) []Step {
	var steps []Step

	for _, spec := range Specs(project) {
		step := Step{Name: spec.Name, Status: status, RC: NoCode}
		if status == StatusPass {
			step.RC = 0
		}

		steps = append(steps, step)
	}

	return steps
}

// tail returns the last reportLimit bytes of the output, without a cut character at the start.
func tail(output string) string {
	return lastBytes(output, reportLimit)
}
