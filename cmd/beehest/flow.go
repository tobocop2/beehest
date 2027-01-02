package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/fstree"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/mutation"
	"github.com/tobocop2/beehest/internal/pool"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
	"github.com/tobocop2/beehest/internal/sandbox/enforcers"
	"github.com/tobocop2/beehest/internal/sandbox/gaterun"
	"github.com/tobocop2/beehest/internal/step"
)

var (
	errUnknownProject = program.ErrUnknownProject
	errUnknownRunner  = errors.New("the config has no runner of this name")
)

// logins picks the runner of an agent step that names none, from the pool.
// pool returns the name of the runner that has room under the usage caps. It prefers a runner that busy does not name.
// overCap does the same pick for a run that may go over a cap. reset returns when a runner gets room again, from the same usage read.
type logins struct {
	projects map[string]config.Project
	pool     func(ctx context.Context, busy []string) (string, error)
	overCap  func(ctx context.Context, busy []string) (string, error)
	reset    func(ctx context.Context, login string) (time.Time, bool, error)
	// room reads the usage of every runner of the agent kind through the same reader and says whether each one has room.
	room func(ctx context.Context) bool
	// standing reads the usage of one runner through the same reader and says whether it has room.
	standing func(ctx context.Context, login string) (flow.Standing, error)
	// uses is the ledger of the engine that the counted usage of a runner reads. Only a logins value from loginsCounting has it.
	uses *engineUses
}

// engineLogins is the logins of an engine over the table: its usage read logs on the logger of the engine.
func engineLogins(cfg config.Config, read pool.Reader, table adapters) logins {
	return loginsCounting(cfg, notingUsage(read, table.runLog.logger))
}

// notingUsage is read, with a log line for the processes that the kill at the end of a usage read could not end.
func notingUsage(read pool.Reader, log func() *slog.Logger) pool.Reader {
	return func(ctx context.Context, runner model.Runner) model.Reading {
		noted := proc.WithLeft(ctx, func(err error) {
			log().WarnContext(ctx, "processes may still run after a usage read", "runner", runner.Name, "error", err)
		})

		return read(noted, runner)
	}
}

// loginsCounting is loginsReading over a reader that counts the usage of a runner that reports none from the ledger of the engine, once the engine is bound.
func loginsCounting(cfg config.Config, read pool.Reader) logins {
	uses := &engineUses{}
	picks := loginsReading(cfg, countedReader(cfg, read, uses.read, time.Now))
	picks.uses = uses

	return picks
}

// loginsReading reads the projects of the config, with the reader of the usage that the pool pick uses. A test of the whole command gives a reader that needs no login.
func loginsReading(cfg config.Config, read pool.Reader) logins {
	kind, reports := defaultAgent(cfg.Runners, agentEntries(nil))
	made := logins{projects: cfg.Projects, reset: poolReset(cfg, read), standing: poolStanding(cfg, read)}

	// An agent with no usage report and no counted window has no cap to compare and no room to tell, so its pick reads nothing.
	if !reports && len(countedOf(cfg.Counted, kind)) == 0 {
		made.pool = firstFreePick(cfg.Runners, kind)
		made.overCap = made.pool

		return made
	}

	made.pool, made.overCap = poolPick(cfg, kind, read, pool.Select), poolPick(cfg, kind, read, pool.SelectOverCap)
	made.room = poolRoom(cfg, kind, read)

	return made
}

// firstFreePick returns the pick of an agent with no usage report: the first of its runners that is not busy, else its first.
func firstFreePick(runners []model.Runner, kind model.Agent) func(ctx context.Context, busy []string) (string, error) {
	return func(_ context.Context, busy []string) (string, error) {
		runner, found := pool.FirstFree(runners, kind, busy...)
		if !found {
			return "", fmt.Errorf("pick a runner from the pool: %w", errEmptyRunners)
		}

		return runner.Name, nil
	}
}

// poolRoom returns the function that reads the usage of the runners of the agent kind and says whether each one is known and under both usage caps.
func poolRoom(cfg config.Config, kind model.Agent, read pool.Reader) func(ctx context.Context) bool {
	return func(ctx context.Context) bool {
		return pool.Headroom(ctx, cfg.Runners, cfg.Pools[kind], kind, read)
	}
}

// Headroom says whether every runner of the agent kind has room under the usage caps. A logins value that was built with no reader has none.
func (l logins) Headroom(ctx context.Context) bool {
	return l.room != nil && l.room(ctx)
}

// poolReset returns the function that reads the usage of one runner and gives the time when it gets room under the usage caps, and false when the read knows none.
func poolReset(cfg config.Config, read pool.Reader) func(ctx context.Context, login string) (time.Time, bool, error) {
	return func(ctx context.Context, login string) (time.Time, bool, error) {
		for _, runner := range cfg.Runners {
			if runner.Name == login {
				reset, known := pool.EarliestReset(map[string]model.Reading{login: read(ctx, runner)}, cfg.Pools[runner.Agent])

				return reset, known, nil
			}
		}

		return time.Time{}, false, fmt.Errorf("%w: %q", errUnknownRunner, login)
	}
}

// Reset returns when the login gets room again, from its usage read. A project that the config lacks is an error: no guess.
func (l logins) Reset(ctx context.Context, project, login string) (time.Time, bool, error) {
	if _, ok := l.projects[project]; !ok {
		return time.Time{}, false, fmt.Errorf("%w: %q", errUnknownProject, project)
	}

	return l.reset(ctx, login)
}

// poolPick returns the name of the runner of the agent kind that read finds with the select function: under both usage caps for pool.Select, the lowest use for pool.SelectOverCap.
// A runner of another agent kind is never returned, whatever its usage.
func poolPick(cfg config.Config, kind model.Agent, read pool.Reader, selectRunner selector) func(ctx context.Context, busy []string) (string, error) {
	return func(ctx context.Context, busy []string) (string, error) {
		runner, err := selectRunner(ctx, cfg.Runners, cfg.Pools[kind], kind, read, busy...)
		if err != nil {
			return "", fmt.Errorf("pick a runner from the pool: %w", err)
		}

		return runner.Name, nil
	}
}

// selector is the signature of pool.Select and pool.SelectOverCap.
type selector func(ctx context.Context, runners []model.Runner, caps config.Pool, agent model.Agent, read pool.Reader, busy ...string) (model.Runner, error)

// Pick returns the pool pick for an item. busy lists the logins that have an agent step running or queued. A project that the config lacks is an error: no guess.
// overCap takes the runner with the lowest use even when it is over a cap.
func (l logins) Pick(ctx context.Context, project, _ string, busy []string, overCap bool) (string, error) {
	if _, ok := l.projects[project]; !ok {
		return "", fmt.Errorf("%w: %q", errUnknownProject, project)
	}

	if overCap {
		return l.overCap(ctx, busy)
	}

	return l.pool(ctx, busy)
}

// flowFactory builds the engine and the client of the commands. version is the build version.
func flowFactory() cli.Flow {
	return flowFactoryFrom(newEngine)
}

// clientLogins returns the usage read of each agent that reports one, for a command that opens no engine.
func clientLogins(opts flow.Options) map[model.Agent]func(context.Context, model.Runner) model.Reading {
	return adapters{agents: agentEntries(opts.Env)}.logins()
}

// flowFactoryFrom is flowFactory with the builder of the engine given. A test of the whole command builds the real engine with a reader of the usage that needs no login.
func flowFactoryFrom(build func(context.Context, config.Config, flow.Options) (*flow.Engine, error)) cli.Flow {
	return cli.Flow{
		Engine: func(ctx context.Context, cfg config.Config, opts flow.Options) (cli.Runner, error) {
			engine, err := build(ctx, cfg, opts)
			if err != nil {
				return nil, err
			}

			return engine, nil
		},
		Client: func(ctx context.Context, cfg config.Config, opts flow.Options) (cli.Steering, error) {
			client, err := openClient(ctx, cfg, opts)
			if err != nil {
				return nil, err
			}

			return hostsClient{Client: client, read: clientAdapters(opts).hostsReader(cfg)}, nil
		},
		Logins: clientLogins,
	}
}

// openClient opens the client of the commands. It reads the token of the owner for the https hosts of the projects first, because the client reaches the
// remotes of projects that have no writer.
func openClient(ctx context.Context, cfg config.Config, opts flow.Options) (*flow.Client, error) {
	return openClientWith(ctx, cfg, opts, flow.OpenClient)
}

// openClientWith is openClient with the function that opens the client given. A test passes one that keeps the deps, to read the claims that the client frees.
func openClientWith(ctx context.Context, cfg config.Config, opts flow.Options, open func(context.Context, flow.Options, flow.ReleaseDeps) (*flow.Client, error)) (*flow.Client, error) {
	table := clientAdapters(opts)
	table.writers.readOwnerTokens(ctx, cfg)

	return open(ctx, withModules(opts), releaseDeps(cfg, opts, table))
}

// clientAdapters returns the table of the client. The local claim store opens the database of the options, so it shares the pool of the client.
// The Trello loader and the usage read of the client get no environment.
func clientAdapters(opts flow.Options) adapters {
	table := newAdaptersFor(proc.NewExecRunner("bd", ""), stateFolder(opts.StateDir), nil, databaseHeld(opts.Database))
	table.writers.env = opts.Env

	return table
}

// stateFolder returns the state folder of the options as the answer of a function, which is how the table of adapters asks for it.
func stateFolder(dir string) func() (string, error) {
	return func() (string, error) { return dir, nil }
}

// newEngine builds the engine of the run command.
func newEngine(ctx context.Context, cfg config.Config, opts flow.Options) (*flow.Engine, error) {
	return newEngineWith(ctx, cfg, opts, engineAdapters(opts))
}

// newEngineWith builds the engine of the run command over a table of adapters. A test passes a table with one adapter replaced.
func newEngineWith(ctx context.Context, cfg config.Config, opts flow.Options, table adapters) (*flow.Engine, error) {
	return newEngineOn(ctx, cfg, opts, readUsage(agentEntries(opts.Env)), table)
}

// stepModules lists the step modules that the engine runs.
func stepModules() []step.Module {
	return []step.Module{flow.StepModule(), mutation.StepModule()}
}

// withModules gives the options the step modules of the binary.
func withModules(opts flow.Options) flow.Options {
	opts.Modules = stepModules()

	return opts
}

// newEngineReading builds the engine with the reader of the usage that the pool pick uses.
func newEngineReading(ctx context.Context, cfg config.Config, opts flow.Options, read pool.Reader) (*flow.Engine, error) {
	return newEngineOn(ctx, cfg, opts, read, engineAdapters(opts))
}

// engineAdapters returns the table of the engine and of the owner command. Its local stores open the database of the options, so they share the pool of the ledger.
func engineAdapters(opts flow.Options) adapters {
	return newAdaptersFor(proc.NewExecRunner("bd", ""), stateFolder(opts.StateDir), opts.Env, databaseHeld(opts.Database))
}

// newEngineOn builds the engine over a table of adapters. A test passes a table with one adapter replaced.
func newEngineOn(ctx context.Context, cfg config.Config, opts flow.Options, read pool.Reader, table adapters) (*flow.Engine, error) {
	table, err := table.started(ctx, cfg, opts)
	if err != nil {
		return nil, err
	}

	picks := engineLogins(cfg, read, table)

	return table.bindRunLog(picks.bind(flow.NewEngine(ctx, withModules(opts), depsOn(cfg, opts, picks, table))))
}

// commandsOf returns the sandbox of the gates and the programs of the command steps over the worktrees. scoped says whether the steps of the engine run in a systemd user scope.
// The sandbox and the agent steps get the same function, so one test scope decides for every step and one warning names them.
func commandsOf(cfg config.Config, trees worktrees, folders *fstree.Folders, table adapters) (box gaterun.Sandbox, programs program.Programs, scoped func() bool) {
	box = newGateSandbox(cfg.Projects, worktree.CloneLock{Repos: trees.repos}, folders, trees.guard)
	box.Developer = table.developer
	scoped = proc.ScopesStart(cfg.Agents.ReapLeftovers, proc.ProbeScope, table.runLog.logger)
	box.Scoped = scoped
	wiring := wiringOf(cfg, trees, box, table)
	wiring.Scoped = scoped

	return box, program.New(cfg, wiring), scoped
}

// trackerReaderOf builds the reader of the item reads. Its refusals offer the trackers of the table that can read and the trackers that have a parent link.
func trackerReaderOf(cfg config.Config, table adapters) trackerReader {
	registered := table.registry()

	return trackerReader{projects: cfg.Projects, tracker: table.tracker, withReaders: registered.TrackersWithReaders(), withParents: registered.TrackersWithParents()}
}

// depsOn builds the deps of the engine over a pool pick and a table of adapters.
func depsOn(cfg config.Config, opts flow.Options, picks logins, table adapters) flow.Deps {
	trees := newWorktrees(cfg.Projects, opts, table.forge, table.writers, table.guard(cfg.Projects))
	life := newLife(cfg, table, trees)
	folders := &fstree.Folders{}
	box, commands, scoped := commandsOf(cfg, trees, folders, table)
	gates := projectGate{tempFull: trees.disk.tempFull, projects: cfg.Projects, programs: commands, sandbox: box, forge: table.forge, tip: clonesOf(trees).BaseTip, fetch: clonesOf(trees).FetchCommit}.withTools(config.ProcessEnv()["PATH"])

	return flow.Deps{
		Agents: checkedAgents(newAgents(cfg, opts, runtime.GOOS, trees, table, folders), table, box), Gate: gateWithState{gates}, GateAt: func(commit string) flow.Gate { return gateWithState{gates.atCommit(commit)} }, Logins: picks, Lifecycle: life, Forge: life, Merge: life, Preflight: life, Trees: treesOf(trees), KeptTrees: treesOf(trees), Beats: life, Others: life,
		Commands: engineCommands{run: commands}, Items: trackerItems{projects: cfg.Projects, tracker: table.tracker}, Rounds: roundWrites{pulls: life.pulls, log: table.runLog.logger},
		Writer: trackerWriter{projects: cfg.Projects, tracker: table.tracker}, Reader: trackerReaderOf(cfg, table), ReaderTrackers: table.registry().TrackersWithReaders(),
		Batch: batchHost{pulls: life.pulls, programs: commands, base: clonesOf(trees)}, Hosts: hostStop{programs: commands, credentials: program.NoneHostsOf(cfg, table.checkHosts), block: blocksOf(cfg.Projects)},
		Queue: queueReads{items: trackerItems{projects: cfg.Projects, tracker: table.tracker}, pulls: life.pulls},
		Poll:  pollReads{projects: cfg.Projects, pulls: life.pulls},
		Kept:  append(table.hostErrors(), program.ErrOutputTooLong), Scoped: scoped,

		RefuseGate: gateRefusal(cfg.Projects, enforcers.Refusal),
		GateStatus: gateStatusReads{pulls: life.pulls},
		Repository: repositoryOf(cfg.Projects), GitFolders: trees,
		Facts: factsOf(cfg, table), Slots: slotsOf(cfg.Projects), SkillLine: skillLineOf(cfg.Runners, table), CapsCost: capsCostOf(cfg.Runners, table),
	}
}

// checkedAgents returns steps with the checks that each agent step passes before its CLI starts, and with the developer folder that the gate sandbox has.
func checkedAgents(steps agents, table adapters, box gaterun.Sandbox) agents {
	steps.before, steps.developer = newReadiness(table, box), box.Developer

	return steps
}

// skillLineOf returns the line that makes the agent CLI of a runner load a skill before its first turn. It is empty for a runner that the config lacks,
// for a runner whose agent has no adapter, and for an agent CLI with no such line.
func skillLineOf(runners []model.Runner, table adapters) func(runner, skill string) string {
	return func(runner, skill string) string {
		if adapter := adapterOfRunner(runners, table, runner); adapter != nil {
			if line := adapter.Profile().SkillLine; line != nil {
				return line(skill)
			}
		}

		return ""
	}
}

// factsOf returns the project as the config holds it, with the runner facts that the agents of the table give. A project that the config does not hold has no facts.
func factsOf(cfg config.Config, table adapters) func(string) model.Project {
	loads := runnerSkillLoads(cfg.Runners, table)

	return func(project string) model.Project {
		found, ok := cfg.Projects[project]
		if !ok {
			return model.Project{}
		}

		facts := found.Project
		facts.RunnerSkillLoads = loads

		return facts
	}
}

// runnerSkillLoads says for each runner whether its agent CLI has a line that loads a skill before the first turn. A runner whose agent has no adapter is left out.
func runnerSkillLoads(runners []model.Runner, table adapters) map[string]bool {
	loads := make(map[string]bool, len(runners))

	for _, runner := range runners {
		if adapter := table.agent(runner.Agent); adapter != nil {
			loads[runner.Name] = adapter.Profile().SkillLine != nil
		}
	}

	return loads
}

// capsCostOf says whether the agent CLI of a runner can cap the cost of a step. It is false for a runner with no adapter.
func capsCostOf(runners []model.Runner, table adapters) func(runner string) bool {
	return func(runner string) bool {
		adapter := adapterOfRunner(runners, table, runner)

		return adapter != nil && adapter.Profile().CapsCost()
	}
}

// adapterOfRunner returns the adapter of the agent of the runner, or nil for a runner that the config lacks and for one whose agent has no adapter.
func adapterOfRunner(runners []model.Runner, table adapters, name string) agent.Adapter { //nolint:ireturn // the table holds each adapter by the interface
	at := slices.IndexFunc(runners, func(runner model.Runner) bool { return runner.Name == name })
	if at < 0 {
		return nil
	}

	return table.agent(runners[at].Agent)
}

// repositoryOf tells whether a project has a git repository. A project that the config does not hold counts as one that has it.
func repositoryOf(projects map[string]config.Project) func(string) bool {
	return func(project string) bool {
		found, ok := projects[project]

		return !ok || found.HasRepository()
	}
}

// baseBranchOf gives the base branch of a project of the config, or "" for a project that the config does not hold.
func baseBranchOf(projects map[string]config.Project) func(string) string {
	return func(project string) string { return projects[project].BaseBranch }
}

// releaseDeps builds what the client needs: the claim to take and give back, the lease reader of a move to this build, and the worktrees.
// The projects tell the worktrees and the release which projects have no repository, so a release never reads git in a plain folder. The forge of the
// table gives the address at which the release reads the branches of the remote.
func releaseDeps(cfg config.Config, opts flow.Options, table adapters) flow.ReleaseDeps {
	trees := newWorktrees(cfg.Projects, opts, table.forge, table.writers, table.guard(cfg.Projects))
	life := newLife(cfg, table, trees)

	return flow.ReleaseDeps{Lifecycle: life, Beats: life, Trees: treesOf(trees), Place: treesOf(trees), Repository: repositoryOf(cfg.Projects), BaseBranch: baseBranchOf(cfg.Projects), GitFolders: trees, Merge: life}
}

// newLife builds the claim, the renewal and the forge calls of the merge step. The pull request of an item is on the branch named for the item.
// The same value is the merger of a merge step with `merge = true`. The runners of the config count as own identities there. A push runs in a worktree of trees.
func newLife(cfg config.Config, table adapters, trees worktrees) itemLife {
	runners := make([]string, len(cfg.Runners))
	for i, runner := range cfg.Runners {
		runners[i] = runner.Name
	}

	return itemLife{
		leases: leases{projects: cfg.Projects, rows: table.leases, owner: ownerToken},
		pulls:  pushing(pulls{projects: cfg.Projects, claims: cfg.Claims, forge: table.forge, ci: table.ciOf, issues: table.issueReads, tracker: table.tracker, runners: runners, trees: trees, writers: table.writers}),
	}
}

// newWorktrees finds item worktrees in the trees folder of the state folder. It adds a missing one from the clone of the project in the repos folder.
// The client of the commands only reads worktrees; it passes the projects so that it knows which have no repository.
// A git call in the clone or a worktree is local and reads no git config of the user (see gitexec), so no setting in the clone config or in a file that
// an agent wrote can send it to the network or start a program. It sets GIT_TERMINAL_PROMPT=0, so a private repository fails and never waits for a password. roles is the writers table of the caller, so no worktrees value exists
// without it: a call to a remote of a project with credentials runs as its writer, or is refused when the roles are not loaded, as in the client.
func newWorktrees(projects map[string]config.Project, opts flow.Options, forges func(model.Project) (forge.Forge, error), roles *writers, guard gitexec.Guard) worktrees {
	repos := reposFolder(opts.StateDir)
	found := gitexec.NewRepositories(repos, guard)

	return worktrees{
		root: filepath.Join(opts.StateDir, "trees"), repos: repos, projects: projects, guard: guard, forge: forges, roles: roles, disk: newLocalDisk(projects, opts.StateDir),
		git: func(dir string) proc.Runner { return found.Runner(dir, proc.DefaultTimeout) },
	}
}

// engineTrees is the trees contract of the engine: the worktrees of the items, the lanes that add them, and git in the clones that hold them.
type engineTrees struct {
	worktrees
	worktree.Lanes
	worktree.Clones
}

// treesOf returns the trees contract of the engine over w.
func treesOf(w worktrees) engineTrees {
	return engineTrees{worktrees: w, Lanes: lanesOf(w), Clones: clonesOf(w)}
}

// FromBase returns those of names whose change between two commits of the item came with the base. It copies the commits from the lane as a push does.
func (t engineTrees) FromBase(ctx context.Context, project, item, base, start, head string, names []string) ([]string, error) {
	copier := pushing(pulls{projects: t.projects, forge: t.forge, trees: t.worktrees, writers: t.roles})

	return copier.FromBase(ctx, project, item, base, start, head, names)
}

// reposFolder returns the folder of the clones of the projects in the state folder.
func reposFolder(stateDir string) string {
	return filepath.Join(stateDir, "repos")
}
