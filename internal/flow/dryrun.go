package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/ciruns"
	gatepkg "github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/preflight"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/review"
	"github.com/tobocop2/beehest/internal/roundcut"
	"github.com/tobocop2/beehest/internal/roundintegration"
	"github.com/tobocop2/beehest/internal/roundsync"
	"github.com/tobocop2/beehest/internal/schema"
	"github.com/tobocop2/beehest/internal/step"
	trackerstore "github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/takeover"
	"github.com/tobocop2/beehest/internal/workflow"
)

const (
	dryProject  = "dry-run"
	dryLogin    = "dry-run"
	dryOwner    = "dry-run-owner"
	dryPull     = 1
	dryTree     = "dry-run-tree"
	dryOutLimit = 160
	dryPoll     = 25 * time.Millisecond
	dryWait     = time.Millisecond
	dryDirMode  = 0o700
	dryFileMode = 0o600
)

// dryNow is the time that the clock of each run of a dry run starts at, so two dry runs of one workflow print the same text.
func dryNow() time.Time { return time.Date(2030, time.January, 2, 3, 4, 5, 0, time.UTC) }

// dryChoice holds what the caller chose for a dry run.
type dryChoice struct {
	// script is the state of the fixture of the run, or nil for a run that scripts nothing.
	script *fixtureRun
	// voidGates is the number of the first gates that give no verdict.
	voidGates        int
	vars             map[string]any
	runnerSkillLoads map[string]bool
	entry            string
	// pass is the number of the pass of a round that the dry run walks. 0 walks the round item as it starts, which is pass 0.
	pass   int
	skills []string
	// skillCheck judges the skills that the agent calls declare. It is nil for a run that checks none.
	skillCheck func(skills []string) string
	// sandboxCheck judges the sandbox of the runner of each agent call. It is nil for a run that checks none.
	sandboxCheck func(runner string, boxed bool) string
	// declared holds the skills that the agent calls of the run declare.
	declared *declaredSkills
	// registry is the registry of the step modules of the run. It gives the dry answer of each slot class.
	registry step.Registry
	// spawnDepth is the max_spawn_depth of the project. 0 means config.DefaultMaxSpawnDepth.
	spawnDepth int
	// sandbox is the sandbox mode that the run stores: off unless WithSandbox gives the mode of a project.
	sandbox model.SandboxMode
	// remote is true for a project that has a build host on another machine.
	remote bool
	// admission is the text of the admission keys of the host of the project. It is empty for a host with no key.
	admission string
}

// DryOption is a choice for a dry run.
type DryOption func(*dryChoice)

// WithVoidGates makes the first count gates of the dry run void: each one did not run, so its step is unknown and it gives no verdict. Each later gate passes.
// The command beehest check has no flag for it: the option is for tests of the library.
func WithVoidGates(count int) DryOption { return func(c *dryChoice) { c.voidGates = count } }

// WithFixture scripts the agent, gate, wait and recv calls of the dry run from the fixture, so that a review rejects twice and then approves, or a gate is red once.
// With a fixture, an agent call or a gate call whose key the file does not list fails the run. The gate of a merge has no key and always passes.
func WithFixture(fixture Fixture) DryOption { return func(c *dryChoice) { c.script = fixture.start() } }

// WithVars gives the facts of the dry run the vars of a project. The vars are static config, so the dry run reads them as a real run does. Every other fact stays empty.
func WithVars(vars map[string]any) DryOption { return func(c *dryChoice) { c.vars = vars } }

// WithRunnerSkillLoads gives the facts of the dry run the runners of the config, as a real run has them: the fact loads_skills of each runner by name.
// The dry run then refuses a step on a runner that has no skill line, as a real run does.
func WithRunnerSkillLoads(loads map[string]bool) DryOption {
	return func(c *dryChoice) { c.runnerSkillLoads = loads }
}

// WithSkillCheck gives the dry run a check of the skills that the agent calls of the run declare. After the walk, the run calls check with the union of those skills, in the order of the first call.
// The text that check returns is printed after the steps, and a non-empty text fails the run. An empty text passes.
func WithSkillCheck(check func(skills []string) string) DryOption {
	return func(c *dryChoice) { c.skillCheck = check }
}

// WithSandboxCheck gives the dry run a check of the sandbox of each agent call. The run calls check for the runner of the call, which is empty when the call
// names none, and for its fallback runner. boxed says whether the step has a sandbox. A text that check returns fails the call, as the step of a run fails.
func WithSandboxCheck(check func(runner string, boxed bool) string) DryOption {
	return func(c *dryChoice) { c.sandboxCheck = check }
}

// WithSpawnDepth gives the dry run the max_spawn_depth of a project, so that a spawn past the cap of the project fails as it does in a real run.
func WithSpawnDepth(depth int) DryOption { return func(c *dryChoice) { c.spawnDepth = depth } }

// WithSandbox gives the dry run the sandbox mode of a project, so that it records the sandbox of a step that sets none and refuses a sandbox = None step, as a run does.
func WithSandbox(mode model.SandboxMode) DryOption { return func(c *dryChoice) { c.sandbox = mode } }

// WithHostAdmission gives the dry run the admission keys of the host of a project, as the text that model.HostConfig.AdmissionText returns. The dry run prints the text before its first step.
// The dry run calls no host, so the keys change no step.
func WithHostAdmission(text string) DryOption { return func(c *dryChoice) { c.admission = text } }

// WithRemoteBuildHost says whether the project has a build host on another machine. The dry run then refuses a call with host and no at that names a file
// of the repository, because the job gets no code (see needsCode).
func WithRemoteBuildHost(remote bool) DryOption { return func(c *dryChoice) { c.remote = remote } }

// WithEntry starts the dry run at the named entry of the file, as a run of the engine does, so that a test walks the file it tests.
// An entry run skips the finish function. The command beehest check has no flag for it: the option is for tests of the library.
func WithEntry(name string) DryOption { return func(c *dryChoice) { c.entry = name } }

// WithPass walks the pass of a round that has the given number. A dry run walks one run and starts no pass after it, so pass 0 ends at next_pass and shows nothing of the later passes.
// Pass 1 and later start from a pass that carries no state. The item must be a round item, and the number must not be below 0; DryRun refuses any other call.
// The command beehest check workflow has the flag --dry-run-pass for it.
func WithPass(number int) DryOption { return func(c *dryChoice) { c.pass = number } }

// chooseDry applies the options of a dry run in order.
func chooseDry(options []DryOption) dryChoice {
	chosen := dryChoice{sandbox: model.SandboxOff, declared: &declaredSkills{}}

	for _, option := range options {
		option(&chosen)
	}

	return chosen
}

// DryRun takes one item through a workflow file over fakes, with the builtins of the step modules that it is given, in a state folder that it deletes at the end, and prints each step in order with its result.
// The engine gets only the fakes of this file, so no forge, agent, tracker or host is reachable. A step that needs a collaborator the fakes lack fails.
// A failed run prints the failed step and its error, and returns the error.
// The dry fakes return fixed values and never reach a real service. The fakes of the tests keep their own knobs and are a separate set.
// Every gate passes, unless the fixture scripts it.
func DryRun(ctx context.Context, modules []step.Module, file, item string, env map[string]string, out io.Writer, options ...DryOption) (err error) {
	chosen, err := startDry(out, item, options)
	if err != nil {
		return err
	}

	root, err := os.MkdirTemp("", "beehest-dry-run-")
	if err != nil {
		return fmt.Errorf("make the dry-run folder: %w", err)
	}

	defer func() { err = errors.Join(err, os.RemoveAll(root)) }()

	opts := Options{StateDir: filepath.Join(root, "state"), Version: "dry-run", MaxConcurrent: minMaxConcurrent, MaxReviewConcurrent: minMaxConcurrent, MaxSpawnDepth: chosen.spawnDepth, Env: env, Modules: modules}

	deps, err := dryPrepare(ctx, opts.Modules, root, item, file, chosen)
	if err != nil {
		return err
	}

	return dryReport(ctx, opts, deps, item, file, chosen, out)
}

// dryReport walks the item, prints the steps of the walk, and returns the error of the walk and of the print.
func dryReport(ctx context.Context, opts Options, deps Deps, item, file string, chosen dryChoice, out io.Writer) error {
	runErr := dryWalk(ctx, opts, deps, item, file, chosen)
	last, printErr := printDrySteps(ctx, opts, out)

	skillErr := drySkills(out, chosen, runErr)

	failure := dryFailure(out, last, runErr)
	if skillErr != nil && errors.Is(failure, ErrDryRunEndedEarly) {
		failure = nil
	}

	return errors.Join(printErr, failure, dryLeftover(out, chosen.script, runErr), skillErr)
}

// errSkillsMissing ends a dry run whose skill check printed a problem.
var errSkillsMissing = errors.New("a runner lacks a skill that the prompts declare")

// drySkills prints the problems that the skill check finds in the skills that the run declared. A run that failed for a reason other than an absent collaborator prints none: the failure is the problem to fix first.
func drySkills(out io.Writer, chosen dryChoice, runErr error) error {
	if chosen.skillCheck == nil || (runErr != nil && !onlyAbsent(runErr)) {
		return nil
	}

	text := chosen.skillCheck(chosen.declared.names())
	if text == "" {
		return nil
	}

	// A failed write has no recovery.
	_, _ = fmt.Fprintln(out, text)

	return errSkillsMissing
}

// declaredSkills collects the skills that the agent requests of a dry run declare, each once, in the order of the first request.
type declaredSkills struct {
	mu    sync.Mutex
	order []string
}

// add records the skills of one agent request. A nil collector records nothing.
func (d *declaredSkills) add(names []string) {
	if d == nil {
		return
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	for _, name := range names {
		d.order = withSkill(d.order, name)
	}
}

// names returns the skills collected so far.
func (d *declaredSkills) names() []string {
	d.mu.Lock()
	defer d.mu.Unlock()

	return slices.Clone(d.order)
}

// startDry applies the options of a dry run and refuses a pass that the item cannot have, before any output. It then prints the admission keys.
func startDry(out io.Writer, item string, options []DryOption) (dryChoice, error) {
	chosen := chooseDry(options)
	if err := CheckDryPass(item, chosen.pass); err != nil {
		return dryChoice{}, err
	}

	return printDryAdmission(out, chosen), nil
}

// printDryAdmission prints the admission keys of the host of the project, when it has any. It returns the choice.
func printDryAdmission(out io.Writer, chosen dryChoice) dryChoice {
	if chosen.admission != "" {
		// A failed write has no recovery.
		_, _ = fmt.Fprintf(out, "host admission keys: %s\n", chosen.admission)
	}

	return chosen
}

// dryLeftover reports each result of the fixture that no call used. A run that failed or ended early reports none, because it did not reach the calls that would use them.
func dryLeftover(out io.Writer, script *fixtureRun, runErr error) error {
	if runErr != nil {
		return nil
	}

	err := script.leftover()
	if err != nil {
		// A failed write has no recovery.
		_, _ = fmt.Fprintf(out, "error: %v\n", err)
	}

	return err
}

// dryPrepare makes the worktree of the item in the folder of the run and returns the fakes that serve it, with the skills that the file checks for.
func dryPrepare(ctx context.Context, modules []step.Module, root, item, file string, chosen dryChoice) (Deps, error) {
	registry, err := buildRegistry(modules)
	if err != nil {
		return Deps{}, err
	}

	checker := workflow.NewChecker(registry.Table())

	tree := filepath.Join(root, "tree")

	head, err := dryRepo(ctx, tree, filepath.Join(root, "origin.git"))
	if err != nil {
		return Deps{}, err
	}

	chosen.skills = skillsOfFile(checker, file, chosen)
	chosen.registry = registry

	return dryDeps(tree, head, item, chosen), nil
}

// skillsOfFile lists the skills that the file names, and the skills that the vars of the dry run give to the keys that the file reads.
func skillsOfFile(checker workflow.Checker, file string, chosen dryChoice) []string {
	skills := checker.RequiredSkills(file)

	for _, key := range checker.RequiredSkillVars(file) {
		if name, named := chosen.vars[key].(string); named {
			skills = append(skills, name)
		}
	}

	return skills
}

// dryWalk opens an engine over the deps, takes the item through the file and stops the engine.
func dryWalk(ctx context.Context, opts Options, deps Deps, item, file string, chosen dryChoice) error {
	engine, err := NewEngine(ctx, opts, deps)
	if err != nil {
		return err
	}

	engine.walksOneRun = true

	err = engine.Launch() //nolint:contextcheck // the engine owns the context of its runs
	if err == nil {
		err = engine.dryRunOne(item, file, chosen) //nolint:contextcheck // the engine owns the context of its runs
	}

	return errors.Join(err, engine.Shutdown(ctx))
}

// dryRunOne runs the item once. With a pass number it runs the round item as that pass of the open round, over a pass row that carries no state, under the id that the chain gives the pass.
func (e *Engine) dryRunOne(item, file string, chosen dryChoice) error {
	if chosen.pass == 0 {
		_, err := e.runEntry(item, dryProject, file, chosen.entry, RunSandbox(chosen.sandbox))

		return err
	}

	in, err := pinnedInput(e.checker, item, dryProject, file, RunSandbox(chosen.sandbox))
	if err != nil {
		return err
	}

	in.Entry = chosen.entry

	return e.runPass(in, chosen.pass)
}

// CheckDryPass refuses a pass number below 0, and a pass above 0 of an item that is no round item: only a round has passes. DryRun makes the same check.
func CheckDryPass(item string, number int) error {
	if number < 0 {
		return fmt.Errorf("%w: the pass number is %d. Give 0 or more", errNoSuchPass, number)
	}

	if _, isRound := model.RoundBase(item); number > 0 && !isRound {
		return fmt.Errorf("%w: item %s is no round item, so it has no pass %d. Give --item round/<base> (stream/<name>/<base> with streams), or pass 0", errNoSuchPass, item, number)
	}

	return nil
}

// ErrDryRunEndedEarly is returned by DryRun when the run ends at a step that the dry run does not fake. The steps after it are not checked.
var ErrDryRunEndedEarly = errors.New("the dry run ended early")

// dryFailure reports the end of a failed run. A step that needs a collaborator the dry run leaves out is not an error: the line says what the step does, and the run ends clean.
// Any other error prints with its file and line, then the last step that ran on its own line, and is returned.
func dryFailure(out io.Writer, last string, err error) error {
	var absent *absentError

	switch {
	case err == nil:
		return nil
	case onlyAbsent(err) && errors.As(err, &absent):
		// A failed write has no recovery.
		_, _ = fmt.Fprintf(out, "not run in a dry run: %s\nthe dry run ended early at a step it does not fake: %s; the steps after it were not checked\n", absent.step, absent.step)

		return ErrDryRunEndedEarly
	}

	// A failed write has no recovery.
	_, _ = fmt.Fprintf(out, "error: %v\nthe run stopped after %s\n", err, last)

	return err
}

// onlyAbsent reports whether every error in the tree of err is an absent-collaborator error. One other error among them makes the run a failure.
func onlyAbsent(err error) bool {
	switch wrapped := err.(type) { //nolint:errorlint // the walk visits each node of the tree itself
	case interface{ Unwrap() []error }:
		return !slices.ContainsFunc(wrapped.Unwrap(), func(child error) bool { return !onlyAbsent(child) })
	case interface{ Unwrap() error }:
		return onlyAbsent(wrapped.Unwrap())
	}

	var absent *absentError

	return errors.As(err, &absent)
}

// dryDeps holds the only collaborators of a dry run. Each one answers from a fixed value and touches nothing outside the folder of the run.
func dryDeps(tree, head, item string, chosen dryChoice) Deps {
	agents := dryAgents{skills: chosen.skills, script: chosen.script, declared: chosen.declared}
	gate := newDryGate(tree, head, chosen.script)
	gate.void = chosen.voidGates

	return Deps{
		Waits:  dryWaits{script: chosen.script},
		Agents: agents, Gate: gate, GateAt: func(string) Gate { return gate }, Logins: dryLogins{}, Lifecycle: dryLifecycle{}, Beats: dryBeats{},
		Forge: dryForge{head: head}, Rounds: dryRounds{}, Trees: dryTrees{dir: tree}, Commands: dryCommands{registry: chosen.registry, remote: chosen.remote}, Items: dryItems{item: item},
		Writer: dryWriter{}, Reader: dryReader{}, Merge: dryMerger{}, Batch: dryBatch{tree: tree, head: head}, Queue: dryQueue{}, Hosts: dryHosts{}, Preflight: dryPreflight{}, Slots: drySlots, SkillLine: drySkillLine, SandboxCheck: chosen.sandboxCheck,
		Facts: func(string) model.Project {
			return model.Project{Source: tree, Vars: chosen.vars, MaxSpawnDepth: chosen.spawnDepth, RunnerSkillLoads: chosen.runnerSkillLoads}
		},
		Clock: clock{Poll: dryPoll, Settle: dryWait, Watch: dryWait, Start: dryNow()},
		Kept:  []error{errNoCode},
	}
}

// dryRepo makes the folder of the item: a git repository with two empty commits, and a bare repository that is its origin.
// The first commit is the base that the dry gate gives the remote branch of a base. Both folders sit in the folder of the run. It returns the second commit.
func dryRepo(ctx context.Context, dir, remote string) (string, error) {
	for _, folder := range []string{dir, remote} {
		if err := os.MkdirAll(folder, dryDirMode); err != nil {
			return "", fmt.Errorf("make the dry-run worktree: %w", err)
		}
	}

	var out string

	for _, step := range dryRepoSteps(dir, remote) {
		var err error
		if out, err = dryGit(ctx, step.dir, step.args); err != nil {
			return "", err
		}
	}

	return out, nil
}

type dryGitStep struct {
	dir  string
	args []string
}

// dryRepoSteps lists the git commands that make the repositories. The last one prints the commit.
func dryRepoSteps(dir, remote string) []dryGitStep {
	commit := []string{"-c", "user.name=dry", "-c", "user.email=dry@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m"}

	return []dryGitStep{
		{remote, []string{"init", "-q", "--bare", "--template="}},
		{dir, []string{"init", "-q", "--template="}},
		{dir, []string{"remote", "add", remoteName, remote}},
		{dir, append(slices.Clone(commit), "dry run base")},
		{dir, append(slices.Clone(commit), "dry run")},
		{dir, []string{"show", "-s", "--format=%H"}},
	}
}

// dryGit runs one git command in a folder and returns its output.
// The command ignores the global and system git config of the user, so a hook path, a template or a signing setting cannot run or fail.
func dryGit(ctx context.Context, dir string, args []string) (string, error) {
	result := dryRunner(dir).Run(ctx, args)
	out := strings.TrimSpace(result.Stdout + result.Stderr)

	if result.ExitCode != 0 {
		return "", fmt.Errorf("prepare the dry-run worktree: git exited with code %d: %s", result.ExitCode, out)
	}

	return strings.TrimSpace(result.Stdout), nil
}

// printDrySteps prints the steps of the run in order and returns the name of the last one. A step that failed shows its error.
func printDrySteps(ctx context.Context, opts Options, out io.Writer) (string, error) {
	client, err := OpenClient(ctx, opts, ReleaseDeps{Lifecycle: dryLifecycle{}, Trees: dryTrees{}})
	if err != nil {
		return "the start", err
	}

	lines, last, err := dryLines(client)

	for _, line := range lines {
		// A failed write has no recovery.
		_, _ = fmt.Fprintln(out, line)
	}

	return last, errors.Join(err, client.Close())
}

// dryLines reads the steps of the runs in the store of the client, in order. last names the final step, or "the start" when none ran.
func dryLines(client *Client) (lines []string, last string, err error) {
	runs, err := dryRuns(client.store())
	last = "the start"

	for _, run := range runs {
		steps, stepErr := dbos.GetWorkflowSteps(client.flow, run.ID, dbos.WithStepsLoadOutput(true))
		err = errors.Join(err, stepErr)

		for _, step := range steps {
			lines = append(lines, dryLine(len(lines)+1, step))
			last = fmt.Sprintf("step %d %s", len(lines), step.StepName)
		}
	}

	return lines, last, err
}

// dryRuns lists the item runs of the store: the runs that a start made, then the passes of a round, which have their own id prefix.
func dryRuns(store storeView) ([]dbos.WorkflowStatus, error) {
	var (
		runs []dbos.WorkflowStatus
		err  error
	)

	for _, prefix := range []string{runPrefix, passPrefix} {
		listed, listErr := store.List(dbos.WithFilterWorkflowIDPrefix(prefix), dbos.WithFilterName(itemName))
		runs, err = append(runs, listed...), errors.Join(err, listErr)
	}

	return runs, err
}

// dryLine is one line for a step: its number, its name, then its fake result or its error.
func dryLine(n int, step dbos.StepInfo) string {
	if step.Error != nil {
		return fmt.Sprintf("step %d %s: FAILED %s", n, step.StepName, model.Clip(step.Error.Error(), dryOutLimit, "..."))
	}

	text, ok := step.Output.(string)
	if !ok {
		text = fmt.Sprint(step.Output)
	}

	return fmt.Sprintf("step %d %s: %s", n, step.StepName, model.Clip(text, dryOutLimit, "..."))
}

// dryAgents ends every agent as done. It writes the output file of the request with one fixed value for each declared output (the verdict approve, the output open empty, any other output 0).
// The fixture of the run, when there is one, sets the outputs of a call by its key.
type dryAgents struct {
	script   *fixtureRun
	skills   []string
	declared *declaredSkills
}

// outputVerdict is the output of a review call that holds its verdict. verdictChanges is the verdict of a head that needs a commit.
// outputOpen is the output that holds the open findings of a review as text, empty when none is open.
// outputUncaused is the output that holds the reds a lane did not cause, as a JSON list.
// outputHold is the output that holds the note of a lane that needs the owner, empty when the lane needs none.
// outputFindings, outputResolved and outputWontfix are the outputs of the review ledger, each a JSON list.
const (
	outputVerdict  = "verdict"
	verdictChanges = "changes"
	outputOpen     = "open"
	outputUncaused = "uncaused"
	outputHold     = "hold"
	outputFindings = "findings"
	outputResolved = "resolved"
	outputWontfix  = "wontfix"
)

func (a dryAgents) Run(_ context.Context, request AgentRequest) (agent.Result, error) {
	a.declared.add(request.Skills)

	set, err := a.script.agentOutputs(request.Call, request.Outputs)
	if err != nil {
		return agent.Result{}, err
	}

	if len(request.Outputs) > 0 {
		raw, err := a.outputs(request, set)
		if err != nil {
			return agent.Result{}, err
		}

		if err := errors.Join(os.MkdirAll(filepath.Dir(request.OutputFile), dryDirMode), os.WriteFile(request.OutputFile, raw, dryFileMode)); err != nil {
			return agent.Result{}, fmt.Errorf("write the fake outputs: %w", err)
		}
	}

	return agent.Result{Outcome: agent.OutcomeExited, Session: "dry-session", Transcript: "/dry.jsonl", Text: "dry run: no agent ran", Skills: a.skills}, nil
}

// outputs is the content of the output file: one value for each declared output. It is the value that the fixture set, else for a typed output the example of its schema,
// else the base text of the dry run.
func (dryAgents) outputs(request AgentRequest, set map[string]json.RawMessage) ([]byte, error) {
	fields := make(map[string]json.RawMessage, len(request.Outputs))

	for _, name := range request.Outputs {
		value, err := dryValue(name, request.Shapes[name], set)
		if err != nil {
			return nil, err
		}

		fields[name] = value
	}

	return json.Marshal(fields)
}

// dryValue is the value of one declared output in a dry run. shape is the schema of a typed output, and empty for a name of the list form.
func dryValue(name string, shape json.RawMessage, set map[string]json.RawMessage) (json.RawMessage, error) {
	if value, named := set[name]; named {
		return emptyForNull(value, shape), nil
	}

	if len(shape) == 0 {
		return json.RawMessage(strconv.Quote(dryOutput(name))), nil
	}

	compiled, err := schema.Compile(shape)
	if err != nil {
		return nil, fmt.Errorf("the schema of the output %q: %w", name, err)
	}

	return compiled.Example(), nil
}

// emptyForNull gives the empty text for a null fixture value of an output of the list form, as a dry run did when every value was text. A typed output keeps its null.
func emptyForNull(value, shape json.RawMessage) json.RawMessage {
	if len(shape) == 0 && string(value) == "null" {
		return json.RawMessage(`""`)
	}

	return value
}

// dryOutput is the fixed value of a declared output in a dry run: a review approves with no open finding, a lane asks the owner nothing (an empty hold note), the reds a lane did not cause and the outputs of the review ledger are an empty list, and any other output holds the text 0.
// The text 0 reads as a count of none, so a workflow that reads a count from an output walks the path of an approved item.
func dryOutput(name string) string {
	switch name {
	case outputVerdict:
		return "approve"
	case outputOpen, outputHold:
		return ""
	case outputUncaused, outputFindings, outputResolved, outputWontfix:
		return "[]"
	}

	return "0"
}

// dryGate runs on the commit of the dry-run folder and passes. The fixture, when there is one, scripts a gate call by its key: a result with passed false is red, with one failed step.
// With void set, its first void runs give no verdict: the step is unknown.
type dryGate struct {
	dir, head string
	script    *fixtureRun
	void      int
	runs      *atomic.Int32
}

func newDryGate(dir, head string, script *fixtureRun) dryGate {
	return dryGate{dir: dir, head: head, script: script, runs: new(atomic.Int32)}
}

// State reads the commit of the dry-run folder, which no step of a dry run leaves dirty.
func (g dryGate) State(ctx context.Context, _, _ string) (string, gatepkg.State, error) {
	tree, err := dryGit(ctx, g.dir, []string{revParse, g.head + "^{tree}"})

	return g.dir, gatepkg.State{Head: g.head, Tree: tree, Clean: true}, err
}

func (dryGate) Key(context.Context, string, string, string, string, string) (GateKey, error) {
	return GateKey{}, nil
}

// Submit records the base in the plan of the job, as the host gate does. As a fetch of the base would, it points the remote branch of the base
// at the parent of the head, so the checks before review find a head that descends from the base.
func (g dryGate) Submit(ctx context.Context, _, _, _, base, _, _ string, _ model.Slot) (GateJob, error) {
	if base != "" {
		if _, err := dryGit(ctx, g.dir, []string{"update-ref", "refs/remotes/" + remoteName + "/" + base, g.head + "^"}); err != nil {
			return GateJob{}, err
		}
	}

	return GateJob{Plan: gatepkg.Plan{Base: base}}, nil
}

func (g dryGate) Run(ctx context.Context, _, _, _ string, job GateJob) (GateResult, error) {
	run := int(g.runs.Add(1))

	passed, err := g.script.gatePassed(job.Call)
	if err != nil {
		return GateResult{}, err
	}

	result := GateResult{Head: g.head, Tree: g.tree(ctx)}
	result.Passed, result.Steps = dryVerdict(passed, run <= g.void)

	return result, nil
}

// tree is the tree that the gate ran on: the tree of the head in the dry repository, so the fold of a merge makes the tree that the gate recorded.
// A head that the repository lacks has no tree, and the gate gives a fixed text.
func (g dryGate) tree(ctx context.Context) string {
	tree, err := dryGit(ctx, g.dir, []string{revParse, g.head + "^{tree}"})
	if err != nil {
		return dryTree
	}

	return tree
}

// dryVerdict is the verdict and the steps of one fake gate run. A void run gives no verdict, so its step is unknown. Any other run that does not pass fails its step.
func dryVerdict(passed, void bool) (bool, []GateStep) {
	status, code := passStatus, 0

	switch {
	case void:
		status, code = unknownStatus, gatepkg.NoCode
	case !passed:
		status, code = failStatus, 1
	}

	return status == passStatus, []GateStep{{Name: gatepkg.StepCommand, Status: status, RC: code}}
}

// dryWaits ends every wait and recv at once. The fixture gives the answer of a call; a call with no entry times out, or is refused when it has no deadline to time out on.
type dryWaits struct{ script *fixtureRun }

func (w dryWaits) Wait(label string, deadline bool) (heard, error) {
	return w.script.wait(label, deadline)
}

func (w dryWaits) Recv(label string) (envelope, bool, error) { return w.script.recv(label) }

type dryLogins struct{}

func (dryLogins) Pick(context.Context, string, string, []string, bool) (string, error) {
	return dryLogin, nil
}

func (dryLogins) Reset(context.Context, string, string) (time.Time, bool, error) {
	return time.Time{}, false, nil
}

// Headroom is false: a dry run holds the agents queue at its cap and adapts nothing.
func (dryLogins) Headroom(context.Context) bool { return false }

// Standing is room: a dry run never spends a window.
func (dryLogins) Standing(context.Context, string, string) (Standing, error) {
	return Standing{State: StandingRoom}, nil
}

type dryLifecycle struct{}

func (dryLifecycle) Owner(string) string { return dryOwner }

func (dryLifecycle) Claim(context.Context, string, string, string) (string, error) {
	return dryOwner, nil
}

func (dryLifecycle) Release(context.Context, string, string, string) error { return nil }

type dryBeats struct{}

func (dryBeats) Beat(context.Context, string, string) (string, error) { return "", nil }

func (dryBeats) Renewed(context.Context, string, string, string) (time.Time, error) {
	return time.Time{}, nil
}

// dryForge shows an open pull request at the dry-run commit.
type dryForge struct{ head string }

func (f dryForge) Pull(context.Context, string, string) (review.Standing, error) {
	return review.Standing{Number: dryPull, Head: f.head}, nil
}

func (dryForge) ClosingIssues(context.Context, string, string) ([]model.IssueRef, bool, error) {
	return nil, true, nil
}

// Comment shows a comment as posted on the dry-run pull request.
func (dryForge) Comment(context.Context, string, string, int, string, string) (int, error) {
	return dryPull, nil
}

// Review shows a review as posted on the dry-run pull request. The dry run reads no head, so it never shows a head that moved.
func (dryForge) Review(context.Context, string, string, int, ReviewRequest) (int, error) {
	return dryPull, nil
}

// Open shows the dry-run pull request as found, in no stack.
func (dryForge) Open(context.Context, string, string, OpenRequest) (OpenResult, error) {
	return OpenResult{Number: dryPull}, nil
}

// Push shows the head as pushed and writes nothing to the remote.
func (dryForge) Push(context.Context, string, string, string, string, string) error { return nil }

// Runs shows a repository with no workflow, so a dry sweep reads and writes no run.
func (dryForge) Runs(context.Context, string) (ciruns.Runs, error) { return dryActions{}, nil } //nolint:ireturn // the forge contract returns the runs side as its interface

// dryActions is the Actions side of a repository with no workflow.
type dryActions struct{}

func (dryActions) WorkflowRuns(context.Context, string, string) ([]model.WorkflowRun, error) {
	return nil, nil
}
func (dryActions) BranchTip(context.Context, string) (string, error) { return "", nil }
func (dryActions) CancelRun(context.Context, int64) error            { return nil }
func (dryActions) RerunRun(context.Context, int64) error             { return nil }
func (dryActions) ActiveWorkflows(context.Context) (int, error)      { return 0, nil }

// FetchPull shows the head of the pull request as fetched: the dry run has no remote, so the head is the head of the dry forge.
func (f dryForge) FetchPull(context.Context, string, string, int) (string, error) { return f.head, nil }

// PushTag shows the tag as pushed and writes nothing to the remote.
func (dryForge) PushTag(context.Context, string, string, string, string) error { return nil }

// History shows an item with no earlier pull request.
func (dryForge) History(context.Context, string, string) ([]model.PriorPull, error) {
	return nil, nil
}

// Comments shows a conversation with no comment. A dry run takes the answer of a wait from its fixture and reads no comment.
func (dryForge) Comments(context.Context, string, int) ([]model.Comment, error) {
	return nil, nil
}

// Login shows the account that the dry run posts as.
func (dryForge) Login(context.Context, string) (string, error) { return dryLogin, nil }

// dryRounds shows every forge write of a round as done and writes nothing: the trunk is current, a landing lands, a cut is done, the integration pull request is the open dry-run
// pull request and a take passes.
type dryRounds struct{}

// BaseRules passes each base: a dry run has no rules to read.
func (dryRounds) BaseRules(context.Context, string, string, string) error { return nil }

func (dryRounds) Sync(context.Context, string, roundsync.Request) (roundsync.Result, error) {
	return roundsync.Result{State: roundsync.Current}, nil
}

func (dryRounds) Land(_ context.Context, _ string, req roundsync.LandRequest) (roundsync.Result, error) {
	return roundsync.Result{State: roundsync.Landed, PR: req.PR, Head: req.Head, BaseTip: req.BaseTip}, nil
}

func (dryRounds) Cut(context.Context, string, roundcut.Request) (roundcut.Result, error) {
	return roundcut.Result{Stop: roundcut.Done}, nil
}

func (dryRounds) Integrate(context.Context, string, roundintegration.Request) (roundintegration.Result, error) {
	return roundintegration.Result{PR: dryPull, State: roundintegration.StateOpen}, nil
}

func (dryRounds) Take(context.Context, string, TakeRequest) (takeover.Result, error) {
	return takeover.Result{}, nil
}

type dryTrees struct{ dir string }

func (t dryTrees) WithTree(_ context.Context, _, _ string, fn func(string)) error {
	fn(t.dir)

	return nil
}

// Heads reads the branches of the bare remote that the dry run made, with no global or system git config.
func (t dryTrees) Heads(ctx context.Context, _ string) (string, error) {
	return dryGit(ctx, t.dir, []string{"ls-remote", "--heads", remoteName})
}

// RemoteHeads is Heads: a dry run has no lock.
func (t dryTrees) RemoteHeads(ctx context.Context, project string) (string, error) {
	return t.Heads(ctx, project)
}

// Holds says that the run starts with each branch: a dry run stops on no branch of its own remote.
func (dryTrees) Holds(context.Context, string, string, string, string) (bool, error) {
	return true, nil
}

func (t dryTrees) Ensure(context.Context, string, string, string, string) (string, error) {
	return t.dir, nil
}

// Refresh fetches nothing: the clone of a dry run is new.
func (dryTrees) Refresh(context.Context, string, string, string) error { return nil }

// FromBase returns no name: no agent of a dry run changes a file.
func (dryTrees) FromBase(context.Context, string, string, string, string, string, []string) ([]string, error) {
	return nil, nil
}

// Identity gives the dry run no identity: its clone is a temporary one.
func (dryTrees) Identity(context.Context, string) agent.GitIdentity { return agent.GitIdentity{} }

// IdentityFile gives no file: the dry run stops for no identity.
func (dryTrees) IdentityFile(string) string { return "" }

// Git runs git in the folder of the dry run with no global or system git config.
func (dryTrees) Git(dir string) proc.Runner { //nolint:ireturn // the trees contract returns the interface
	return dryRunner(dir)
}

// dryRunner is the git runner of the dry run: the folder is a temporary one that the dry run made. Like every runner of gitexec, it reads no global or system git config.
// Each commit has the time of the dry run, so two dry runs print the same commit ids.
func dryRunner(dir string) gitexec.Runner {
	at := dryNow().Format(time.RFC3339)
	runner := gitexec.New(dir, 0)
	runner.Env = []string{"GIT_AUTHOR_DATE=" + at, "GIT_COMMITTER_DATE=" + at}

	return runner
}

// dryCommands runs no program: a command call gives the dry answer that the module of its slot class declares, and exits with code 0 and prints nothing when no module owns the class.
// With remote set, a call with a host is refused when its program needs code that the job does not get.
type dryCommands struct {
	registry step.Registry
	remote   bool
}

func (c dryCommands) Run(_ context.Context, request CommandRequest) (CommandOutput, error) {
	if c.remote && request.Host != "" && request.At == "" {
		if err := needsCode(request.Run); err != nil {
			return CommandOutput{}, err
		}
	}

	answer, _ := c.registry.DryAnswer(request.SlotClass)

	return CommandOutput{Stdout: answer.Stdout, Stderr: answer.Stderr, RC: answer.RC}, nil
}

// HostJobs gives no runner: a dry run starts no host job.
func (dryCommands) HostJobs() HostJobRunner { return nil } //nolint:ireturn // the commands contract of the engine returns the interface

// drySlots gives every slot class one slot on a fake host, so a command call with `slots` runs its fake program like any other call of a dry run.
func drySlots(_, cluster, _ string) (SlotGrant, error) {
	return SlotGrant{Host: cluster, Count: 1}, nil
}

// drySkillLine gives every runner a line that loads a skill, so a step with the skill keyword runs its fake agent like any other call of a dry run.
func drySkillLine(_, skill string) string {
	return "/dry-skills:" + skill
}

type dryItems struct{ item string }

func (i dryItems) Fields(context.Context, string, string) (map[string]string, error) {
	return map[string]string{"id": i.item, titleKeyword: "a dry-run item", bodyKeyword: "P0\tno tracker was read\tno body", severityField: string(model.SeverityUnknown)}, nil
}

// dryReader reads nothing from the tracker: an item has no comments and no parent.
type dryReader struct{}

func (dryReader) Comments(context.Context, string, string) ([]model.ItemComment, error) {
	return nil, nil
}

func (dryReader) Parent(context.Context, string, string) (string, error) { return "", nil }

// dryWriter accepts every write to the tracker and keeps none.
type dryWriter struct{}

func (dryWriter) Create(context.Context, string, string, trackerstore.NewItem) (string, bool, error) {
	return "dry-1", true, nil
}

func (dryWriter) SetStatus(context.Context, string, string, trackerstore.Status) error { return nil }

func (dryWriter) Comment(context.Context, string, string, string, string) error { return nil }

// dryPreflight finds the pull request as the owner left it.
type dryPreflight struct{}

func (dryPreflight) Preflight(context.Context, string, string, preflight.Request, bool) (preflight.Result, error) {
	return preflight.Result{Stop: preflight.Unchanged, Summary: "dry run"}, nil
}

// ReadPull finds no pull request, so the claim stops of a dry run pass.
func (dryPreflight) ReadPull(context.Context, string, string, bool) (model.PullFacts, error) {
	return model.PullFacts{}, nil
}

// IssueAssignees finds an issue that nobody holds.
func (dryPreflight) IssueAssignees(context.Context, string, string, int) ([]string, error) {
	return nil, nil
}

// IssueAuthor finds no issue, so the start of a dry run reads no forge and refuses nothing.
func (dryPreflight) IssueAuthor(context.Context, string, string) (model.Authored, error) {
	return model.Authored{}, nil
}

// PullAuthor finds a pull request of the owner, so a dry run shows each fetch and each batch and reads no forge.
func (dryPreflight) PullAuthor(_ context.Context, _, _ string, pr int) (model.Authored, error) {
	return model.Authored{Number: max(pr, 1), Association: model.AssociationOwner}, nil
}

// SameItem keys items as their text: the dry run reads no tracker.
func (dryPreflight) SameItem(_, a, b string) (bool, error) { return a == b, nil }

// Feedback shows an item with no pull request, so the review has no thread and no review.
func (dryForge) Feedback(context.Context, string, string, int) (PullFeedback, error) {
	return PullFeedback{}, nil
}

// Checks shows the dry-run pull request with one counted check, named ci, that passed. The dry run reads no forge.
func (dryForge) Checks(context.Context, string, string, int) (PullChecks, error) {
	return PullChecks{Number: dryPull, Rows: []model.Check{{Name: "ci", Bucket: model.CheckPass, State: "SUCCESS"}}}, nil
}

// Edit shows the text of the call as written on the dry-run pull request and writes nothing.
func (dryForge) Edit(_ context.Context, _, _ string, req EditRequest) (EditResult, error) {
	return EditResult{Number: dryPull, Changed: true, Title: req.Title, Body: req.Body}, nil
}

// Tag shows the labels and the milestone of the call as written on the dry-run pull request and writes nothing.
func (dryForge) Tag(_ context.Context, _, _ string, req TagRequest) (TagResult, error) {
	return TagResult{Number: dryPull, Changed: true, Labels: slices.Clone(req.Add), Milestone: req.Milestone, Added: slices.Clone(req.Add), Removed: slices.Clone(req.Remove)}, nil
}

// ResolveThread shows a thread as resolved by this call on the dry-run pull request and writes nothing.
func (dryForge) ResolveThread(context.Context, string, string, int, string) (int, bool, error) {
	return dryPull, true, nil
}
