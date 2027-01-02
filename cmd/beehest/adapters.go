package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/agent/codex"
	"github.com/tobocop2/beehest/internal/agent/gemini"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/claim"
	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/credential"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/forge/forgejo"
	forgegithub "github.com/tobocop2/beehest/internal/forge/github"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/link"
	"github.com/tobocop2/beehest/internal/host/skypilot"
	"github.com/tobocop2/beehest/internal/host/slurm"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/pool"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/reach"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/store/beads"
	storegithub "github.com/tobocop2/beehest/internal/store/github"
	"github.com/tobocop2/beehest/internal/store/jira"
	"github.com/tobocop2/beehest/internal/store/local"
	"github.com/tobocop2/beehest/internal/store/trello"
)

// adapters is the one place that maps an adapter name to its registration: its constructor, the project keys and programs it needs, and its doctor checks.
// No other package dispatches on a name. state returns the state folder, which holds local.db. A build that needs no local store may pass nil.
type adapters struct {
	trackers map[model.TrackerName]trackerAdapter
	claims   map[model.ClaimsName]claimsAdapter
	forges   map[model.ForgeName]forgeAdapter
	agents   map[model.Agent]agentAdapter
	hosts    map[model.HostProvider]hostAdapter
	bd       proc.Runner
	state    func() (string, error)
	// writers holds the writer credential of each project. The engine start fills it.
	writers *writers
	// diskPoll is how often a job that waits for disk space reads the disk again.
	diskPoll time.Duration
	// fleets holds the jobs of each build host, so the guards of one host see each other's jobs.
	fleets *hostFleets
	// runLog is the logger of the engine for the hosts that log. The engine start binds it.
	runLog *runLog
	// developer is the developer folder of Apple for the gates and the agent steps, or "" for none. The engine start checks it and fills it.
	developer string
	// gitTools gives the enforcer and the git of the local git calls. It looks them up once for each table.
	gitTools func(ctx context.Context) (gitreads.Tools, error)
	// gitFolders holds the git folders of the projects with no clone.
	gitFolders *gitexec.Folders
}

// guard returns what confines the local git calls of the engine in the projects.
func (a adapters) guard(projects map[string]config.Project) gitexec.Guard {
	return gitexec.NewGuard(a.gitTools, func(folder string) bool {
		for name, project := range projects {
			if model.SafeName(name) == folder {
				return !project.SandboxByDefault()
			}
		}

		return false
	}, a.gitFolders)
}

// started returns the table that an engine starts with: the writer credentials are read, and the developer folder is found and checked.
func (a adapters) started(ctx context.Context, cfg config.Config, opts flow.Options) (adapters, error) {
	if err := a.startWriters(ctx, cfg, opts); err != nil {
		return a, flow.StartFailure(ctx, err)
	}

	var err error

	a.developer, err = a.developerFolder(cfg)

	return a, err
}

// startWriters reads the writer and tracker tokens and asks the forges for what the projects need. The start of an engine and doctor both call it.
func (a adapters) startWriters(ctx context.Context, cfg config.Config, opts flow.Options) error {
	// The version is read first, because the start of the writers calls gh.
	if err := requireGhOfProjects(ctx, cfg); err != nil {
		return err
	}

	return a.writers.start(ctx, cfg, opts)
}

// hostFleets is the fleet of each build host, by provider and cluster name.
type hostFleets struct {
	mu    sync.Mutex
	hosts map[string]*host.Fleet
}

// of returns the fleet of the host, and makes it the first time.
func (h *hostFleets) of(provider model.HostProvider, cluster string) *host.Fleet {
	h.mu.Lock()
	defer h.mu.Unlock()

	key := string(provider) + "/" + cluster
	if h.hosts[key] == nil {
		h.hosts[key] = host.NewFleet()
	}

	return h.hosts[key]
}

// registration is what the entries of one kind share: what the config reads, and the version check of each program the adapter needs, by tool name.
type registration struct {
	config.Entry
	versions map[string]func(context.Context) error
}

// trackerAdapter is the registration of a tracker: the constructor, and the opener of the item list when the tracker holds one locally.
type trackerAdapter struct {
	registration
	build trackerBuilder
	// check says why the tracker cannot be built. A nil check builds the tracker.
	check func(ctx context.Context, project model.Project) error
	// items opens the item list of the tracker. It is nil for a tracker that keeps its items elsewhere.
	items cli.ItemOpener
}

// claimsAdapter is the registration of a claim store: the opener, and the check that opens no file.
type claimsAdapter struct {
	registration
	open  func(ctx context.Context, project model.Project) (claimStore, error)
	check func(project model.Project) error
}

// forgeAdapter is the registration of a forge: the constructor and the CI files that a merge guards.
type forgeAdapter struct {
	registration
	build func(model.Project) (forge.Forge, error)
	ci    ciPolicy
}

// ciPolicy is what a forge says about its CI files: the paths that need a token that can change CI (a folder ends in a slash), and the command that gives the token that right.
// An empty fix means the forge has no such command. webCommitter is the login that the forge commits with for a change in its web page. Empty means the forge has none.
type ciPolicy struct {
	paths        []string
	fix          string
	webCommitter string
}

// ciOf returns the CI policy of the forge. A forge with no entry has none.
func (a adapters) ciOf(name model.ForgeName) ciPolicy {
	return a.forges[name].ci
}

// agentAdapter is the registration of an agent: its constructor and its doctor fix texts. The usage read is a method of the adapter that build returns.
// An agent with no constructor has no adapter: its runners are valid in the config and do not start.
// reportsUsage is true when the CLI reports the plan limits of a login, so the doctor checks them for a runner of the agent.
type agentAdapter struct {
	registration
	build        func() agent.Adapter
	reportsUsage bool
	configFix    func(string) string
	tokenFix     func(string) string
	setup        initSetup
}

// initSetup is what beehest init writes and says for an agent: the product name, the login folder of the runner, the model, and for an agent with no
// model the way to see the names.
type initSetup struct {
	title, dir, model, listModels string
}

// hostAdapter is the registration of a host provider: the constructor and the sentinel errors of a failed run.
type hostAdapter struct {
	registration
	build     func(model.Project) (host.Host, error)
	sentinels []error
}

// defaultDiskPoll is the gap between two disk readings of a job that waits for space.
const defaultDiskPoll = 30 * time.Second

// claimStore is the claim rows of one project and the way to end its use. closer is nil for a store that holds no file.
type claimStore struct {
	claim.Rows

	closer io.Closer
}

// Close ends the use of the store.
func (c claimStore) Close() error {
	if c.closer == nil {
		return nil
	}

	return c.closer.Close()
}

// skyTimeout is the longest one sky call may run. A launch with a set-up command also waits for the set-up, so it gets `host.max_run` more.
const skyTimeout = 30 * time.Minute

// exampleRunner is the line that the pick shows for a config with no runner.
const exampleRunner = `runner(name = "claude", agent = "claude", config_dir = "~/.claude")`

var errEmptyRunners = errors.New("runners.star has no runner. Add one, for example " + exampleRunner)

// defaultAgent returns the agent of a step that names no runner, and whether it reports usage: the agent of the first runner whose agent reports
// usage, else of the first runner. It returns "" for no runner.
func defaultAgent(runners []model.Runner, agents map[model.Agent]agentAdapter) (model.Agent, bool) {
	for _, runner := range runners {
		if agents[runner.Agent].reportsUsage {
			return runner.Agent, true
		}
	}

	if len(runners) == 0 {
		return "", false
	}

	return runners[0].Agent, false
}

// agentEntries returns the agent entries. env is the environment of the caller, which the usage read of an agent passes to its CLI.
// The codex, gemini and opencode entries have no doctor fix text.
func agentEntries(env map[string]string) map[model.Agent]agentAdapter {
	return map[model.Agent]agentAdapter{
		claude.Name: {
			build:        func() agent.Adapter { return claude.New(env).Under(usageLayer(env["PATH"])) },
			reportsUsage: true,
			configFix:    claude.ConfigFix,
			tokenFix:     claude.TokenFix,
			setup:        initSetup{title: "Claude Code", dir: "~/.claude", model: "sonnet"},
		},
		codex.Name:  {build: func() agent.Adapter { return codex.New() }, setup: initSetup{title: "Codex", dir: "~/.codex", listModels: "Open codex and type /model to see the names"}},
		gemini.Name: {build: func() agent.Adapter { return gemini.New(gemini.SystemPolicies(runtime.GOOS)) }, setup: initSetup{title: "the Gemini CLI", dir: "~", listModels: "Open gemini and type /model to see the names"}},
		opencode.Name: {
			registration: registration{Entry: config.Entry{NoBaseURLNote: "OpenCode reads the address of its model server from its own opencode.json."}},
			build:        func() agent.Adapter { return opencode.New() },
			setup:        initSetup{title: "OpenCode", dir: "~/.local/share", listModels: "List the names with `opencode models`"},
		},
	}
}

// beadsRegistration is what the beads tracker and the beads claim store share: the block they declare, the program they need and its version check.
func beadsRegistration(bd proc.Runner) registration {
	return registration{
		Entry:    config.Entry{Block: blockOf(beads.Block()), Tools: []string{beads.Tool}},
		versions: map[string]func(context.Context) error{beads.Tool: func(ctx context.Context) error { return beads.RequireBd(ctx, bd) }},
	}
}

// githubRegistration is what the GitHub tracker and the GitHub forge share: the repo key, and the program that the adapter names.
func githubRegistration(tool string) registration {
	return registration{Entry: config.Entry{Keys: []string{repoKey}, Tools: []string{tool}, Accounts: "github"}}
}

// requireGh refuses a gh of this machine that is too old for beehest.
func requireGh(ctx context.Context) error {
	runner := proc.NewExecRunner(forgegithub.Tool, "")
	runner.Timeout = startLimit
	// As in the start check of doctor, gh writes no ID file in this call.
	runner.Env = []string{"DO_NOT_TRACK=1"}

	return forgegithub.RequireGh(ctx, runner)
}

// requireGhOfProjects refuses a start over a gh that is too old for a project that needs it. A later call of that gh fails with a text about something else.
// As doctor does, it reads the version only of a gh that is there: a missing one fails the first call that needs it, and stops no other project.
func requireGhOfProjects(ctx context.Context, cfg config.Config) error {
	if _, err := proc.LookPath(forgegithub.Tool, ""); err != nil {
		return nil
	}

	for _, name := range slices.Sorted(maps.Keys(cfg.Projects)) {
		if !slices.Contains(cfg.Projects[name].Tools, forgegithub.Tool) {
			continue
		}

		if err := requireGh(ctx); err != nil {
			return fmt.Errorf("project %s: %w", name, err)
		}

		return nil
	}

	return nil
}

// repoKey is the project key that the GitHub tracker and the GitHub forge require.
const repoKey = "repo"

// newAdapters returns the table. bd is the command line of beads, for the beads tracker and the claim store.
// state returns the state folder, for the local tracker and the local claim store. env is the environment of the caller, for the usage read of the agents.
func newAdapters(bd proc.Runner, state func() (string, error), env map[string]string) adapters {
	return newAdaptersFor(bd, state, env, sync.OnceValues(func() (config.Database, error) { return config.DatabaseOf(env) }))
}

// databaseHeld returns the answer of a database that the caller parsed already.
func databaseHeld(database config.Database) func() (config.Database, error) {
	return func() (config.Database, error) { return database, nil }
}

// newAdaptersFor returns the table like newAdapters. database returns the one Database that the local tracker and the local claim store open, so they share its pool.
// A caller that must not give the whole environment to the Trello loader and the usage read passes env nil.
func newAdaptersFor(bd proc.Runner, state func() (string, error), env map[string]string, database func() (config.Database, error)) adapters {
	roles := &writers{}

	table := adapters{
		trackers: trackerEntries(bd, state, roles, env, database),
		claims:   claimsEntries(bd, state, database),
		forges:   forgeEntries(roles),
		agents:   agentEntries(env),
		bd:       bd,
		state:    state,
		writers:  roles,
		diskPoll: defaultDiskPoll,
		fleets:   &hostFleets{hosts: map[string]*host.Fleet{}},
		runLog:   &runLog{out: os.Stderr},
		gitTools: gitreads.EngineTools(config.ProcessEnv()["PATH"]), gitFolders: &gitexec.Folders{},
	}

	// A host that creates its machine clones the project for its set-up, so it asks the forge table for the clone URL.
	table.hosts = hostEntries(table.forge, state, table.runLog, proc.NewExecRunner("ssh", ""))
	// The start check asks the forge of each project with a writer whether its token can change CI.
	roles.forges = table.forge

	return table
}

// forgeEntries returns the forge entries, each with the CI files of its forge and the command that gives a token the right to change them.
func forgeEntries(roles *writers) map[model.ForgeName]forgeAdapter {
	instance := forgejoEntry(roles)

	return map[model.ForgeName]forgeAdapter{
		forgegithub.Name: {
			registration: githubRegistration(forgegithub.Tool),
			build:        func(project model.Project) (forge.Forge, error) { return newGithubForge(roles, project) },
			ci:           ciPolicy{paths: []string{forgegithub.WorkflowDir}, fix: forgegithub.WorkflowFix, webCommitter: forgegithub.WebCommitter},
		},
		forgejo.Name:      instance,
		forgejo.GiteaName: instance,
	}
}

// forgejoEntry is the entry that the names forgejo and gitea share: one adapter for both.
func forgejoEntry(roles *writers) forgeAdapter {
	return forgeAdapter{
		registration: registration{Entry: config.Entry{Keys: []string{repoKey}, Block: blockOf(forgejo.Block()), Accounts: "forgejo"}},
		build: func(project model.Project) (forge.Forge, error) {
			built, err := newForgejoForge(roles, project)
			if err != nil {
				return nil, err
			}

			return built, nil
		},
		ci: ciPolicy{paths: forgejo.WorkflowDirs()},
	}
}

// trackerEntries returns the tracker entries. env is the environment of the caller, which the Trello tracker passes to the loader of its credential files.
func trackerEntries(bd proc.Runner, state func() (string, error), roles *writers, env map[string]string, database func() (config.Database, error)) map[model.TrackerName]trackerAdapter {
	return map[model.TrackerName]trackerAdapter{
		local.Tracker:  localTracker(state, database),
		trello.Tracker: trelloTracker(env),
		beads.Tracker: {registration: withClaim(beadsRegistration(bd), config.BlockClaim(beads.BlockName, beads.BlockPrefix)), build: func(_ context.Context, project model.Project) (store.Tracker, error) {
			return newBeads(bd, project)
		}},
		storegithub.Tracker: {registration: withClaim(githubRegistration(storegithub.Tool), config.NumbersClaim()), build: func(_ context.Context, project model.Project) (store.Tracker, error) {
			return newIssues(roles, project)
		}},
		jira.Tracker: jiraTracker(roles),
	}
}

// withClaim returns the registration with the item ids that its tracker owns. The forge and the claim store share a registration and claim no id.
func withClaim(reg registration, claim config.Claim) registration {
	reg.Claim = claim

	return reg
}

// trelloTracker is the entry of the Trello tracker. It keeps its items on Trello and not on disk, a card has no parent link, and a check builds it, so the files of its key and token are read.
func trelloTracker(env map[string]string) trackerAdapter {
	return trackerAdapter{
		registration: registration{Entry: config.Entry{Block: blockOf(trello.Block()), NoParents: true, Claim: config.PrefixClaim(trello.IDPrefix)}},
		build: func(ctx context.Context, project model.Project) (store.Tracker, error) {
			return newTrello(ctx, env, project)
		},
	}
}

func newTrello(ctx context.Context, env map[string]string, project model.Project) (store.Tracker, error) { //nolint:ireturn // the table stores constructors of the contract
	load := func(file string) (string, error) {
		return credential.Load(ctx, model.Credential{File: file}, env)
	}

	tracker, err := trello.New(project.Blocks[trello.BlockName], load, trello.Options{})
	if err != nil {
		return nil, err
	}

	return tracker, nil
}

// localTracker is the entry of the local tracker: it builds and lists over local.db, and a check opens no file.
func localTracker(state func() (string, error), database func() (config.Database, error)) trackerAdapter {
	return trackerAdapter{
		registration: registration{Entry: config.Entry{Claim: config.RestClaim()}},
		build: func(ctx context.Context, project model.Project) (store.Tracker, error) {
			return openLocalTracker(ctx, state, database, project)
		},
		check: func(context.Context, model.Project) error { return nil },
		items: func(ctx context.Context, project model.Project) (cli.ItemStore, error) {
			return openLocalItems(ctx, state, database, project)
		},
	}
}

// openLocalTracker opens local.db as the tracker of the project. A failed open gives a nil interface, not a nil pointer inside one.
func openLocalTracker(ctx context.Context, state func() (string, error), database func() (config.Database, error), project model.Project) (store.Tracker, error) { //nolint:ireturn // the table stores constructors of the contract
	opened, err := openLocal(ctx, state, database, project)
	if err != nil {
		return nil, err
	}

	return opened, nil
}

// openLocalItems opens local.db as the item list of the project. A failed open gives a nil interface, not a nil pointer inside one.
func openLocalItems(ctx context.Context, state func() (string, error), database func() (config.Database, error), project model.Project) (cli.ItemStore, error) { //nolint:ireturn // the opener returns the list through the interface of the command line
	opened, err := openLocal(ctx, state, database, project)
	if err != nil {
		return nil, err
	}

	return opened, nil
}

// claimsEntries returns the claim store entries.
func claimsEntries(bd proc.Runner, state func() (string, error), database func() (config.Database, error)) map[model.ClaimsName]claimsAdapter {
	return map[model.ClaimsName]claimsAdapter{
		local.Claims: {
			open: func(ctx context.Context, project model.Project) (claimStore, error) {
				return openLocalClaims(ctx, state, database, project)
			},
			check: func(model.Project) error { return nil },
		},
		beads.Claims: {
			registration: beadsRegistration(bd),
			open:         func(_ context.Context, project model.Project) (claimStore, error) { return newBeadsClaims(bd, project) },
			check: func(project model.Project) error {
				_, err := newBeadsClaims(bd, project)

				return err
			},
		},
	}
}

// hostEntries returns the host provider entries. forges finds the forge of a project, for the clone URL of a set-up. state returns the state folder, which holds the sockets of the shared ssh connections.
// Each host logs to the logger of log. The ssh host runs over remote, with the extra options.
func hostEntries(forges func(model.Project) (forge.Forge, error), state func() (string, error), log *runLog, remote proc.Runner, extra ...ssh.Option) map[model.HostProvider]hostAdapter {
	return map[model.HostProvider]hostAdapter{
		skypilot.Name: {
			registration: registration{Entry: config.Entry{Block: blockOf(skypilot.Block()), Idle: true, StartsWithOwnerCredentials: true}},
			build:        skyPilotBuild(forges, log),
			sentinels:    []error{skypilot.ErrConfig, link.ErrConfig},
		},
		ssh.Name: {
			registration: registration{Entry: config.Entry{Block: blockOf(ssh.Block()), Admission: true, WholeHost: true, Cleanup: true}},
			build: func(project model.Project) (host.Host, error) {
				return sshHostOn(project, state, remote, log.logger(), extra...)
			},
			sentinels: []error{link.ErrConfig, ssh.ErrLinger, ssh.ErrSystemd, ssh.ErrDraining},
		},
		slurm.Name: {
			registration: registration{Entry: config.Entry{Block: blockOf(slurm.Block())}},
			build:        slurmBuild(state, remote, log),
			sentinels:    []error{link.ErrConfig},
		},
	}
}

// skyPilotBuild and slurmBuild give the builders of the two hosts, each with the logger that log holds at the time of the build.
func skyPilotBuild(forges func(model.Project) (forge.Forge, error), log *runLog) func(model.Project) (host.Host, error) {
	return func(project model.Project) (host.Host, error) {
		return newSkyPilotHost(project, forges, skypilot.WithLogger(log.logger()))
	}
}

func slurmBuild(state func() (string, error), remote proc.Runner, log *runLog) func(model.Project) (host.Host, error) {
	return func(project model.Project) (host.Host, error) {
		return newSlurmHost(project, state, remote, slurm.WithLogger(log.logger()))
	}
}

// blockOf returns the address of a declared block, for the registry entry that holds it.
func blockOf(declared config.Block) *config.Block { return &declared }

// registry returns the names, keys and tools of the table as the config reads them.
func (a adapters) registry() config.Adapters {
	agents := configEntries(a.agents, agentAdapter.entryOf)

	for name, entry := range agents {
		if built := a.agent(name); built != nil {
			agents[name] = withProfile(*entry, built.Profile())
		}
	}

	return config.Adapters{
		Trackers: configEntries(a.trackers, trackerAdapter.entryOf),
		Claims:   configEntries(a.claims, claimsAdapter.entryOf),
		Forges:   configEntries(a.forges, forgeAdapter.entryOf),
		Hosts:    configEntries(a.hosts, hostAdapter.entryOf),
		Agents:   agents,
	}
}

// withProfile returns the config entry of an agent with what its profile says.
func withProfile(entry config.Entry, profile agent.Profile) *config.Entry {
	entry.LoadsSkills = profile.SkillLine != nil
	entry.SubagentsEdit = profile.SubagentsEdit
	entry.Windows = profile.Windows
	entry.NoCost = !profile.StreamsCost
	entry.LoginVars, entry.BaseURL = profile.LoginVars(), profile.ModelServer != nil

	return &entry
}

// entryOf returns the config entry of the registration.
func (r registration) entryOf() *config.Entry { return &r.Entry }

// configEntries returns the config entry of each adapter of one kind, by name.
func configEntries[K comparable, A any](table map[K]A, entry func(A) *config.Entry) map[K]*config.Entry {
	entries := make(map[K]*config.Entry, len(table))

	for name, adapter := range table {
		entries[name] = entry(adapter)
	}

	return entries
}

// trackerBuilder builds the tracker of a project. The context is for the adapter that opens a file.
type trackerBuilder func(context.Context, model.Project) (store.Tracker, error)

// openLocalClaims opens local.db in the state folder for the claim rows of the project.
func openLocalClaims(ctx context.Context, state func() (string, error), database func() (config.Database, error), project model.Project) (claimStore, error) {
	rows, err := openLocal(ctx, state, database, project)
	if err != nil {
		return claimStore{}, err
	}

	return claimStore{Rows: rows, closer: rows}, nil
}

// newBeadsClaims builds the beads claim store of the project. It holds no file, so the store has no closer. A check builds the store and drops it.
func newBeadsClaims(bd proc.Runner, project model.Project) (claimStore, error) {
	rows, err := beads.New(bd, project.Blocks[beads.BlockName])
	if err != nil {
		return claimStore{}, err
	}

	return claimStore{Rows: rows}, nil
}

// openLocal opens the local store for the project: local.db in the state folder, or the database that BEEHEST_DATABASE_URL names.
func openLocal(ctx context.Context, state func() (string, error), databaseOf func() (config.Database, error), project model.Project) (*local.Store, error) {
	database, err := databaseOf()
	if err != nil {
		return nil, err
	}

	dir, err := state()
	if err != nil {
		return nil, err
	}

	return local.Open(ctx, database, dir, project.Name, time.Now)
}

// startLockFolder is the folder of the start locks of SkyPilot hosts, one for each user of this machine, as the SkyPilot state is.
func startLockFolder() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("find the folder of the start locks: %w", err)
	}

	return filepath.Join(cache, "beehest", "host-starts"), nil
}

// skyPilotOptions returns the options of a SkyPilot host: the folder of the start locks and, for a project with a set-up command, a checkout: the clone source of the project (its source, else the URL of its forge) at its base branch.
func skyPilotOptions(project model.Project, forges func(model.Project) (forge.Forge, error)) ([]skypilot.Option, error) {
	locks, err := startLockFolder()
	if err != nil {
		return nil, err
	}

	options := []skypilot.Option{skypilot.WithStartLocks(locks)}
	if project.Host.SetupCommand == "" {
		return options, nil
	}

	url, err := worktree.CloneSource(project, forges)
	if err != nil {
		return nil, fmt.Errorf("find the repository of project %s for its set-up command: %w", project.Name, err)
	}

	return append(options, skypilot.WithCheckout(project.Name, project.BaseBranch, url)), nil
}

// newSkyPilotHost builds the host of a SkyPilot cluster.
func newSkyPilotHost(project model.Project, forges func(model.Project) (forge.Forge, error), extra ...skypilot.Option) (host.Host, error) { //nolint:ireturn // the table stores constructors of the contract
	return newSkyPilotHostWithin(project, forges, skyTimeout, extra...)
}

// newSkyPilotHostWithin is newSkyPilotHost with the time limit of one sky call. It is also the time that a launch has to make the machine.
func newSkyPilotHostWithin(project model.Project, forges func(model.Project) (forge.Forge, error), limit time.Duration, extra ...skypilot.Option) (host.Host, error) { //nolint:ireturn // as newSkyPilotHost
	options, err := skyPilotOptions(project, forges)
	if err != nil {
		return nil, err
	}

	sky, launch := skyRunners(*project.Host, limit)
	options = append(append(options, skypilot.WithLaunchRunner(launch)), extra...)

	h, err := skypilot.New(project.BuildHost, *project.Host, sky, proc.NewExecRunner("ssh", ""), options...)
	if err != nil {
		return nil, err
	}

	return h, nil
}

// skyRunners returns the runner of a sky call and the runner of a launch. A launch prints the whole log of the setup, and beehest reads it only
// to name a failure, so a long log keeps its end and fails no launch.
func skyRunners(block model.HostConfig, limit time.Duration) (sky, launch proc.ExecRunner) {
	sky = proc.ExecRunner{Binary: "sky", Timeout: limit}
	launch = sky
	launch.KeepEnd = model.OutputLimit

	if block.SetupCommand != "" {
		launch.Timeout += block.MaxRun
	}

	return sky, launch
}

// runLog is the logger of the engine run, for the adapters that log. Until an engine binds its logger, it gives a text logger on out.
type runLog struct {
	out   io.Writer
	bound atomic.Pointer[slog.Logger]
}

// use binds the logger of the engine.
func (r *runLog) use(log *slog.Logger) { r.bound.Store(log) }

// logger returns the bound logger of the engine, or a text logger on out when no engine is bound.
func (r *runLog) logger() *slog.Logger {
	if bound := r.bound.Load(); bound != nil {
		return bound
	}

	return slog.New(slog.NewTextHandler(r.out, nil))
}

// bindRunLog binds the logger of a built engine to the table, and returns the engine and the error as given.
func (a adapters) bindRunLog(engine *flow.Engine, err error) (*flow.Engine, error) {
	if err == nil {
		a.runLog.use(engine.Logger())
	}

	return engine, err
}

// sshHostOn builds the host of a machine that the owner provides, over a runner of the ssh command line, with the log and the extra options. It runs no ssh: the first call to the machine is Up.
func sshHostOn(project model.Project, state func() (string, error), runner proc.Runner, log *slog.Logger, extra ...ssh.Option) (host.Host, error) { //nolint:ireturn // the table stores constructors of the contract
	h, err := ssh.New(project.BuildHost, *project.Host, runner, append([]ssh.Option{ssh.WithLogger(log), ssh.WithControlFolder(folderOf(state))}, extra...)...)
	if err != nil {
		return nil, err
	}

	return h, nil
}

// newSlurmHost builds the host of a Slurm cluster that the owner provides, reached at its head node over a runner of the ssh command line. It runs no ssh: the first call is Up.
func newSlurmHost(project model.Project, state func() (string, error), runner proc.Runner, extra ...slurm.Option) (host.Host, error) { //nolint:ireturn // the table stores constructors of the contract
	h, err := slurm.NewHost(project.BuildHost, *project.Host, runner, append([]slurm.Option{slurm.WithControlFolder(folderOf(state))}, extra...)...)
	if err != nil {
		return nil, err
	}

	return h, nil
}

// folderOf returns the function that makes the folder of the shared connections. A host calls it only when it shares a connection, so the build and the check of any other host leave the state folder alone.
func folderOf(state func() (string, error)) func() (string, error) {
	return func() (string, error) { return controlFolder(state) }
}

// controlFolder makes the folder in the state folder that holds the sockets of the shared ssh connections. A table with no state folder gives none, and the hosts open one connection for each call.
func controlFolder(state func() (string, error)) (string, error) {
	if state == nil {
		return "", nil
	}

	dir, err := state()
	if err != nil {
		return "", err
	}

	return link.ControlFolder(dir)
}

func newBeads(bd proc.Runner, project model.Project) (store.Tracker, error) { //nolint:ireturn // the table stores constructors of the contract
	tracker, err := beads.New(bd, project.Blocks[beads.BlockName])
	if err != nil {
		return nil, err
	}

	return tracker, nil
}

func newIssues(roles *writers, project model.Project) (store.Tracker, error) { //nolint:ireturn // the table stores constructors of the contract
	runner, err := roles.runner(project)
	if err != nil {
		return nil, err
	}

	issues, err := storegithub.New(project.Repo, runner)
	if err != nil {
		return nil, err
	}

	return issues.Trusting(project.TrustedAuthors), nil
}

func newGithubForge(roles *writers, project model.Project) (forge.Forge, error) { //nolint:ireturn // the table stores constructors of the contract
	runner, err := roles.runner(project)
	if err != nil {
		return nil, err
	}

	gh, err := forgegithub.New(project.Repo, runner)
	if err != nil {
		return nil, err
	}

	return gh.Trusting(project.TrustedAuthors).HeldBy(project.MergeHolders), nil
}

// newForgejoForge builds the forge of a project on a Forgejo or Gitea instance. The instance has no program that holds a login, so the project must declare a writer credential, and its token is the one credential of every call.
func newForgejoForge(roles *writers, project model.Project) (*forgejo.Forge, error) {
	if !project.HasWriter() {
		return nil, fmt.Errorf("project %s: the %s forge needs a writer credential, because the instance has no login that the owner could read. Declare credentials for the writer role", project.Name, project.Forge)
	}

	role, found := roles.of(project.Name)
	if !found {
		return nil, fmt.Errorf("project %s: %w", project.Name, reach.ErrNotLoaded)
	}

	built, err := forgejo.FromBlock(project.Blocks[forgejo.BlockName], project.Repo, role.token)
	if err != nil {
		return nil, fmt.Errorf("project %s: %w", project.Name, err)
	}

	return built.Trusting(project.TrustedAuthors), nil
}

// tracker builds the tracker the project names.
func (a adapters) tracker(ctx context.Context, project model.Project) (store.Tracker, error) { //nolint:ireturn // the table builds whichever adapter the project names
	entry, found := a.trackers[project.Tracker]
	if !found {
		return nil, fmt.Errorf("project %s: no tracker adapter named %q", project.Name, project.Tracker)
	}

	return entry.build(ctx, project)
}

// issueReads builds the GitHub access that the GitHub tracker of the project uses: its repository and the runner of its role. The read of who wrote an
// issue goes through it, so it needs no forge key.
func (a adapters) issueReads(project model.Project) (forge.Forge, error) { //nolint:ireturn // the same constructor as the forge entry
	return newGithubForge(a.writers, project)
}

// forge builds the forge the project names. A project with no forge gets an error that matches forge.ErrNoForge.
func (a adapters) forge(project model.Project) (forge.Forge, error) { //nolint:ireturn // the table builds whichever adapter the project names
	if project.Forge == "" {
		return nil, fmt.Errorf("project %s: %w; set forge = \"github\" in the project file", project.Name, forge.ErrNoForge)
	}

	entry, found := a.forges[project.Forge]
	if !found {
		return nil, fmt.Errorf("project %s: no forge adapter named %q", project.Name, project.Forge)
	}

	return entry.build(project)
}

// host builds the build host the project names, with the disk floor. A project with no host block builds locally and has none.
func (a adapters) host(project model.Project) (host.Host, error) { //nolint:ireturn // the host block names the adapter to build
	built, err := a.buildHost(project)
	if err != nil {
		return nil, err
	}

	wait := time.Duration(project.Host.DiskWaitMinutes) * time.Minute

	return host.WithDiskWait(built, project.Host.DiskFloorGB, wait, a.diskPoll, a.fleets.of(project.Host.Provider, project.BuildHost)), nil
}

// buildHost builds the host of the adapter that the host block names, with no wrapper.
func (a adapters) buildHost(project model.Project) (host.Host, error) { //nolint:ireturn // the host block names the adapter to build
	if project.Host == nil || project.Host.Local {
		return nil, fmt.Errorf("project %s: no host block of a cluster, so no build host", project.Name)
	}

	entry, found := a.hosts[project.Host.Provider]
	if !found {
		return nil, fmt.Errorf("project %s: no host adapter named %q", project.Name, project.Host.Provider)
	}

	return entry.build(project)
}

// credentialCheck is a build host that checks what ssh would give it of the credentials of the owner.
type credentialCheck interface {
	CheckCredentials(ctx context.Context) error
}

// checkHosts builds the host of each cluster that has a host block, and runs the credential check of each one whose block is credentials = "none".
func (a adapters) checkHosts(ctx context.Context, project model.Project) error {
	for _, cluster := range project.HostedClusters() {
		on := project.On(cluster)

		built, err := a.buildHost(on)
		if err != nil {
			return err
		}

		if err = checkCredentials(ctx, on, built); err != nil {
			return err
		}
	}

	return nil
}

// checkCredentials runs the credential check of a host declared credentials = "none". A provider without the check is refused, never skipped.
func checkCredentials(ctx context.Context, project model.Project, built host.Host) error {
	if project.Host.Credentials != model.HostCredentialsNone {
		return nil
	}

	// The host contract holds no credential check; each provider of the table adds its own.
	checker, ok := built.(credentialCheck)
	if !ok {
		return fmt.Errorf("project %s: the host provider %q cannot check credentials = \"none\". Remove the key, or use the ssh or slurm provider", project.Name, project.Host.Provider)
	}

	return checker.CheckCredentials(ctx)
}

// agent builds the adapter of the agent. It returns nil for an agent that has no adapter, and a run with no adapter does not start.
func (a adapters) agent(name model.Agent) agent.Adapter { //nolint:ireturn // the table builds whichever adapter the runner names
	entry, found := a.agents[name]
	if !found || entry.build == nil {
		return nil
	}

	return entry.build()
}

// toolVersions returns the version check of each tool that an entry declares, by tool name.
func (a adapters) toolVersions() map[string]func(context.Context) error {
	checks := map[string]func(context.Context) error{}

	for _, entry := range a.trackers {
		maps.Copy(checks, entry.versions)
	}

	for _, entry := range a.claims {
		maps.Copy(checks, entry.versions)
	}

	return checks
}

// logins returns the usage read of each agent that has an adapter and reports usage, by agent.
func (a adapters) logins() map[model.Agent]func(context.Context, model.Runner) model.Reading {
	logins := map[model.Agent]func(context.Context, model.Runner) model.Reading{}

	for name, entry := range a.agents {
		if entry.build != nil && entry.reportsUsage {
			logins[name] = entry.build().ReadUsage
		}
	}

	return logins
}

// configFixes returns the fix of the config folder of each agent that declares one, by agent.
func (a adapters) configFixes() map[model.Agent]func(string) string {
	fixes := map[model.Agent]func(string) string{}

	for name, entry := range a.agents {
		if entry.configFix != nil {
			fixes[name] = entry.configFix
		}
	}

	return fixes
}

// tokenFixes returns the fix of the Keychain entry of each agent that declares one, by agent.
func (a adapters) tokenFixes() map[model.Agent]func(string) string {
	fixes := map[model.Agent]func(string) string{}

	for name, entry := range a.agents {
		if entry.tokenFix != nil {
			fixes[name] = entry.tokenFix
		}
	}

	return fixes
}

// readUsage reads the usage of one runner through the adapter of its agent. A runner of an agent with no entry is unknown, so the pool pick never chooses it.
func readUsage(entries map[model.Agent]agentAdapter) pool.Reader {
	return func(ctx context.Context, runner model.Runner) model.Reading {
		entry, found := entries[runner.Agent]
		if !found || entry.build == nil {
			return agent.NoUsage(runner.Agent)
		}

		return entry.build().ReadUsage(ctx, runner)
	}
}

// hostErrors lists the sentinel errors that the host entries declare, each once, in the order of the provider names.
func (a adapters) hostErrors() []error {
	var sentinels []error

	for _, name := range slices.Sorted(maps.Keys(a.hosts)) {
		for _, sentinel := range a.hosts[name].sentinels {
			if !slices.Contains(sentinels, sentinel) {
				sentinels = append(sentinels, sentinel)
			}
		}
	}

	return sentinels
}

// leases opens the claim store the project names: the beads rows, or the claim rows of local.db. The caller closes it.
func (a adapters) leases(ctx context.Context, project model.Project) (claimStore, error) {
	entry, found := a.claims[project.Claims]
	if !found {
		return claimStore{}, fmt.Errorf("project %s: no claim store named %q", project.Name, project.Claims)
	}

	return entry.open(ctx, project)
}

// itemOpener returns what the command line calls to open the item list of a project, by the tracker that owns the list. The caller closes the list.
func (a adapters) itemOpener() map[model.TrackerName]cli.ItemOpener {
	openers := map[model.TrackerName]cli.ItemOpener{}

	for name, entry := range a.trackers {
		if entry.items != nil {
			openers[name] = entry.items
		}
	}

	return openers
}

// checkTrackerAndForge says why the tracker or the forge of the project cannot be built. The local tracker needs no file, so a check leaves the state folder alone.
func (a adapters) checkTrackerAndForge(ctx context.Context, project model.Project) error {
	entry, found := a.trackers[project.Tracker]
	if !found {
		return fmt.Errorf("project %s: no tracker adapter named %q", project.Name, project.Tracker)
	}

	if entry.check != nil {
		if err := entry.check(ctx, project); err != nil {
			return err
		}
	} else if _, err := entry.build(ctx, project); err != nil {
		return err
	}

	if project.Forge == "" {
		return nil
	}

	_, err := a.forge(project)

	return err
}

// checkClaims says why the claim store of the project cannot be built. It opens no file.
func (a adapters) checkClaims(project model.Project) error {
	entry, found := a.claims[project.Claims]
	if !found {
		return fmt.Errorf("project %s: no claim store named %q", project.Name, project.Claims)
	}

	return entry.check(project)
}

// check builds what the project names and reports why it cannot: the tracker, the forge, the build host and the claim store.
// A host declared credentials = "none" also gets its credential check, which reads the ssh config and connects to nothing.
// A local tracker and a local claim store open no file here. A project that names beads needs a bd that has leases and the guards of bd update, so check also refuses an older bd.
// A project that names no beads never calls bd. `beehest check config` calls check for each project.
func (a adapters) check(ctx context.Context, project model.Project) error {
	if err := tracksThroughForge(project); err != nil {
		return err
	}

	if err := a.checkTrackerAndForge(ctx, project); err != nil {
		return err
	}

	if err := a.checkClaims(project); err != nil {
		return err
	}

	if err := a.checkHosts(ctx, project); err != nil {
		return err
	}

	return a.checkTools(ctx, project)
}

// tracksThroughForge refuses a project whose GitHub tracker sits beside a forge of another kind: the tracker reads who wrote an issue through the GitHub forge.
func tracksThroughForge(project model.Project) error {
	if project.Tracker != storegithub.Tracker || project.Forge == "" || project.Forge == forgegithub.Name {
		return nil
	}

	return fmt.Errorf("project %s: the github tracker reads issues through the github forge, so forge = %q cannot go with it. Use another tracker, or forge = %q", project.Name, project.Forge, forgegithub.Name)
}

// checkTools runs the version check of each tool that the project needs, in the order of project.Tools. A tool with no version check passes.
func (a adapters) checkTools(ctx context.Context, project model.Project) error {
	versions := a.toolVersions()

	for _, tool := range project.Tools {
		if versionCheck := versions[tool]; versionCheck != nil {
			if err := versionCheck(ctx); err != nil {
				return err
			}
		}
	}

	return nil
}

// initAgents gives beehest init the agents of the table.
func initAgents(agents map[model.Agent]agentAdapter) cli.InitAgents {
	made := cli.InitAgents{Default: func(runners []model.Runner) model.Agent {
		kind, _ := defaultAgent(runners, agents)

		return kind
	}}

	for _, name := range slices.Sorted(maps.Keys(agents)) {
		entry := agents[name]
		profile := entry.build().Profile()
		made.List = append(made.List, cli.InitAgent{
			Name: name, Title: entry.setup.title, Binary: profile.Binary, ConfigDir: entry.setup.dir, Model: entry.setup.model, ListModels: entry.setup.listModels,
			OwnSandbox: !profile.Sandbox && !profile.Confine, NeedsPrice: !profile.CapsCost(),
		})
	}

	return made
}
