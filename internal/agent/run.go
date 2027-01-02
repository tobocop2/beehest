package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tobocop2/beehest/internal/fstree"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// Outcome says how an agent run ended.
type Outcome string

// The ways an agent run ends.
const (
	OutcomeExited     Outcome = "exited"
	OutcomeTimedOut   Outcome = "timed-out"
	OutcomeIdle       Outcome = "idle"
	OutcomeCancelled  Outcome = "cancelled" //nolint:misspell // the same spelling as the note proc prints
	OutcomeNotStarted Outcome = "not-started"
	// OutcomeTurnCap and OutcomeBudgetCap mean the run stopped at the cap of turns or of dollars. The caller sets them from the result line of the CLI.
	// A profile without a turn flag gets OutcomeTurnCap from the runner, when the run starts more shell calls than the cap.
	// A profile with StreamsCost gets OutcomeBudgetCap from the runner when the dollars on the output pass the cap, and also when a capped run reports no dollars.
	// A cap crossed on the last line (read after the process exited) ends the run as OutcomeBudgetCap too.
	OutcomeTurnCap   Outcome = "turn-cap"
	OutcomeBudgetCap Outcome = "budget-cap"
	// OutcomeContextCap means the context of the run reached Spec.MaxContextPercent of Spec.ContextWindow, and the runner stopped the run.
	OutcomeContextCap Outcome = "context-cap"
	// OutcomeLimited means a provider limit (see LimitKind) refused more work, and Result.Limit says which. The caller sets it from the
	// output of the CLI, whatever the exit code.
	OutcomeLimited Outcome = "limited"
)

const (
	// floatBits is the bit size of a dollar amount in a flag.
	floatBits = 64
	// runDirMode and launchFileMode are the modes of the folders and the files that a launch writes.
	runDirMode     = 0o700
	launchFileMode = 0o600
	// promptFileName is the file of PromptFile in the run folder.
	promptFileName = "beehest-prompt.txt"
	// shortTemp is the folder that holds the folder of the user for the temporary folders of sandboxed runs, and tempPrefix starts its name. A short path
	// keeps the socket paths of the shell under the limit of 104 bytes on macOS, and the path of the CLI home under the limit of cliTempLimit.
	shortTemp  = "/tmp"
	tempPrefix = "b"
	// usageTempPrefix starts the name of the folder of the user for the temporary folders of usage reads, which is not the folder of the runs.
	usageTempPrefix = "u"
	// cliTempLimit is the longest <temporary folder>/claude-<uid> that the CLI keeps as the TMPDIR of the shell. Over it, the CLI sets /tmp/claude-<uid>.
	cliTempLimit = 44
)

// userTempName is the name of the folder of the user in the root of the temporary folders. The uid is in base 36 to keep the path short.
func userTempName(uid int) string { return tempPrefix + strconv.FormatInt(int64(uid), 36) }

// StepTemps is the folder of the user that holds the temporary folders of the sandboxed runs.
func StepTemps() string { return filepath.Join(shortTemp, userTempName(os.Getuid())) }

// UsageTempRoot is the folder of the user in root (the zero value is /tmp) that holds the temporary folders of usage reads. A usage read keeps its own folder, so the
// runs, which share one set of folders, never remove the folder of a read that is live.
func UsageTempRoot(root string) string {
	return filepath.Join(cmp.Or(root, shortTemp), usageTempPrefix+strconv.FormatInt(int64(os.Getuid()), 36))
}

// MakeTemp makes a new temporary folder in userRoot, with mode 0700, and returns it with the function that removes it. A nil folders keeps every folder of a live process.
func MakeTemp(userRoot string, folders *fstree.Folders) (string, func(), error) {
	temp, err := folders.Make(userRoot)
	if err != nil {
		return "", nil, err
	}

	return temp, func() { _ = fstree.Remove(temp) }, nil //nolint:errcheck // the run is over; a folder left behind does not change its result
}

var (
	errTotalTimeout = errors.New("total timeout")
	errIdleTimeout  = errors.New("idle timeout")
	errTurnCap      = errors.New("turn cap")
	errBudgetCap    = errors.New("budget cap")
	errContextCap   = errors.New("context cap")
)

// Spec describes one agent run. A zero Timeout or IdleTimeout means no limit of that kind.
// OnStart, when set, receives the pid and the scope of each process that the run starts and keeps, as soon as it runs: each server of the CLI, then the agent.
// Each one leads a process group of its own. The scope is empty for a process that runs in none.
// A non-empty Model or Resume adds the model flag or the resume flag of the profile; a profile without that flag refuses the run.
// A nil Adapter means the agent of the runner has no adapter, and the run does not start.
type Spec struct {
	Adapter Adapter
	Runner  model.Runner
	Dir     string
	Prompt  string
	Env     map[string]string
	Token   string
	// Redact is the redactor of the engine. The output of the run passes it after the token of the run.
	Redact      func(string) string
	Timeout     time.Duration
	IdleTimeout time.Duration
	Model       string
	Resume      string
	// MaxTurns and MaxBudget cap one run. 0 means no cap. A profile without the cost flag refuses a set MaxBudget, unless it sets StreamsCost:
	// the runner then sums the dollars on the output and ends the run with OutcomeBudgetCap when the sum passes MaxBudget. That run can pass the cap by the cost of one step.
	// A profile without the turn flag has no turns of its own: the runner counts the shell calls of the run, and a call past MaxTurns ends the run with OutcomeTurnCap.
	MaxTurns  int
	MaxBudget float64
	// MaxContextPercent and ContextWindow cap the context of one run: the runner ends it with OutcomeContextCap on the first line whose context figure
	// (Seen.Context) is at or past MaxContextPercent percent of ContextWindow tokens. 0 in either means no cap. An adapter that reports no figure never reaches it.
	MaxContextPercent int
	ContextWindow     int64
	Log               io.Writer
	OnStart           func(pid int, scope string)
	// OnReplaced, when set, receives the pid of each server that OnStart got and that the run stopped because its port was in use.
	// A server whose scope did not stop is not reported.
	OnReplaced func(pid int)
	// OnStop, when set, is called once when the CLI is told to stop: at a limit, at a cap or at the end of the context of the caller. A run that ends on its own never calls it.
	OnStop func()
	// BeforeStart, when set, runs after every check that can refuse the run and just before the CLI starts. A refused run never calls it.
	// The note it returns is added to the result of the run. Its time does not count against Timeout: the total limit starts again after it.
	BeforeStart func(ctx context.Context) string
	// Traceparent, when set, is the W3C TRACEPARENT that the CLI gets, with the OpenTelemetry export variables of Env (exportNames). No other trace or telemetry variable reaches the CLI.
	Traceparent string
	// NoEdits, when set, leaves out the arguments of the profile that let the CLI edit files (Profile.EditArgs) and adds the ones that turn editing off
	// (Profile.NoEditArgs). The launch gets it too, as LaunchInput.Edits.
	NoEdits bool
	// Subagents, when set, leaves the subagent tools of the CLI on. The launch takes them away from every other run (LaunchInput.Subagents).
	Subagents bool
	// Sandbox, when set, confines the shell of the run by the plan. The run does not start if the adapter has no sandbox, the system is Windows or the CLI is too old.
	// The environment of the CLI then holds no proxy variable and no agent socket, and git reads no global or system config.
	Sandbox *SandboxPlan
	// Enforcer is the enforcer that runs the whole CLI of a run with a Sandbox when the profile sets Confine or OuterOS. A run of a profile with Confine that has none
	// does not start; a run of a profile with OuterOS that has none runs under the sandbox of the CLI alone.
	Enforcer sandbox.Enforcer
	// Write lists the files outside the work folder that the file tools of the run may read and write, each by its exact path: the output file of the step.
	// Every launch opens them, with or without a sandbox. In a sandbox the shell may write them too.
	Write []string
	// Talk, when set, gives the run the messages of the people who follow it. A nil Talk starts the CLI with the prompt alone.
	Talk *Talk
	// Skills lists the folder of each skill that the agent may load, and the name of the folder is the name of the skill. The adapter copies each one into the
	// run folder, so a run with or without a sandbox loads these skills. A folder here holds no symbolic link: the engine refuses one.
	Skills []string
	// ConfigFolder is the config folder that the CLI reads: the config_dir of the runner, else the default folder of the CLI. The caller resolves it.
	// The run does not start when it is not a folder.
	ConfigFolder string
	// Scope, when set, is the name of the systemd user scope that the CLI runs in, outside the enforcer when the run has one. The run stops the scope after the CLI exits,
	// so no process that the run started stays, also one that called setsid. An empty Scope starts no scope. The run does not start when the scope cannot start.
	Scope string
	// hidden holds the values of the config files of the CLI that the error output must not keep (withHidden), and echo marks where the CLI starts to print its config.
	hidden []string
	echo   *Echo
}

// Result is what a run left behind. Stderr is the redacted tail of the error stream.
// Session, Transcript, Text, Skills and Violations describe the finished session: its id, the path of its transcript, its last message, the skills it called
// and one line for each violation of the caller. The Runner leaves them empty. The caller that owns the Adapter fills them from the output lines.
// Spend is the cost of the run, filled the same way: the cost that the CLI reported on its result line, or an estimate from the tokens, or the mark
// that the cost is unknown.
// Streamed is the sum of the dollars that single output lines reported (Seen.Spent), which the runner adds for a profile with StreamsCost, and 0 for any other.
// The runner is the one reader of those dollars; the caller takes Streamed and does not read Seen.Spent itself.
// Limit is the provider limit of a run that ended as OutcomeLimited, and nil for any other run. The caller fills it from the output lines, as Session.
// Resumed is true for a run that resumed the session of a lost run. The caller that chose to resume sets it.
// KeptFirst is true when the work of the run ended well and the turn for a later message did not: the first result line of the output is then the end of the run.
type Result struct {
	Spend
	Streamed float64
	// Closing says what a run that beehest stopped wrote about its cost after the stop.
	Closing Closing
	// ReportedAfterStop is the dollars that the CLI wrote after beehest stopped the run. Spend marks them as an estimate.
	ReportedAfterStop float64
	Outcome           Outcome
	ExitCode          int
	Stderr            string
	Note              string
	Session           string
	Transcript        string
	Text              string
	// AnswerFile is the output file that the last line of Text fills (Launch.AnswerFile). The runner sets it, and the caller writes Answer to it after it sets Text.
	AnswerFile string
	Skills     []string
	Violations []string
	// Denials lists the tool calls of the run that the permission check of the CLI refused, as its result line reports them. The caller sets it.
	Denials []Denial
	Limit   *Limit
	Resumed bool

	KeptFirst bool
}

// AddNote returns the result with note joined after its Note, as joinNotes joins them.
func (r Result) AddNote(note string) Result {
	r.Note = joinNotes(r.Note, note)

	return r
}

// joinNotes joins the notes by "; ". An empty note adds no separator.
func joinNotes(notes ...string) string {
	return strings.Join(slices.DeleteFunc(notes, func(s string) bool { return s == "" }), "; ")
}

// Timer is the part of time.Timer that the timers of a run use.
type Timer interface {
	Reset(d time.Duration) bool
	Stop() bool
}

// Runner starts agent CLIs. AfterFunc starts the idle timer, the total timer and the timers of the watch for an answer; the zero value uses time.AfterFunc.
// Version reads the version of a CLI before a sandboxed run, and OS names the operating system. Their zero values run the CLI with --version and use this system.
// A zero Version runs the CLI under the enforcer of its step, with a plan that has no network, when the step has one. An enforcer that ignores the network of its plan, as bubblewrap does, leaves it open. A Version that is set replaces the whole read.
// Version gets the words that start the CLI (the prefix of the launch, then the CLI) and adds --version itself.
// Temp is the folder in which a sandboxed run gets its own temporary folder; the zero value is /tmp.
// Folders is the set of the temporary folders that this process made. The runners of one process share one. A runner with none keeps every folder of a live pid, this process included.
type Runner struct {
	AfterFunc func(d time.Duration, fire func()) Timer
	Version   func(ctx context.Context, command, env []string) (string, error)
	OS        string
	Temp      string
	Folders   *fstree.Folders
}

// Run starts the agent, gives it the prompt the way that the launch says (Launch.Prompt) and copies redacted stdout lines to Spec.Log.
// The agent runs in its own process group, which dies on a timeout, a cancel or the end of the run.
func (r Runner) Run(ctx context.Context, spec Spec) Result {
	p, refusal := prepare(spec, cmp.Or(r.OS, hostOS()))
	if refusal != "" {
		return Result{Outcome: OutcomeNotStarted, Note: refusal}
	}

	owner := ctx.Err // non-nil once the caller ends the run: a cancel, a stop of the engine or the end of a claim

	ctx, cancel, end := stoppable(ctx, spec.OnStop)
	defer end()

	after := r.after()

	total := startTotalTimeout(totalLimit(spec, p), after, cancel)
	defer total.stop()

	idle := newIdleTimer(spec.IdleTimeout, after, cancel)
	defer idle.stop()

	result := execute(ctx, spec, p, timers{idle, total, newAnswerWatch(spec, after, cancel), owner}, r.Version, tempPlace{cmp.Or(r.Temp, shortTemp), r.Folders})

	return result.AddNote(timeLimitNote(result.Outcome, context.Cause(ctx), total.limit, spec.IdleTimeout))
}

// stoppable returns a context with its cancel, which calls onStop when it ends before end. end ends the context of a run that is over.
func stoppable(ctx context.Context, onStop func()) (stopped context.Context, cancel context.CancelCauseFunc, end func()) {
	stopped, cancel = context.WithCancelCause(ctx)
	if onStop == nil {
		return stopped, cancel, func() { cancel(nil) }
	}

	forget := context.AfterFunc(stopped, onStop)

	return stopped, cancel, func() {
		forget()
		cancel(nil)
	}
}

// totalLimit returns the total limit of the run, or 0 for none. The default of the profile ends a CLI that hangs. The idle limit of a spec does that too, and
// it does not end a run that still works, so a spec with an idle limit gets no default.
func totalLimit(spec Spec, p Profile) time.Duration {
	if spec.IdleTimeout > 0 {
		return spec.Timeout
	}

	return cmp.Or(spec.Timeout, p.DefaultTimeout)
}

// timeLimitNote names the limit that ended a run, its value and the setting that raises it, or is empty for a run that neither limit of the runner ended.
func timeLimitNote(outcome Outcome, cause error, total, idle time.Duration) string {
	switch {
	case outcome == OutcomeTimedOut && errors.Is(cause, errTotalTimeout):
		return fmt.Sprintf("the run reached its total limit of %s. To give the step more time, set a longer timeout. "+
			"To end it only when it prints nothing for a time, set idle_timeout and no timeout", total)
	case outcome == OutcomeIdle:
		return fmt.Sprintf("the run printed nothing for %s, its idle limit. To give the step more time, set a longer idle_timeout", idle)
	}

	return ""
}

// after returns the timer function of the runner, or the one of the standard library when the runner sets none.
func (r Runner) after() func(time.Duration, func()) Timer {
	if r.AfterFunc != nil {
		return r.AfterFunc
	}

	return func(d time.Duration, fire func()) Timer { return time.AfterFunc(d, fire) }
}

func prepare(spec Spec, goos string) (Profile, string) {
	if spec.Adapter == nil {
		return Profile{}, fmt.Sprintf("agent %q cannot be started yet. Set the runner to agent claude.", spec.Runner.Agent)
	}

	p := spec.Adapter.Profile()

	if problem := optionProblem(spec, p); problem != "" {
		return p, problem
	}

	if problem := sandboxProblem(spec, p, goos); problem != "" {
		return p, problem
	}

	if info, err := os.Stat(spec.ConfigFolder); err != nil || !info.IsDir() {
		return p, fmt.Sprintf("the config folder %q of runner %s is not a folder, so %s is not started. Log in to the runner, or set config_dir.",
			spec.ConfigFolder, spec.Runner.Name, p.Binary)
	}

	return p, ""
}

// optionProblem says why the profile cannot set an option that the spec asks for, or returns "" when it can set each one.
func optionProblem(spec Spec, p Profile) string {
	if spec.Model != "" && p.ModelFlag == "" {
		return fmt.Sprintf("%s has no option to set a model, so model %q is not used. Remove the model from the step.", p.Binary, spec.Model)
	}

	if spec.Resume != "" && p.Resume == nil {
		return p.Binary + " has no option to resume a session, so the run does not start. Remove resume from the step."
	}

	if spec.MaxBudget > 0 && !p.CapsCost() {
		return p.Binary + " has no option to cap the cost, so the run does not start. " + StepCapAdvice
	}

	return cmp.Or(modelServerProblem(spec, p), subagentProblem(spec, p))
}

// subagentProblem says why the spec cannot have subagents, or returns "" when it can: a subagent of the CLI could edit files in a run that may not.
func subagentProblem(spec Spec, p Profile) string {
	if !spec.NoEdits || !spec.Subagents || !p.SubagentsEdit {
		return ""
	}

	return "a subagent of " + p.Binary + " can edit files in a step with edits = False, so the run does not start. Remove subagents = True or edits = False from the step."
}

// totalTimer cancels the run when the total limit passes. A run with no limit has no timer.
type totalTimer struct {
	limit time.Duration
	timer Timer
}

// startTotalTimeout starts the total timer of the run.
func startTotalTimeout(limit time.Duration, after func(time.Duration, func()) Timer, cancel context.CancelCauseFunc) *totalTimer {
	if limit <= 0 {
		return &totalTimer{}
	}

	return &totalTimer{limit: limit, timer: after(limit, func() { cancel(errTotalTimeout) })}
}

// stop stops the timer.
func (t *totalTimer) stop() {
	if t.timer != nil {
		t.timer.Stop()
	}
}

// restart starts the timer again with the whole limit.
func (t *totalTimer) restart() {
	if t.timer != nil {
		t.timer.Reset(t.limit)
	}
}

// timers are the idle timer, the total timer and the watch for an answer of one run, and the error of the context of its caller.
type timers struct {
	idle   *idleTimer
	total  *totalTimer
	answer *answerWatch
	owner  func() error
}

func execute(ctx context.Context, spec Spec, p Profile, clock timers, version versionOf, where tempPlace) Result {
	runDir, err := os.MkdirTemp("", "beehest-run-") // mode 0700
	if err != nil {
		return Result{Outcome: OutcomeNotStarted, Note: fmt.Sprintf("cannot make the run folder for %s: %v", p.Binary, err)}
	}

	defer os.RemoveAll(runDir)

	spec, remove, problem := withTemp(spec, p.Binary, where)
	if problem != "" {
		return Result{Outcome: OutcomeNotStarted, Note: problem}
	}

	defer remove()

	return launchRun(ctx, spec, p, runDir, clock, version)
}

// tempPlace is where a sandboxed run makes its temporary folder: the root of the folders of the users, and the set of the folders that this process made.
type tempPlace struct {
	root    string
	folders *fstree.Folders
}

// withTemp returns the spec with a new temporary folder in root for its sandbox, and the function that removes the folder. A spec with no sandbox gets no folder.
// It returns why it cannot make the folder, or "".
func withTemp(spec Spec, binary string, where tempPlace) (Spec, func(), string) {
	root := where.root

	if spec.Sandbox == nil {
		return spec, func() {}, ""
	}

	temp, remove, err := MakeTemp(filepath.Join(root, userTempName(os.Getuid())), where.folders)
	if err != nil {
		return spec, nil, fmt.Sprintf("cannot make the temporary folder for %s in %s: %v", binary, root, err)
	}

	plan := *spec.Sandbox
	plan.Temp, spec.Sandbox = temp, &plan

	return spec, remove, ""
}

// prepared returns the spec with what its error output must not keep, the launch of the run and the words of its command, or why the run cannot start.
func prepared(spec Spec, p Profile, runDir string) (Spec, Launch, []string, string) {
	launch, words, problem := launchWords(spec, p, runDir)
	if problem != "" {
		return spec, launch, words, problem
	}

	spec, problem = withHidden(spec, p)

	return spec, launch, words, problem
}

// launchRun writes the files of the launch into runDir, starts the CLI with the arguments and the variables of the launch, and waits for it.
func launchRun(ctx context.Context, spec Spec, p Profile, runDir string, clock timers, version versionOf) Result {
	spec, launch, words, problem := prepared(spec, p, runDir)
	if problem != "" {
		return Result{Outcome: OutcomeNotStarted, Note: problem}
	}

	talk, spec := newTalker(ctx, spec, p, launch)
	// The commands of the run are built under this context, so each enforcer gives the CLI the soft stop.
	report, ctx := newStopReport(ctx, clock.owner, spec.Adapter)

	cmd, s, problem := commandAndServer(ctx, spec, p, launch, runDir, words, version, &net.ListenConfig{})
	if problem == "" {
		problem = talk.attach(cmd, os.Pipe)
	}

	if problem != "" {
		return Result{Outcome: OutcomeNotStarted, Note: problem}
	}

	note := beforeStart(ctx, spec, clock.total)

	return runCommand(ctx, spec, cmd, starterOf(spec, p, cmd, runDir, s, clock.answer.served), clock, talk, report).AddNote(note).fills(launch.AnswerFile)
}

// commandAndServer reads the version of the CLI, picks the port of its server when the version runs with one, and returns the command of the run with that server.
// lc opens the listeners that pick the ports. It returns why the run cannot start, or "".
func commandAndServer(ctx context.Context, spec Spec, p Profile, launch Launch, runDir string, words []string, version versionOf, lc *net.ListenConfig) (*exec.Cmd, serving, string) {
	env := envFor(spec, p, launch.Env, loginOf(spec, p))

	problem, printed := versionProblem(ctx, spec, p, words, env, versionReader(version, spec, p, words[0], runDir))
	if problem != "" {
		return nil, serving{}, problem
	}

	s, problem := serverPort(ctx, p, printed, words, lc)
	if problem != "" {
		return nil, serving{}, problem
	}

	cmd, problem := commandOf(ctx, spec, launch, runDir, words, argsOf(spec, p, launch, attachArgs(s.server, s.port)), withPassword(env, s))

	return cmd, s, problem
}

// serverPort returns the server of the run with the words that start the CLI and the loopback port that the server listens on, or a zero port when the version
// of the CLI runs with no server. lc opens the listeners that pick the ports. It returns why no port could be picked, or "".
func serverPort(ctx context.Context, p Profile, printed string, words []string, lc *net.ListenConfig) (serving, string) {
	if !servedBy(p, printed) {
		return serving{words: words}, ""
	}

	port, err := freePort(ctx, lc)
	if err != nil {
		return serving{}, err.Error()
	}

	return serving{server: p.Server, words: words, port: port, lc: lc}, ""
}

// attachArgs returns the arguments that run the step through the server on port, or none when the run has no server.
func attachArgs(server Server, port int) []string {
	if port == 0 {
		return nil
	}

	return server.Attach(loopbackURL(port))
}

// starterOf returns the starter of the run: startOf, or for a run with a server (a port in s) the starter that starts the server first and gives onServed the
// ask of that server.
func starterOf(spec Spec, p Profile, cmd *exec.Cmd, runDir string, s serving, onServed func(open func(context.Context) ([]string, error))) starter {
	if s.port == 0 {
		return startOf(spec, p, cmd, runDir, s.words)
	}

	s.c, s.confined = confinedBy(spec, p, cmd.Path, runDir)
	s.c.scope, s.model, s.onStart, s.onReplaced = spec.Scope, spec.Model, spec.OnStart, spec.OnReplaced
	s.onServed = onServed

	if s.confined {
		s.temp, s.root = spec.Sandbox.Temp, runDir
	}

	if s.confined && p.Confine {
		s.c.login = loginFill{folder: loginFolder(spec), shared: spec.ConfigFolder, seed: p.Seed}
	}

	return s.start
}

// launchWords returns the launch of the run and the words that start the CLI. It finds the programs first, then writes the files of the launch into runDir.
// It returns why it cannot, or "".
func launchWords(spec Spec, p Profile, runDir string) (Launch, []string, string) {
	launch := launchOf(spec, runDir)

	words, problem := commandWords(launch.Prefix, spec.Env["PATH"], p.Binary)
	if problem = cmp.Or(launch.Refusal, problem); problem != "" {
		return Launch{}, nil, problem
	}

	return launch, words, cmp.Or(writeFiles(runDir, launch.Files), copyFolders(runDir, launch.Copies), fillLogin(spec, launch))
}

// fillLogin writes the login files and the login copies of the launch into the login folder of a confined run. It returns why it cannot, or "".
func fillLogin(spec Spec, launch Launch) string {
	if len(launch.LoginCopies) == 0 && len(launch.LoginFiles) == 0 {
		return ""
	}

	folder := loginFolder(spec)

	return cmp.Or(copyFolders(folder, launch.LoginCopies), writeFiles(folder, launch.LoginFiles))
}

// commandOf returns the command of the run with the environment env: the words that start the CLI, then the arguments, with the prompt and its end
// (Launch.PromptEnd) in the place that the launch names. It returns why it cannot, or "".
func commandOf(ctx context.Context, spec Spec, launch Launch, runDir string, words, args, env []string) (*exec.Cmd, string) {
	stdin, args, problem := placePrompt(spec.Prompt+launch.PromptEnd, launch.Prompt, runDir, args)
	if problem != "" {
		return nil, problem
	}

	cmd := proc.GroupCommand(ctx, words[0], slices.Concat(words[1:], args), spec.Dir)
	cmd.Env, cmd.Stdin = env, stdin

	return cmd, ""
}

// placePrompt returns the standard input of the run and the arguments of the run with the prompt in the place that the mode names. Only PromptStdin has an
// input. The file of PromptFile is promptFileName in runDir, with mode 0600, and the run removes runDir. It returns why it cannot, or "".
func placePrompt(prompt string, mode PromptMode, runDir string, args []string) (io.Reader, []string, string) {
	switch mode {
	case PromptStdin:
		return strings.NewReader(prompt), args, ""
	case PromptArgument:
		return nil, append(args, prompt), ""
	case PromptFile:
		path := filepath.Join(runDir, promptFileName)

		if err := os.WriteFile(path, []byte(prompt), launchFileMode); err != nil {
			return nil, nil, fmt.Sprintf("cannot write the prompt file in the run folder, so the run does not start: %v", err)
		}

		return nil, append(args, path), ""
	default:
		return nil, nil, fmt.Sprintf("the launch of the agent has the unknown prompt mode %d, so the run does not start.", mode)
	}
}

// commandWords returns the words that start the CLI. With no prefix it is the CLI, found on PATH. With a prefix it is the first word of the prefix, found on
// PATH, then the other words, then the name of the CLI, which the program of the prefix finds. It returns why a program is not installed, or "".
func commandWords(prefix []string, path, cli string) ([]string, string) {
	if len(prefix) == 0 {
		program, err := proc.LookPath(cli, path)
		if err != nil {
			return nil, cli + " is not installed. Install it and put it on PATH."
		}

		return []string{program}, ""
	}

	program, err := proc.LookPath(prefix[0], path)
	if err != nil {
		return nil, prefix[0] + " is not installed, and the launch of the agent puts it before the CLI. Install it and put it on PATH."
	}

	return slices.Concat([]string{program}, prefix[1:], []string{cli}), ""
}

// beforeStart runs the BeforeStart function of the spec and returns its note, or "" when the spec sets none. The total timer stops while it runs and
// starts again with the whole limit after it, so the time it takes does not count against the run.
func beforeStart(ctx context.Context, spec Spec, total *totalTimer) string {
	if spec.BeforeStart == nil {
		return ""
	}

	total.stop()
	defer total.restart()

	return spec.BeforeStart(ctx)
}

// runCommand starts the command with start, waits for it and returns what it left. A command that did not start leaves the result of a run that was not started.
// talk gives the messages of the followers to the command from its start to its end.
func runCommand(ctx context.Context, spec Spec, cmd *exec.Cmd, start starter, clock timers, talk *talker, report *stopReport) Result {
	idle := clock.idle

	stdout, stderr, tail, spend := newStreams(spec, clock.answer, idle.cancel)
	stdout.out = talk.watch(report.follow(stdout.out))

	idle.start()

	child, stop, runErr := start(ctx, cmd, idle.watch(stdout), idle.watch(stderr))
	runErr = attend(ctx, spec, child, runErr, talk)

	clock.answer.stop()

	killLeftovers(ctx, child)
	stopNote := stop()

	result := finish(ctx, child, runErr, errors.Join(stdout.flush(), stderr.flush()), tail)
	// Read the closing before talk.settle, which can give a run with a cut later turn the outcome of a run that exited.
	result.Closing = report.closing(result.Outcome)

	return talk.settle(withSpend(result, spend)).AddNote(stopNote)
}

// attend reports the process of a run that started, talks to it and waits for its end. It returns the error of the start or of the wait.
// The report comes first, so no message counts as given to a process that the caller does not know.
func attend(ctx context.Context, spec Spec, child *exec.Cmd, startErr error, talk *talker) error {
	// A child that has ended already is a server of the run that exited before it listened: the run ends with its exit code, and the agent got no message.
	runs := startErr == nil && child.ProcessState == nil
	if runs {
		report(spec.OnStart, child, spec.Scope)
	}

	talk.begin(ctx, runs)
	defer talk.end()

	if !runs {
		return startErr
	}

	return child.Wait()
}

// stopScope stops the scope and returns the note for a stop that failed, or "". An empty scope and a scope that is not loaded are no failure.
// The stop outlives the cancel of ctx, so a canceled run still ends every process of its scope.
func stopScope(ctx context.Context, scope string) string {
	if scope == "" {
		return ""
	}

	if err := proc.StopScope(ctx, scope); err != nil {
		return "the scope of the run did not stop, so a process of the run may still run: " + err.Error()
	}

	return ""
}

// withSpend adds the dollars that the spend counter read to the result. A run that exited, with a cost cap that the counter enforces, ends as a budget cap
// when no line reported a cost or the sum is past the cap, because nothing then says the run stayed under the cap.
// A run that exited with a non-zero code and reported no cost keeps OutcomeExited and its exit code: the crash is the outcome, not the budget.
// The conversion keeps the earlier note of the run. The caller still describes a run that ends as a budget cap (session, text, violations).
func withSpend(result Result, counter *spendCounter) Result {
	if counter == nil {
		return result
	}

	result.Streamed = counter.spent

	note := counter.capNote()
	if note == "" || result.Outcome != OutcomeExited || (!counter.priced && result.ExitCode != 0) {
		return result
	}

	result.Outcome = OutcomeBudgetCap

	return result.AddNote(note)
}

// argsOf returns the arguments of the profile, the arguments that the version reaches (later), then the model, the session to resume, the caps and the arguments of the launch.
// A resume that opens a subcommand (Profile.ResumeLast) comes after all of them.
func argsOf(spec Spec, p Profile, launch Launch, later []string) []string {
	args := slices.Concat(p.Args, inputArgs(spec, p, launch.Prompt), later, editArgs(spec, p))

	if spec.Model != "" {
		args = append(args, p.ModelFlag, spec.Model)
	}

	if spec.Resume != "" && !p.ResumeLast {
		args = append(args, p.Resume(spec.Resume)...)
	}

	args = append(args, capArgs(spec, p)...)
	args = append(args, launch.Args...)

	if spec.Resume != "" && p.ResumeLast {
		args = append(args, p.Resume(spec.Resume)...)
	}

	return args
}

// launchOf returns what the adapter adds to the start: the sandbox of the spec, or the plain launch when the spec has no sandbox.
// Both carry the files that the spec opens to the file tools and the skills of the spec, and the model server of the runner.
func launchOf(spec Spec, runDir string) Launch {
	in := LaunchInput{
		RunDir: runDir, Dir: spec.Dir, ConfigDir: spec.ConfigFolder, Write: spec.Write, Skills: spec.Skills,
		Edits: !spec.NoEdits, Subagents: spec.Subagents, ModelServer: spec.Runner.BaseURL != "",
	}

	if spec.Sandbox == nil {
		return atModelServer(spec, spec.Adapter.Plain(in))
	}

	return atModelServer(spec, spec.Adapter.Sandbox(*spec.Sandbox, in))
}

// writeFiles writes the files of a launch into runDir. It returns why it cannot, or "" when every file is written.
// A path that is not local (absolute, empty or with "..") is refused, because the file would land outside the run folder.
func writeFiles(runDir string, files map[string]string) string {
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if !filepath.IsLocal(name) {
			return fmt.Sprintf("the launch of the agent puts the file %q outside its run folder, so the run does not start.", name)
		}

		path := filepath.Join(runDir, name)

		if err := os.MkdirAll(filepath.Dir(path), runDirMode); err != nil {
			return fmt.Sprintf("cannot make the folder of the launch file %q: %v", name, err)
		}

		if err := os.WriteFile(path, []byte(files[name]), launchFileMode); err != nil {
			return fmt.Sprintf("cannot write the launch file %q: %v", name, err)
		}
	}

	return ""
}

// copyFolders copies each folder of a launch into runDir, at its local path. It returns why it cannot, or "" when every folder is copied.
func copyFolders(runDir string, copies map[string]string) string {
	for _, name := range slices.Sorted(maps.Keys(copies)) {
		if !filepath.IsLocal(name) {
			return fmt.Sprintf("the launch of the agent puts the copy %q outside its run folder, so the run does not start.", name)
		}

		if err := os.CopyFS(filepath.Join(runDir, name), os.DirFS(copies[name])); err != nil {
			return fmt.Sprintf("cannot copy %s into the run folder, so the run does not start: %v", copies[name], err)
		}
	}

	return ""
}

// editArgs returns the arguments that let the CLI edit files, or for a spec with NoEdits the arguments that turn editing off.
func editArgs(spec Spec, p Profile) []string {
	if spec.NoEdits {
		return p.NoEditArgs
	}

	return p.EditArgs
}

// capArgs returns the options for the turn cap and the cost cap that the spec sets.
func capArgs(spec Spec, p Profile) []string {
	var args []string

	if spec.MaxTurns > 0 {
		args = append(args, p.TurnsFlag, strconv.Itoa(spec.MaxTurns))
	}

	if spec.MaxBudget > 0 && p.BudgetFlag != "" {
		args = append(args, p.BudgetFlag, strconv.FormatFloat(spec.MaxBudget, 'f', -1, floatBits))
	}

	return args
}

// killLeftovers kills the group of a command that started.
func killLeftovers(ctx context.Context, cmd *exec.Cmd) {
	if cmd.Process != nil {
		// The group may hold no member now; the start-time guard against a reused group id comes later.
		_ = proc.KillGroupNoted(ctx, cmd) //nolint:errcheck // ESRCH means nothing was left to kill
	}
}

// report gives the pid of the started command and its scope to onStart when that is set.
func report(onStart func(pid int, scope string), cmd *exec.Cmd, scope string) {
	if onStart != nil {
		onStart(cmd.Process.Pid, scope)
	}
}

// newStreams returns the redacting writers for stdout (to the log) and stderr (to a tail buffer).
// When the runner enforces the turn cap, the log goes through a stepCounter that calls cancel on the call past the cap.
// A profile with StreamsCost always gets a spendCounter, which is the one reader of the dollars on the output. It also returns that counter, or nil.
// The counter calls cancel when the dollars pass the cap, and only when the profile has no cost flag of its own.
func newStreams(spec Spec, watch *answerWatch, cancel context.CancelCauseFunc) (*redactWriter, *redactWriter, *proc.Tail, *spendCounter) {
	log := spec.Log
	if log == nil {
		log = io.Discard
	}

	log = newContextCounter(spec, newStepCounter(spec, log, cancel), cancel)

	counter := newSpendCounter(spec, log, cancel)
	if counter != nil {
		log = counter
	}

	log = watch.before(log)

	logged, kept := redactorsOf(spec)
	tail := proc.NewTail(tailBytes)

	return &redactWriter{out: log, redactor: logged, limit: maxLineBytes},
		&redactWriter{out: tail, redactor: kept, echo: spec.echo, limit: maxLineBytes}, tail, counter
}

// redactorsOf returns the redactor of the log of a run and the one of the error output that its result keeps.
// Both remove the token of the run and the key of the model server, and then what the engine removes. The second also removes the values of the config files.
func redactorsOf(spec Spec) (redactor, redactor) {
	own := []string{spec.Token, spec.Env[spec.Runner.APIKeyEnv]}
	logged, kept := newRedactor(own...), newRedactor(slices.Concat(own, spec.hidden)...)
	logged.next, kept.next = spec.Redact, spec.Redact

	return logged, kept
}

func finish(ctx context.Context, cmd *exec.Cmd, runErr, flushErr error, tail *proc.Tail) Result {
	result := Result{Outcome: OutcomeExited, Stderr: tail.Text()}

	switch {
	case errors.Is(context.Cause(ctx), errAnswered):
		result.Note = joinNotes(answeredNote, errorText(flushErr))
	case runErr != nil && context.Cause(ctx) != nil:
		result.Outcome, result.ExitCode = outcomeOf(context.Cause(ctx)), -1
	case cmd.ProcessState != nil:
		result.ExitCode, result.Note = cmd.ProcessState.ExitCode(), errorText(flushErr)
	default:
		result.Outcome, result.Note = OutcomeNotStarted, runErr.Error()
	}

	return result
}

func outcomeOf(cause error) Outcome {
	switch {
	case errors.Is(cause, errIdleTimeout):
		return OutcomeIdle
	case errors.Is(cause, errTotalTimeout), errors.Is(cause, context.DeadlineExceeded):
		return OutcomeTimedOut
	case errors.Is(cause, errTurnCap):
		return OutcomeTurnCap
	case errors.Is(cause, errBudgetCap):
		return OutcomeBudgetCap
	case errors.Is(cause, errContextCap):
		return OutcomeContextCap
	}

	return OutcomeCancelled
}

func errorText(err error) string {
	if err == nil {
		return ""
	}

	return err.Error()
}

// idleTimer cancels a run when nothing is written for the idle limit.
type idleTimer struct {
	limit  time.Duration
	cancel context.CancelCauseFunc
	mu     sync.Mutex
	after  func(d time.Duration, fire func()) Timer
	timer  Timer
}

func newIdleTimer(limit time.Duration, after func(time.Duration, func()) Timer, cancel context.CancelCauseFunc) *idleTimer {
	return &idleTimer{limit: limit, cancel: cancel, after: after}
}

func (t *idleTimer) start() {
	if t.limit <= 0 {
		return
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	t.timer = t.after(t.limit, func() { t.cancel(errIdleTimeout) })
}

func (t *idleTimer) stop() {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.timer != nil {
		t.timer.Stop()
	}
}

func (t *idleTimer) touch() {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.timer != nil {
		t.timer.Reset(t.limit)
	}
}

// watch returns a writer that touches the timer before it passes data on.
func (t *idleTimer) watch(out io.Writer) io.Writer {
	return activityWriter{out: out, touch: t.touch}
}

type activityWriter struct {
	out   io.Writer
	touch func()
}

func (w activityWriter) Write(data []byte) (int, error) {
	w.touch()

	return w.out.Write(data)
}
