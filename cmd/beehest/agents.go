package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/atomicfile"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/fstree"
	"github.com/tobocop2/beehest/internal/gomod"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/bubblewrap"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
)

// The text that salts the hash of a run into a trace id and of a step into a span id, and the byte lengths that W3C Trace Context gives to the two ids.
const (
	traceSalt    = "beehest-trace:"
	spanSalt     = "beehest-span:"
	traceIDBytes = 16
	spanIDBytes  = 8
)

// errorWithNoText stands for an error of the CLI whose text is blank, so the run still counts as failed.
const errorWithNoText = "an error with no text"

var (
	errNoRunner  = errors.New("the runners file has no runner of this name")
	errNoFolder  = errors.New("the item has no worktree to run the agent in")
	errNoPrompt  = errors.New("the agent request has no prompt")
	errNoSession = errors.New("the agent left no session id in its output")
	// errAgentFailed means the result line of a run that exited with code 0 reports an error that is no cap.
	errAgentFailed = errors.New("the agent ended with an error result")
	// errDenied means the provider refused a run that exited with code 0, for a reason that no wait cures.
	errDenied = errors.New("the provider refused the run")
)

// agents runs an agent request with the adapter of the runner it names.
type agents struct {
	runners []model.Runner
	trees   treeFinder
	// projects holds the visibility of each repository. A project that is not here counts as public.
	projects map[string]config.Project
	adapter  func(model.Agent) agent.Adapter
	env      map[string]string
	run      func(ctx context.Context, spec agent.Spec) agent.Result
	// maxTurns and maxBudget are agents.max_turns and agents.max_budget_usd. maxRunBudget is agents.max_run_budget_usd. 0 means no cap.
	maxTurns     int
	maxBudget    float64
	maxRunBudget float64
	// maxTreeBudget is agents.max_tree_budget_usd. 0 means no cap.
	maxTreeBudget float64
	// maxWeekBudget is agents.max_week_budget_usd. 0 means no cap.
	maxWeekBudget float64
	// traceParent is agents.trace_parent: each agent process gets a TRACEPARENT of its run and step.
	traceParent bool
	// contextWindow is agents.context_window_tokens, the window that the context percent of a step counts against. 0 means unknown: no context limit fires.
	contextWindow int64
	// prices is the price table that estimates the cost of a CLI that reports tokens and no dollars.
	prices agent.Prices
	// home returns the home folder of the owner, which a sandboxed step cannot read.
	home func() (string, error)
	// identity returns the git identity that git reads at the work folder of a step, which the commits of a sandboxed step carry.
	identity func(ctx context.Context, git gitexec.Runner) agent.GitIdentity
	// repos finds the repository of a worktree of a project with a repository, whose identity and hooks folder the git of the engine reads.
	repos gitexec.Repositories
	// modules names and fills the Go module cache of a project in a worktree.
	modules moduleFill
	// clones holds the lock of the clone of a project, for the checkout of a review step.
	clones worktree.CloneLock
	// checkouts is the folder that holds the checkouts of review steps. Only the owner can write it.
	checkouts string
	// disk is the disk floor that a step meets before its agent starts.
	disk localDisk
	// enforcer returns the enforcer that the sandbox_enforcer value of a project asks for, which runs the whole CLI of a step whose agent has no sandbox of its own.
	enforcer func(name string) (sandbox.Enforcer, error)
	// outer is the enforcer of the outer layer around a CLI whose own sandbox needs one on the system goos (Profile.OuterOS).
	outer sandbox.Enforcer
	goos  string
	// before finds what the run needs before a step: the programs of the gate and a git that starts in the sandbox.
	before *readinessChecks
	// developer is the developer folder of Apple that the engine found at start, which a step that beehest confines reads, or "" for none.
	developer string
}

// moduleFill names the Go module cache of a project in a worktree, or "" for a worktree that needs none, and fills it.
// Fill returns the cache and the note of a fill that failed.
type moduleFill interface {
	Cache(project, dir string) string
	Fill(ctx context.Context, project, dir string) (string, string)
}

// newAgents runs the agent CLIs with the environment of the process on the operating system goos.
func newAgents(cfg config.Config, opts flow.Options, goos string, trees treeFinder, table adapters, folders *fstree.Folders) agents {
	return agents{
		runners:  cfg.Runners,
		trees:    trees,
		projects: cfg.Projects,
		adapter:  table.agent,
		env:      opts.Env,
		run:      runnerIn(folders),
		home:     os.UserHomeDir,
		identity: worktree.GitIdentity,
		repos:    gitexec.NewRepositories(reposFolder(opts.StateDir), table.guard(cfg.Projects)),
		modules:  moduleFiller(opts),
		clones:   worktree.CloneLock{Repos: reposFolder(opts.StateDir)}, checkouts: filepath.Join(os.TempDir(), fmt.Sprintf("beehest-review-%d", os.Getuid())),
		disk:     newLocalDisk(cfg.Projects, opts.StateDir),
		enforcer: gitreads.ChooseEnforcer, outer: bubblewrap.New(opts.Env["PATH"]), goos: goos,
		maxTurns: cfg.Agents.MaxTurns, maxBudget: cfg.Agents.MaxBudgetUSD, maxRunBudget: cfg.Agents.MaxRunBudgetUSD, maxTreeBudget: cfg.Agents.MaxTreeBudgetUSD, maxWeekBudget: cfg.Agents.MaxWeekBudgetUSD,
		traceParent: cfg.Agents.TraceParent, contextWindow: int64(cfg.Agents.ContextWindowTokens),
		prices: agent.DefaultPrices().With(cfg.Prices),
	}
}

// runnerIn returns the function that runs an agent process with the folders of the engine.
func runnerIn(folders *fstree.Folders) func(context.Context, agent.Spec) agent.Result {
	return func(ctx context.Context, spec agent.Spec) agent.Result {
		return agent.Runner{Folders: folders}.Run(ctx, spec)
	}
}

// moduleFiller fills one Go module cache per project in the state folder, with the go command on the PATH of the engine.
func moduleFiller(opts flow.Options) gomod.Filler {
	return gomod.Filler{Root: filepath.Join(opts.StateDir, "gomodcache"), Path: opts.Env["PATH"]}
}

func (a agents) specOf(request flow.AgentRequest, runner model.Runner, dir string, adapter agent.Adapter, tap *sessionTap, box *agent.SandboxPlan, skills []string) agent.Spec {
	return agent.Spec{
		Sandbox: box, Skills: skills,
		Adapter: adapter, Runner: runner, Dir: dir, Prompt: request.Prompt, Env: a.env, Redact: request.Redact,
		Timeout: request.Timeout, IdleTimeout: request.IdleTimeout, Model: request.Model, Resume: request.Resume,
		MaxTurns: a.maxTurns, MaxBudget: agent.LowerCap(a.maxBudget, request.MaxBudget),
		MaxContextPercent: request.MaxContextPercent, ContextWindow: a.contextWindow,
		Log: tap, OnStart: request.Started, OnReplaced: request.Replaced, OnStop: request.Stopped, Talk: request.Talk, NoEdits: request.NoEdits, Subagents: request.Subagents, Write: outputWrites(request),
		Traceparent: a.traceparentOf(request), Scope: request.Scope,
	}
}

// traceparentOf returns the W3C TRACEPARENT of the step, or "" when agents.trace_parent is off. The trace id is the first 16 bytes of the hash of the run, and the parent span id is the first 8 bytes of the hash of the run and the call, so a replay builds the same value.
func (a agents) traceparentOf(request flow.AgentRequest) string {
	if !a.traceParent {
		return ""
	}

	trace := sha256.Sum256([]byte(traceSalt + request.Run))
	span := sha256.Sum256([]byte(spanSalt + request.Run + "/" + request.Call))

	return "00-" + hex.EncodeToString(trace[:traceIDBytes]) + "-" + hex.EncodeToString(span[:spanIDBytes]) + "-01"
}

// Run starts the agent of the login in the worktree of the item and returns what it left: its session, its last message and the skills it called.
func (a agents) Run(ctx context.Context, request flow.AgentRequest) (agent.Result, error) {
	runner, dir, err := a.target(ctx, request)
	if err != nil {
		return agent.Result{}, err
	}

	checkout, done, err := reviewsOf(a).Checkout(ctx, reviewCheckoutOf(request), dir)
	if err != nil {
		return agent.Result{}, err
	}

	defer done()

	result, err := a.runIn(ctx, request, runner, checkout)
	if checkout != dir && request.Sandbox == nil {
		result = result.AddNote(noSandboxReviewNote)
	}

	return result, err
}

// noSandboxReviewNote is the warning of a review step that runs in its checkout with no sandbox.
const noSandboxReviewNote = "This review step ran with no sandbox. Its checkout was read only by file mode, which the shell can change back. Isolation needs the sandbox: turn it on for the step."

// reviewsOf returns the checkouts of the review steps of a: their folder, and the clone of each project.
func reviewsOf(a agents) worktree.Reviews {
	return worktree.Reviews{Root: a.checkouts, Source: func(project string) worktree.Source {
		return sourceOf(a.clones.Of(project), worktree.GitOf(repositoryOf(a.projects), project, a.repos))
	}}
}

// reviewCheckoutOf returns the step of a request that needs a checkout.
func reviewCheckoutOf(request flow.AgentRequest) worktree.Review {
	return worktree.Review{Project: request.Project, Item: request.Item, Call: request.Call, State: request.StateID, At: request.At, NoEdits: request.NoEdits, Sandboxed: request.Sandbox != nil}
}

// runIn starts the agent of the runner in the folder of the item. The step does not start when its sandbox or its skills cannot be made, or when the disk is under its floor.
func (a agents) runIn(ctx context.Context, request flow.AgentRequest, runner model.Runner, dir string) (agent.Result, error) {
	adapter := a.adapter(runner.Agent)

	ready, note := a.readyOf(ctx, request, runner, dir, adapter)
	if note != "" {
		return agent.Result{Outcome: agent.OutcomeNotStarted, Note: note}, nil
	}

	request, resumed := replayOf(ctx, a.env, request, ready.folder, dir, adapter, askerOf(adapter, ready))
	tap := a.tapOf(adapter, request, ready.folder, dir)

	spec := a.specOf(request, runner, dir, adapter, tap, ready.box, ready.skills)
	spec.ConfigFolder, spec.BeforeStart, spec.Enforcer = ready.folder, startOf(a.fillOf(request.Project, dir, ready.box), request.Prepared), ready.enforcer
	tap.keys = agent.ConfigRedactor(spec)

	result, err := endOf(adapter, ready.folder, dir, tap, a.runCosted(ctx, tap, spec, request.Model))
	result.Resumed, result.Denials = resumed, markClosed(result.Denials, ready.box)

	return withAnswer(result, err)
}

// withAnswer writes the output file of a run whose answer carries the outputs. A run that ended with an error keeps that error and writes nothing.
// It replaces the file by a rename: the folder of the file is open to the run, which could leave a link in its place.
func withAnswer(result agent.Result, err error) (agent.Result, error) {
	answer := result.Answer()
	if err != nil || answer == "" {
		return result, err
	}

	if err := atomicfile.Write(result.AnswerFile, []byte(answer+"\n"), answerFileMode); err != nil {
		return result, fmt.Errorf("write the output file %s: %w", result.AnswerFile, err)
	}

	return result, nil
}

// answerFileMode is the mode of an output file that beehest writes: the owner reads and writes it.
const answerFileMode = 0o600

// askerOf returns the Asker for the calls that the engine makes to the CLI of a step outside the run: under the enforcer of the step when it has one, as it is when it has none.
func askerOf(adapter agent.Adapter, ready stepReady) agent.Asker {
	if adapter == nil {
		return agent.PlainAsker
	}

	return agent.AskerOf(agent.Spec{Sandbox: ready.box, Enforcer: ready.enforcer}, adapter.Profile())
}

// diskNote returns the reason why the disk is under the floor of the project, or "" when a step can start.
func (a agents) diskNote(ctx context.Context, project string) string {
	if err := a.disk.check(ctx, project); err != nil {
		return err.Error()
	}

	return ""
}

// startOf returns the function that the runner calls just before the CLI starts: the fill, then prepared, so the engine reads the folder after the fill.
// Either one may be nil.
func startOf(fill func(context.Context) string, prepared func(context.Context)) func(context.Context) string {
	if prepared == nil {
		return fill
	}

	return func(ctx context.Context) string {
		var note string
		if fill != nil {
			note = fill(ctx)
		}

		prepared(ctx)

		return note
	}
}

// fillOf returns the function that fills the Go module cache of a sandboxed step, or nil for a step with no cache. The runner calls it after every
// check that can refuse the step, so a step that does not start runs no download.
func (a agents) fillOf(project, dir string, box *agent.SandboxPlan) func(context.Context) string {
	if box == nil || box.ModuleCache == "" {
		return nil
	}

	return func(ctx context.Context) string {
		_, note := a.modules.Fill(ctx, project, dir)

		return note
	}
}

// stepReady is what a step needs before it starts: the config folder of its runner, its sandbox plan, the enforcer that runs its CLI and its skill folders.
// The enforcer is nil for a step with no sandbox, and for a CLI that has a sandbox of its own.
type stepReady struct {
	folder   string
	box      *agent.SandboxPlan
	enforcer sandbox.Enforcer
	skills   []string
}

// startNote gives the first reason why the step cannot start before its folder, sandbox and skills are made.
func (a agents) startNote(ctx context.Context, request flow.AgentRequest, runner model.Runner, adapter agent.Adapter, folder string) string {
	return cmp.Or(a.diskNote(ctx, request.Project), confinedFolderNote(request.Sandbox != nil, runner, adapter, folder))
}

// readinessNote runs the checks before an agent step that is ready to start, with the sandbox and the enforcer of the step. A nil before checks nothing.
func (a agents) readinessNote(ctx context.Context, request flow.AgentRequest, runner model.Runner, dir string, adapter agent.Adapter, ready stepReady) string {
	if a.before == nil {
		return ""
	}

	return a.before.note(ctx, request, agent.Spec{
		Adapter: adapter, Runner: runner, Dir: dir, Env: a.env, ConfigFolder: ready.folder, Sandbox: ready.box, Enforcer: ready.enforcer,
	})
}

// readyOf returns what the step needs before it starts, or the reason why it cannot start: its config folder, its sandbox or its skills cannot be made, or
// a check before the step failed. The checks run last, because they cost the most.
// The sandbox plan of a step that can start names the Go module cache of its project.
func (a agents) readyOf(ctx context.Context, request flow.AgentRequest, runner model.Runner, dir string, adapter agent.Adapter) (stepReady, string) {
	folder, unknown := a.configFolder(runner, adapter)
	if note := a.startNote(ctx, request, runner, adapter, folder); note != "" {
		return stepReady{}, note
	}

	box, note := a.boxOf(ctx, request, folder, dir, adapter)
	skills, missing := a.skillsOf(request, loginDir(adapter, folder))
	enforcer, unconfined := a.enforcerOf(request.Project, adapter, box)

	ready := stepReady{folder: folder, box: box, enforcer: enforcer, skills: skills}
	if note = cmp.Or(note, unknown, missing, unconfined); note != "" {
		return ready, note
	}

	if box != nil {
		box.ModuleCache = a.modules.Cache(request.Project, dir)
	}

	return ready, a.readinessNote(ctx, request, runner, dir, adapter, ready)
}

// tapOf returns the log of a run. It gives each new session id to the request, and each message text and tool call.
// A run that resumes a session of a CLI that reports the total of the whole session counts from the total that the transcript file of the session holds now,
// and its cost from the cost that the item run has on record for the session.
func (a agents) tapOf(adapter agent.Adapter, request flow.AgentRequest, folder, dir string) *sessionTap {
	tap := newSessionTap(adapter, a.prices, request.Named)
	tap.said, tap.redact = request.Said, request.Redact

	if adapter == nil || request.Resume == "" {
		return tap
	}

	if request.Paid != nil {
		tap.paid = request.Paid(request.Resume)
	}

	if total := adapter.Profile().SessionTotal; total != nil {
		tap.baseline = total(adapter.TranscriptPath(folder, dir, request.Resume))
	}

	return tap
}

// replayOf returns the request to run for a start that follows a lost run, and whether it resumes the session of that run.
// The session resumes when the CLI has a resume option and holds the session: the run then continues the session with the short prompt.
// Otherwise the run starts as the request says, with the note after the prompt. A request that follows no lost run stays as it is.
// ask runs each call that the question makes to the CLI: under the enforcer of the step when it has one.
func replayOf(ctx context.Context, env map[string]string, request flow.AgentRequest, folder, dir string, adapter agent.Adapter, ask agent.Asker) (flow.AgentRequest, bool) {
	lost := request.Lost
	if lost == nil {
		return request, false
	}

	if holdsSession(ctx, ask, env, adapter, folder, dir, lost.Session) {
		request.Resume, request.Prompt = lost.Session, lost.Continue

		return request, true
	}

	request.Prompt += "\n\n" + lost.Note

	return request, false
}

// holdsSession says whether the CLI of the adapter can resume the session: it has a resume option, and its Holds says yes or, with no Holds, the transcript file exists.
func holdsSession(ctx context.Context, ask agent.Asker, env map[string]string, adapter agent.Adapter, folder, dir, session string) bool {
	profile := adapter.Profile()
	if profile.Resume == nil {
		return false
	}

	if profile.Holds != nil {
		return profile.Holds(ctx, ask, env, folder, dir, session)
	}

	_, err := os.Stat(adapter.TranscriptPath(folder, dir, session))

	return err == nil
}

// runCosted runs the spec and gives the result its cost: the one the CLI reported, or an estimate from the tokens of the run for the model.
func (a agents) runCosted(ctx context.Context, tap *sessionTap, spec agent.Spec, modelName string) agent.Result {
	started := time.Now()
	result := a.run(ctx, spec)
	if result.KeptFirst {
		tap.keepFirst()
	}

	spend := tap.spent(modelName, result.Streamed)
	if result.Closing == agent.ClosedWithCost && !spend.Estimated {
		result.ReportedAfterStop = spend.Cost
	}

	spend = a.countAnswers(spec, tap, modelName, spend, started)
	spend.Partial = spend.Partial || tap.cut()
	result.Spend = stopMarks(spend, result.Closing, tap.reported())

	return result
}

// countAnswers gives a run that ended with no result line the cost of its tokens, from what its CLI wrote on disk since the start. A count that is
// not whole, or a model with no price, leaves a partial spend with no dollars, so the run counts at its cost cap.
func (a agents) countAnswers(spec agent.Spec, tap *sessionTap, modelName string, spend agent.Spend, started time.Time) agent.Spend {
	session, named, ended := tap.ending()
	// A run that named no session started none, such as the run of an agent that beehest does not know, which also has no adapter.
	if ended || session == "" || spec.Adapter.Profile().Answers == nil {
		return spend
	}

	answers := spec.Adapter.Profile().Answers(spec.ConfigFolder, session, started)
	if !answers.Found {
		// The run can have used tokens that no answer on disk shows.
		spend.Partial = true

		return spend
	}

	out := agent.Spend{Tokens: answers.Tokens, Counted: true}
	// The CLI can take another model than the one that it named, also before its first answer.
	if dollars, priced := a.prices.Estimate(modelName, answers.Priced()); priced && answers.Whole && (named == "" || sameModel(named, answers.Model)) {
		out.Cost, out.Estimated = dollars, true
	} else {
		out.Partial = true
	}

	return out
}

// dateSuffix is what a provider adds to an alias of a model to name one release of it.
var dateSuffix = regexp.MustCompile(`^-\d{8}$`)

// sameModel says whether the model of the answers is the named model, or the named model with the date of a release.
func sameModel(named, answered string) bool {
	rest, found := strings.CutPrefix(answered, named)

	return found && (rest == "" || dateSuffix.MatchString(rest))
}

// CountLost prices a lost start of the session from the answers that its CLI wrote on disk since the start. ok is false unless the count holds every
// token and the model has a price.
func (a agents) CountLost(_ context.Context, login, modelName, session string, since time.Time) (float64, bool) {
	runner, found := a.runnerOf(login)
	if !found {
		return 0, false
	}

	adapter := a.adapter(runner.Agent)
	if adapter == nil || adapter.Profile().Answers == nil {
		return 0, false
	}

	folder, unknown := a.configFolder(runner, adapter)
	if unknown != "" {
		return 0, false
	}

	answers := adapter.Profile().Answers(folder, session, since)
	dollars, priced := a.prices.Estimate(modelName, answers.Priced())

	return dollars, priced && answers.Whole
}

// stopMarks marks the spend of a run that beehest stopped. The CLI estimates the answer that the stop cut, so a cost that it wrote after the stop is an estimate. A cost of the CLI from before the stop (reported) is only a part of the cost.
func stopMarks(spend agent.Spend, closing agent.Closing, reported bool) agent.Spend {
	switch closing {
	case agent.ClosedWithCost:
		spend.Estimated = spend.Estimated || spend.Cost > 0
	case agent.ClosedWithoutCost:
		spend.Partial = spend.Partial || reported
	case agent.NotStopped:
	}

	return spend
}

// unpricedCapNote returns the reason why a run cannot start, or "" when it can. A dollar cap on a CLI that does not cap dollars itself is checked against the
// cost that beehest adds up after each run, and a model with no price gives no cost to add: the cap could not be checked, so the run does not start.
// A CLI that reports the dollars of each step (Profile.StreamsCost) needs no price: the runner caps the sum of those dollars.
func (a agents) unpricedCapNote(adapter agent.Adapter, request flow.AgentRequest) string {
	capped := a.maxRunBudget > 0 || a.maxTreeBudget > 0 || a.maxWeekBudget > 0 || agent.LowerCap(a.maxBudget, request.MaxBudget) > 0
	if !capped || a.prices.Has(request.Model) {
		return ""
	}

	if adapter.Profile().CapsCost() {
		return ""
	}

	name := modelPhrase(request.Model)
	if agent.LowerCap(a.maxBudget, request.MaxBudget) > 0 {
		return fmt.Sprintf("The step has a cost cap for one run, but the agent CLI has no option to cap the cost, and %s has no price in the price table. "+
			"The step did not start. %s", name, agent.StepCapAdvice)
	}

	return fmt.Sprintf("The run has a cost cap, but the agent CLI cannot cap dollars itself and %s has no price in the price table, so beehest cannot check the cap. "+
		"The step did not start. Declare the price of the model with price() in runners.star, or set agents.max_run_budget_usd, agents.max_tree_budget_usd and agents.max_week_budget_usd to 0.", name)
}

// modelPhrase names the model of a step in a message.
func modelPhrase(model string) string {
	if model == "" {
		return "the default model"
	}

	return "the model " + model
}

// boxOf returns the sandbox plan of a step, or nil when the step has no sandbox. A step that cannot start, for want of its sandbox or a price to check its cost cap, returns the reason.
func (a agents) boxOf(ctx context.Context, request flow.AgentRequest, folder, dir string, adapter agent.Adapter) (*agent.SandboxPlan, string) {
	login := a.loginsOf(request.Login, adapter, folder)
	note := cmp.Or(a.unpricedCapNote(adapter, request), a.outputNote(request, login))
	if note != "" {
		return nil, note
	}

	if request.Sandbox == nil {
		return nil, ""
	}

	if note := boundLinkNote(adapter, dir); note != "" {
		return nil, note
	}

	plan, note := a.sandboxPlan(ctx, request, login, dir)
	if note = cmp.Or(note, planLinkNote(plan)); note != "" {
		return nil, note
	}

	return &plan, ""
}

// enforcerOf returns the enforcer that runs the whole CLI of a sandboxed step whose agent has no sandbox of its own, or whose sandbox needs the outer layer of
// this system, or the reason why none can run here. A step with no sandbox, an agent with a sandbox that needs nothing more and an agent with no adapter need none.
func (a agents) enforcerOf(project string, adapter agent.Adapter, box *agent.SandboxPlan) (sandbox.Enforcer, string) { //nolint:ireturn // the table holds each enforcer by the interface
	if box == nil || adapter == nil {
		return nil, ""
	}

	switch profile := adapter.Profile(); {
	case profile.Confine:
		return a.confinerOf(project, profile)
	case profile.OuterOS != "" && profile.OuterOS == a.goos:
		return a.outerOf(profile)
	}

	return nil, ""
}

// confinerOf returns the enforcer that the sandbox_enforcer value of the project asks for, or the reason why none can run here.
func (a agents) confinerOf(project string, profile agent.Profile) (sandbox.Enforcer, string) { //nolint:ireturn // the table holds each enforcer by the interface
	enforcer, err := a.enforcer(a.projects[project].SandboxEnforcer)
	if err != nil {
		return nil, fmt.Sprintf("%s has no sandbox of its own, so beehest runs it under its own enforcer, and none can run here: %v. The step did not start. "+
			"Use an enforcer that this system runs, or set sandbox = \"off\" in the project to run it with no sandbox.", profile.Binary, err)
	}

	return enforcer, ""
}

// skillsOf returns the folder of each skill that the prompt of the step declares, or the reason why the step cannot start. folder is the login folder of the
// runner (loginDir), the folder whose skills the CLI loads.
// A step that declares no skill needs no folder.
func (a agents) skillsOf(request flow.AgentRequest, folder string) ([]string, string) {
	if len(request.Skills) == 0 {
		return nil, ""
	}

	home, err := a.home()
	if err != nil {
		return nil, "the prompt names skills, and beehest cannot find the home folder to look for them in. The step did not start."
	}

	return skillFolders(request.Skills, folder, home)
}

// configFolder returns the config folder of the runner as its CLI reads it, or the reason why the step cannot start.
// It is empty for a CLI with no default folder. An agent with no adapter (a nil adapter) has no CLI, and prepare refuses its run.
func (a agents) configFolder(runner model.Runner, adapter agent.Adapter) (string, string) {
	rel := ""
	if adapter != nil {
		rel = adapter.Profile().ConfigHome
	}

	if runner.ConfigDir != "" || rel == "" {
		return runner.ConfigDir, ""
	}

	home, err := a.home()
	if err != nil {
		return "", fmt.Sprintf("the runner %s has no config_dir, and beehest cannot find the home folder for the default config folder of its CLI. The step did not start. Set config_dir on the runner.", runner.Name)
	}

	return filepath.Join(home, rel), ""
}

// confinedFolderNote returns the reason why a sandboxed step of a CLI that beehest confines cannot start with no config folder, or "". The run copies the login out of
// that folder, and the CLI has no default folder, so an empty folder names no login.
func confinedFolderNote(boxed bool, runner model.Runner, adapter agent.Adapter, folder string) string {
	if folder != "" || !boxed || adapter == nil || !adapter.Profile().Confine {
		return ""
	}

	return fmt.Sprintf("the runner %s has no config_dir, and %s has no default config folder to copy its login from. The step did not start. Set config_dir on the runner.",
		runner.Name, adapter.Profile().Binary)
}

// target returns the runner of the login and the worktree of the item. A request with no prompt, an unknown login or no worktree is refused.
func (a agents) target(ctx context.Context, request flow.AgentRequest) (model.Runner, string, error) {
	if request.Prompt == "" {
		return model.Runner{}, "", fmt.Errorf("%w: item %s", errNoPrompt, request.Item)
	}

	runner, found := a.runnerOf(request.Login)
	if !found {
		return model.Runner{}, "", fmt.Errorf("%w: %q", errNoRunner, request.Login)
	}

	dir, err := a.trees.Path(ctx, request.Project, request.Item)
	if err != nil {
		return model.Runner{}, "", fmt.Errorf("find the folder of item %s: %w", request.Item, err)
	}

	if dir == "" {
		return model.Runner{}, "", fmt.Errorf("%w: item %s of project %s", errNoFolder, request.Item, request.Project)
	}

	return runner, dir, nil
}

func (a agents) runnerOf(name string) (model.Runner, bool) {
	for _, runner := range a.runners {
		if runner.Name == name {
			return runner, true
		}
	}

	return model.Runner{}, false
}

// capped gives the result the outcome of the cap that the result line reports, and leaves the result as it is when no cap stopped the run.
func capped(result agent.Result, stop agent.Stop) agent.Result {
	if stop == agent.StopTurns {
		result.Outcome = agent.OutcomeTurnCap
	}

	if stop == agent.StopBudget {
		result.Outcome = agent.OutcomeBudgetCap
	}

	return result
}

// capOrFail gives the result the outcome of the cap that stopped the run. An error result that is no cap fails the run, whatever the exit code of the CLI.
func capOrFail(result agent.Result, stop agent.Stop, failed string) (agent.Result, error) {
	if failed != "" && stop == "" {
		return result, fmt.Errorf("%w: %s", errAgentFailed, failed)
	}

	return capped(result, stop), nil
}

// withSession adds the session, the transcript path, the last message and the skill calls that the tap kept. A run with no session id is an error.
func withSession(adapter agent.Adapter, folder, dir string, tap *sessionTap, result agent.Result) (agent.Result, error) {
	result.Session, result.Text = tap.found()
	if result.Session == "" {
		return result, errNoSession
	}

	result.Transcript = adapter.TranscriptPath(folder, dir, result.Session)
	result.Skills = tap.skillCalls()

	return result, nil
}

// limitedBy gives a run that exited the outcome, the limit and a note of the provider limit that refused more work, and reports whether a limit did.
// The note of the limit comes after the note of the runner, such as an error that wrote the output, as the budget cap adds its note.
// A run that timed out, was canceled or did not start keeps its outcome.
func limitedBy(result agent.Result, limit *agent.Limit) (agent.Result, bool) {
	if limit == nil || result.Outcome != agent.OutcomeExited {
		return result, false
	}

	result.Outcome, result.Limit = agent.OutcomeLimited, limit

	return result.AddNote(limitNote(*limit)), true
}

// limitNote says which provider limit refused more work and when it resets.
func limitNote(limit agent.Limit) string {
	note := "the provider refused more work at its " + limit.Name()
	if limit.ResetsAt.IsZero() {
		note += ", and the agent gave no reset time"
	} else {
		note += " until " + limit.ResetsAt.Format(time.RFC3339)
	}

	return note + limit.Words()
}

// endOf returns the result of a run with what its output says about its end. A run that exited and that the provider refused for a reason that no wait
// cures fails (deniedRun), even when a line before the refusal reported a limit. describe reads the end of any other run, so a run that timed out,
// was canceled, did not start or ended at the budget cap keeps its outcome.
func endOf(adapter agent.Adapter, folder, dir string, tap *sessionTap, result agent.Result) (agent.Result, error) {
	if reason := tap.denial(); reason != "" && result.Outcome == agent.OutcomeExited {
		return deniedRun(result, reason)
	}

	return describe(adapter, folder, dir, tap, result)
}

// deniedRun fails a run that the provider refused for a reason that no wait cures. The reason is a note that comes after the note of the runner.
// A run that exited with another code than 0 fails by that code. A run that exited with code 0 fails with an error that names the reason.
func deniedRun(result agent.Result, reason string) (agent.Result, error) {
	result = result.AddNote(reason)
	if result.ExitCode != 0 {
		return result, nil
	}

	return result, fmt.Errorf("%w: %s", errDenied, reason)
}

// sessionOf adds the cap outcome and the session of a run to the result. A run that the runner ended at the budget cap, or that a provider limit stopped,
// has its outcome already (ended) and may not have named a session: that is no error.
func sessionOf(adapter agent.Adapter, folder, dir string, tap *sessionTap, result agent.Result, stop agent.Stop, ended bool) (agent.Result, error) {
	if ended {
		result, err := withSession(adapter, folder, dir, tap, result)
		if errors.Is(err, errNoSession) {
			err = nil
		}

		return result, err
	}

	result, err := capOrFail(result, stop, tap.failure())
	if err != nil {
		return result, err
	}

	return withSession(adapter, folder, dir, tap, result)
}

// describe adds the session, the transcript path, the last message, the skill calls and the denied calls to the result of a run that exited with code 0,
// that the runner ended at the budget cap, or that a provider limit stopped.
// It reads them from the output lines that the tap kept.
func describe(adapter agent.Adapter, folder, dir string, tap *sessionTap, result agent.Result) (agent.Result, error) {
	// The result line says whether a cap stopped the run. The CLI may exit with any code then, so the stop decides, not the exit code.
	stop := tap.stopped()
	// The runner ends a run as a budget cap when the dollars on the output pass the cap, or when a capped run reported none. The cap is an outcome: the run
	// still produced a session and a message. The run may have been killed before it named a session.
	// The context limit is an outcome of the runner in the same way, and the run may have been killed before it named a session.
	budgetCap := result.Outcome == agent.OutcomeBudgetCap || result.Outcome == agent.OutcomeContextCap
	// A provider limit is an outcome in the same way, whatever the exit code, and its error result is no failure of the agent.
	result, limited := limitedBy(result, tap.limited())

	if !budgetCap && !limited && (result.Outcome != agent.OutcomeExited || (result.ExitCode != 0 && stop == "")) {
		return withFailure(result, tap), nil
	}

	result, err := sessionOf(adapter, folder, dir, tap, result, stop, budgetCap || limited)
	if err != nil {
		return result, err
	}

	result.Denials = tap.deniedCalls()

	return result, nil
}

// withFailure gives a run that exited the error line of the CLI as a note after the note of the runner, so the failure says why. Any other run stays as it is.
func withFailure(result agent.Result, tap *sessionTap) agent.Result {
	if result.Outcome != agent.OutcomeExited {
		return result
	}

	return result.AddNote(tap.failure())
}

// deniedCalls returns the tool calls that the permission check of the CLI refused.
func (t *sessionTap) deniedCalls() []agent.Denial {
	t.mu.Lock()
	defer t.mu.Unlock()

	return slices.Clone(t.denials)
}

// sessionTap is the log of a run. It feeds each output line to the adapter and keeps the last session id and message it finds, and every skill call.
// The runner writes one whole line at a time, so no line is split across two writes.
type sessionTap struct {
	adapter agent.Adapter
	mu      sync.Mutex
	session string
	// model is the model that the CLI named at the start of the run.
	model  string
	text   string
	skills []agent.Call
	// succeeded holds the ids of the calls whose result reported no error.
	succeeded map[string]bool
	// denials are the tool calls that the permission check of the CLI refused, from the result line.
	denials []agent.Denial
	// ended is true after the line that ends the run.
	ended bool
	// open is true while a turn that started after that line has no result line of its own.
	open   bool
	stop   agent.Stop
	failed string
	// first is the last message at the first result line.
	first string
	// limit is the first provider limit that a line reported.
	limit *agent.Limit
	// denied is the first reason that a line gave for a refusal that no wait cures.
	denied string
	// cost is the total cost in dollars of the last result line that reported one.
	cost float64
	// turns is the sum of the dollars that the result lines reported for their own turn. unsplit is true when a line reported a total and not the part of its turn.
	turns   float64
	unsplit bool
	// paid is the cost that is on record for the earlier runs of a resumed session.
	paid float64
	// usage is the sum of the tokens that the lines reported, in which a line with Total replaces what the earlier lines gave.
	usage agent.Tokens
	// counted is true when a line carried a token count, even 0.
	counted bool
	// baseline is the session token total that the earlier runs of a resumed session ended with.
	baseline agent.Tokens
	prices   agent.Prices
	// named receives each new session id at the line that holds it, or is nil.
	named func(session string)
	// said receives each message text and tool call at the line that holds it, or is nil.
	said func(agent.Said)
	// redact removes the secrets of the run from each text that the tap keeps or gives away, after the adapter decoded the line. It is nil for a tap with no secrets.
	redact func(string) string
	// keys removes the secret values of the config files of the CLI from the text of a provider. It is nil for a tap with none. The other texts keep these values,
	// because one can be a plain path.
	keys func(string) string
}

// foreign returns the text of a provider on one line, with the secrets of the run and of the config files of the CLI and the login of an address removed.
func (t *sessionTap) foreign(text string) string {
	return agent.ForeignText(text, t.keys, t.clean)
}

// clean returns the text with the secrets of the run removed.
func (t *sessionTap) clean(text string) string {
	if t.redact == nil {
		return text
	}

	return t.redact(text)
}

// newSessionTap returns a tap that estimates the cost of a run from the price table, and gives each new session id to named, when named is set.
func newSessionTap(adapter agent.Adapter, prices agent.Prices, named func(session string)) *sessionTap {
	return &sessionTap{adapter: adapter, succeeded: map[string]bool{}, prices: prices, named: named}
}

func (t *sessionTap) Write(data []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	for _, line := range bytes.Split(data, []byte("\n")) {
		session, text := t.adapter.Line(string(line))
		if session != "" && session != t.session {
			t.session = session
			t.name(session)
		}

		if text != "" {
			t.text = t.clean(text)
		}

		t.see(string(line))
	}

	return len(data), nil
}

// name gives a new session id to the callback of the tap, when it has one. The caller holds the lock, so the ids arrive in the order of the lines.
func (t *sessionTap) name(session string) {
	if t.named != nil {
		t.named(session)
	}
}

// see records the calls and the state of the stream that one line holds. The caller holds the lock.
func (t *sessionTap) see(line string) {
	seen := t.adapter.Calls(line)
	t.skills = append(t.skills, t.cleanCalls(seen.Skills)...)
	t.speak(seen.Said)

	mark(t.succeeded, seen.Succeeded)
	t.model = cmp.Or(t.model, seen.Model)

	t.addEnd(seen)
	t.addCost(seen)
}

// speak gives each message text and tool call of a line to the callback of the tap, when it has one. The caller holds the lock, so they arrive in the order of the lines.
func (t *sessionTap) speak(said []agent.Said) {
	if t.said == nil {
		return
	}

	for _, one := range said {
		one.Text = t.clean(one.Text)
		t.said(one)
	}
}

// cleanCalls returns the calls with the secrets of the run removed from their text.
func (t *sessionTap) cleanCalls(calls []agent.Call) []agent.Call {
	cleaned := make([]agent.Call, len(calls))
	for i, call := range calls {
		cleaned[i] = agent.Call{ID: call.ID, Text: t.clean(call.Text)}
	}

	return cleaned
}

// mark adds each id to the set.
func mark(set map[string]bool, ids []string) {
	for _, id := range ids {
		set[id] = true
	}
}

// addEnd records how one line says the run ended: the result line, its cap, its error, the tool calls that the permission check refused, the first
// provider limit, and the first refusal that no wait cures. The caller holds the lock.
func (t *sessionTap) addEnd(seen agent.Seen) {
	if seen.Result && !t.ended {
		t.ended, t.first = true, t.text
	}

	// The CLI names its model on the line that starts each turn.
	t.open = !seen.Result && (t.open || t.ended && seen.Model != "")

	for _, denial := range seen.Denials {
		denial.Target = t.clean(denial.Target)
		t.denials = append(t.denials, denial)
	}

	if seen.Failed != "" {
		t.failed = cmp.Or(t.foreign(seen.Failed), errorWithNoText)
	}

	t.stop, t.denied = cmp.Or(seen.Stop, t.stop), cmp.Or(t.denied, t.clean(seen.Denied))

	if t.limit == nil {
		t.limit = t.cleanLimit(seen.Limit)
	}
}

// cleanLimit returns the limit with the words of the provider made safe to show: no secret of the run or of a config file, no login of an address, one short line.
func (t *sessionTap) cleanLimit(limit *agent.Limit) *agent.Limit {
	if limit == nil {
		return nil
	}

	cleaned := *limit
	cleaned.Said = agent.ProviderText(t.foreign(limit.Said))

	return &cleaned
}

// keepFirst puts back the end that the first result line reported, a good one: its message, with no cap and no error. The cost of the later turns stays.
func (t *sessionTap) keepFirst() {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.text, t.stop, t.failed = t.first, "", ""
}

// addCost records the dollars and the tokens that one line holds. The caller holds the lock.
func (t *sessionTap) addCost(seen agent.Seen) {
	t.cost = max(t.cost, seen.Cost) // the total of a session does not go down, also not in a line after a stop
	t.turns += seen.Turn
	t.unsplit = t.unsplit || (seen.Cost > 0 && !seen.TurnPriced)

	switch {
	case seen.Thread:
		t.usage = seen.Usage.Less(t.baseline)
	case seen.Total:
		t.usage = seen.Usage
	default:
		t.usage = t.usage.Add(seen.Usage)
	}

	t.counted = t.counted || seen.Counted
}

// skillCalls returns the skill of each skill call whose result reported no error, so a skill that did not load is left out.
func (t *sessionTap) skillCalls() []string {
	t.mu.Lock()
	defer t.mu.Unlock()

	var skills []string

	for _, call := range t.skills {
		if t.succeeded[call.ID] {
			skills = append(skills, call.Text)
		}
	}

	return skills
}

// spent returns the cost of the run: the dollars that the result line reported, else streamed (the sum of the dollars that single lines reported, which the
// runner read, Result.Streamed), or 0 when it reported none and no tokens. The tap does not read the dollars of a line itself.
// The Tokens of the spend are the sum of the tokens that the lines reported.
// A run whose CLI reported no cost but did report tokens gets an estimate for the model from the price table, marked Estimated.
// If the model has no price, the cost is marked Unknown, which is not the same as a cost of 0.
func (t *sessionTap) spent(modelName string, streamed float64) agent.Spend {
	t.mu.Lock()
	defer t.mu.Unlock()

	spend := t.priced(modelName, streamed)
	spend.Tokens, spend.Counted = t.usage, t.counted

	return spend
}

// ending returns the session id of the run, the model that its CLI named at the start, and whether a result line ended it.
func (t *sessionTap) ending() (session, named string, ended bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	return t.session, t.model, t.ended
}

// cut says whether a later turn of the run ended with no result line, so the cost of the earlier result lines is only a part.
func (t *sessionTap) cut() bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	return t.open
}

// reported says whether a result line of the run gave its cost.
func (t *sessionTap) reported() bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	return t.cost > 0
}

// charge returns the reported cost less the cost that is on record for the earlier runs of the session, and at least the cost of the turns of this run.
// What an earlier run spent with no record, such as a lost run, stays in the charge. A CLI that does not report the cost of each turn does not show whether its
// total holds the earlier runs, so its total counts in full. The caller holds the lock.
func (t *sessionTap) charge() float64 {
	if t.unsplit || t.paid == 0 {
		return t.cost
	}

	return max(t.turns, t.cost-t.paid)
}

// priced returns the dollars and the marks of the run. The caller holds the lock.
func (t *sessionTap) priced(modelName string, streamed float64) agent.Spend {
	switch dollars, estimated := t.prices.Estimate(modelName, t.usage); {
	case t.cost > 0:
		return agent.Spend{Cost: t.charge()}
	case streamed > 0:
		return agent.Spend{Cost: streamed}
	case estimated:
		return agent.Spend{Cost: dollars, Estimated: true}
	case t.usage != agent.Tokens{}:
		return agent.Spend{Unknown: true}
	}

	return agent.Spend{}
}

// stopped returns the cap that the result line reported, or "" when it reported none.
func (t *sessionTap) stopped() agent.Stop {
	t.mu.Lock()
	defer t.mu.Unlock()

	return t.stop
}

// limited returns the first provider limit that the output reported, or nil when it reported none or the run went on to a result line with no error.
// A result line with no error is a success or a cap: the CLI took more work after the limit, so the limit did not stop the run.
func (t *sessionTap) limited() *agent.Limit {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.wentOn() {
		return nil
	}

	return t.limit
}

// denial returns the first reason that the output gave for a refusal that no wait cures, or "" when it gave none or the run went on to a result line with
// no error, as limited does.
func (t *sessionTap) denial() string {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.wentOn() {
		return ""
	}

	return t.denied
}

// wentOn reports whether the run reached a result line with no error, so no refusal before that line stopped the run. The caller holds the lock.
func (t *sessionTap) wentOn() bool {
	return t.ended && t.failed == ""
}

// failure returns the error subtype that the result line reported, or "" when it reported none.
func (t *sessionTap) failure() string {
	t.mu.Lock()
	defer t.mu.Unlock()

	return t.failed
}

func (t *sessionTap) found() (string, string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	return t.session, t.text
}
