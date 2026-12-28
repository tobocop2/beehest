package config

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

// ArgKind is the kind of one argument of an adapter block.
type ArgKind int

const (
	// TextArg is a string argument.
	TextArg ArgKind = iota
	// WholeArg is a whole-number argument.
	WholeArg
	// BoolArg is a True or False argument.
	BoolArg
)

// Arg is one argument of an adapter block: its key, its kind and whether the call may leave it out.
type Arg struct {
	Key      string
	Kind     ArgKind
	Optional bool
}

// Block is the schema of an adapter block, as the adapter package declares it: the name of the call and its arguments.
type Block struct {
	Name string
	Args []Arg
}

// spec returns the loader schema of the block: the argument names with the optional mark.
func (b Block) spec() spec {
	args := make([]string, len(b.Args))
	for i, arg := range b.Args {
		args[i] = arg.Key
		if arg.Optional {
			args[i] += "?"
		}
	}

	return spec{b.Name, args}
}

// call returns the call that a project writes for the block, with its required arguments as placeholders: prefix = ...
func (b Block) call() string {
	var args []string

	for _, arg := range b.Args {
		if !arg.Optional {
			args = append(args, arg.Key+" = ...")
		}
	}

	return fmt.Sprintf("%s(%s)", b.Name, strings.Join(args, ", "))
}

// required says whether the block has an argument that the call must give.
func (b Block) required() bool {
	return slices.ContainsFunc(b.Args, func(arg Arg) bool { return !arg.Optional })
}

// Entry is one adapter of the registry: the block it declares, the project keys it requires, the programs it needs on the path and, for a host provider, whether beehest deletes its machine.
type Entry struct {
	// Block is the config block of the adapter. A nil Block declares none.
	Block *Block
	// Keys are the project keys that a project must set when it names the adapter, such as repo.
	Keys []string
	// Tools are the programs that the adapter needs on the path.
	Tools []string
	// Idle is true for a host provider that beehest deletes after idle_minutes.
	Idle bool
	// StartsWithOwnerCredentials is true for a host provider whose own start tool can forward the agent of the owner or copy the cloud credentials of the owner to the machine. Such a provider refuses credentials = "none".
	StartsWithOwnerCredentials bool
	// NoCost is true for an agent whose runs report no cost, so a counted window of that agent cannot use the unit usd.
	NoCost bool
	// Admission is true for a host provider whose jobs wait for a slot while the host is over its load or memory pressure, and whose job unit takes a soft memory limit.
	// Only such a provider takes host.max_memory_pressure, host.target_load and host.slot_memory.
	Admission bool
	// WholeHost is true for a host provider that can give one job the whole host. Only such a provider takes "all" as the count of a slot class.
	WholeHost bool
	// Cleanup is true for a host provider that can run host.cleanup_command. Only such a provider takes the key.
	Cleanup bool
	// LoadsSkills is true for an agent whose CLI has a line that loads a skill before the first turn.
	LoadsSkills bool
	// SubagentsEdit is true for an agent whose subagents can edit files in a step with edits = False. A step that sets subagents = True too is refused on it.
	SubagentsEdit bool
	// Windows are the usage windows of an agent, from the shortest to the longest, each with the default cap. A pool cap names one of them. An agent that cannot report usage declares none.
	Windows []model.WindowSpec
	// BaseURL is true for an agent whose CLI takes the address of a model server from its runner.
	BaseURL bool
	// NoBaseURLNote ends the refusal of a base_url on an agent that takes none: where its CLI reads the address. It can be empty.
	NoBaseURLNote string
	// LoginVars are the variables that hold a login of the CLI of an agent. A project cannot name one in gate_env.
	LoginVars []string
	// NoParents is true for a tracker whose items have no parent link. A workflow that reads a parent on a project with such a tracker is refused.
	NoParents bool
	// NoReader is true for a tracker that cannot read comments or parents. A workflow that calls item_read on a project with such a tracker is refused.
	NoReader bool
	// Claim is the form of the item ids that a tracker owns. A tracker with no claim owns no id.
	Claim Claim
	// Accounts names the system whose accounts the adapter reads as authors with a login and a number. Two adapters with one name read the same accounts.
	// It is empty for an adapter that reads no such author, and trusted_authors does not reach it.
	Accounts string
}

// Adapters is the registry of every adapter of a build: the names that the config accepts, by kind, with the entry of each name.
type Adapters struct {
	Trackers map[model.TrackerName]*Entry
	Claims   map[model.ClaimsName]*Entry
	Forges   map[model.ForgeName]*Entry
	Hosts    map[model.HostProvider]*Entry
	Agents   map[model.Agent]*Entry

	// keyVars are the variables that hold the key of a model server of a loaded runner. No gate gets one.
	keyVars []string
}

// The tracker and the claim store of a project that names none. The registry must hold an adapter of each name.
const (
	defaultTracker = "local"
	defaultClaims  = "local"
)

// loginVars returns the login variables of every registered agent. A nil entry is skipped.
func (a Adapters) loginVars() []string {
	names := slices.Clone(a.keyVars)

	for _, entry := range a.Agents {
		if entry != nil {
			names = append(names, entry.LoginVars...)
		}
	}

	return names
}

// withKeyVars returns the registry with the key variables of the runners.
func (a Adapters) withKeyVars(runners []model.Runner) Adapters {
	for _, runner := range runners {
		if runner.APIKeyEnv != "" {
			a.keyVars = append(a.keyVars, runner.APIKeyEnv)
		}
	}

	return a
}

// noBaseURLNote returns the NoBaseURLNote of the agent with a space in front, or "".
func (a Adapters) noBaseURLNote(name model.Agent) string {
	if entry := a.Agents[name]; entry != nil && entry.NoBaseURLNote != "" {
		return " " + entry.NoBaseURLNote
	}

	return ""
}

// agentsWithBaseURL returns the sorted names of the registered agents whose runners take a base_url.
func (a Adapters) agentsWithBaseURL() []string {
	var names []string

	for name, entry := range a.Agents {
		if entry != nil && entry.BaseURL {
			names = append(names, string(name))
		}
	}

	slices.Sort(names)

	return names
}

// TrackerHasNoParents says whether the registered tracker has no parent link between its items. A name that no entry holds has parents.
func (a Adapters) TrackerHasNoParents(tracker model.TrackerName) bool {
	entry := a.Trackers[tracker]

	return entry != nil && entry.NoParents
}

// TrackersWithParents returns the sorted names of the registered trackers whose items have a parent link.
func (a Adapters) TrackersWithParents() []string {
	return a.trackersWhere(func(entry *Entry) bool { return !entry.NoParents })
}

// TrackersWithReaders returns the sorted names of the registered trackers that can read comments and parents.
func (a Adapters) TrackersWithReaders() []string {
	return a.trackersWhere(func(entry *Entry) bool { return !entry.NoReader })
}

// trackersWhere returns the sorted names of the registered trackers whose entry the test accepts. A nil entry is skipped.
func (a Adapters) trackersWhere(accept func(*Entry) bool) []string {
	var names []string

	for name, entry := range a.Trackers {
		if entry != nil && accept(entry) {
			names = append(names, string(name))
		}
	}

	slices.Sort(names)

	return names
}

// entriesOf returns the entries of the named adapters in the order tracker, claims, forge. An empty forge name has no entry.
func (a Adapters) entriesOf(tracker model.TrackerName, claims model.ClaimsName, forge model.ForgeName) []*Entry {
	entries := []*Entry{a.Trackers[tracker], a.Claims[claims]}
	if forge != "" {
		entries = append(entries, a.Forges[forge])
	}

	return entries
}

// registeredNames returns the names of a registry map in sorted order.
func registeredNames[T ~string](registered map[T]*Entry) []string {
	names := make([]string, 0, len(registered))
	for name := range registered {
		names = append(names, string(name))
	}

	slices.Sort(names)

	return names
}

// parseName returns the text when it is one of the registered names, or the refusal that lists the registered names.
func parseName(registered []string, kind string, text string) (string, error) {
	if slices.Contains(registered, text) {
		return text, nil
	}

	return "", fmt.Errorf("unknown %s %q: use one of %s", kind, text, strings.Join(registered, ", "))
}

// parseTracker returns the tracker that text names.
func (a Adapters) parseTracker(text string) (model.TrackerName, error) {
	name, err := parseName(registeredNames(a.Trackers), "tracker", text)

	return model.TrackerName(name), err
}

// parseClaims returns the claim store that text names.
func (a Adapters) parseClaims(text string) (model.ClaimsName, error) {
	name, err := parseName(registeredNames(a.Claims), "claims", text)

	return model.ClaimsName(name), err
}

// parseForge returns the forge that text names.
func (a Adapters) parseForge(text string) (model.ForgeName, error) {
	name, err := parseName(registeredNames(a.Forges), "forge", text)

	return model.ForgeName(name), err
}

// parseHostProvider returns the build host adapter that text names.
func (a Adapters) parseHostProvider(text string) (model.HostProvider, error) {
	name, err := parseName(registeredNames(a.Hosts), "host provider", text)

	return model.HostProvider(name), err
}

// parseAgent returns the agent that text names.
func (a Adapters) parseAgent(text string) (model.Agent, error) {
	name, err := parseName(registeredNames(a.Agents), "agent", text)

	return model.Agent(name), err
}

// projectBlocks returns the blocks that a project call holds, by name order: the blocks that the tracker, claim store and forge entries declare.
// Two entries that declare one name must declare one schema.
func (a Adapters) projectBlocks() ([]Block, error) {
	byName := map[string]Block{}

	err := errors.Join(gatherBlocks(a.Trackers, byName), gatherBlocks(a.Claims, byName), gatherBlocks(a.Forges, byName))
	if err != nil {
		return nil, err
	}

	return sortedBlocks(byName), nil
}

// hostBlocks returns the blocks that a host call holds, by name order: the blocks that the host entries declare.
// Two entries that declare one name must declare one schema.
func (a Adapters) hostBlocks() ([]Block, error) {
	byName := map[string]Block{}

	if err := gatherBlocks(a.Hosts, byName); err != nil {
		return nil, err
	}

	return sortedBlocks(byName), nil
}

// declaredBlocks returns the blocks of the project call and the blocks of the host call.
func (a Adapters) declaredBlocks() (project, host []Block, err error) {
	if project, err = a.projectBlocks(); err != nil {
		return nil, nil, err
	}

	host, err = a.hostBlocks()

	return project, host, err
}

// sortedBlocks returns the blocks in name order.
func sortedBlocks(byName map[string]Block) []Block {
	blocks := make([]Block, 0, len(byName))
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		blocks = append(blocks, byName[name])
	}

	return blocks
}

// blockArgs returns the optional argument of each block, in the order of the blocks.
func blockArgs(declared []Block) []string {
	args := make([]string, len(declared))
	for i, block := range declared {
		args[i] = block.Name + "?"
	}

	return args
}

// gatherBlocks adds the blocks that the entries declare to byName. Two entries that declare one name must declare the same arguments.
func gatherBlocks[T ~string](entries map[T]*Entry, byName map[string]Block) error {
	for _, entry := range entries {
		if entry.Block == nil {
			continue
		}

		declared := *entry.Block
		if known, seen := byName[declared.Name]; seen && !slices.Equal(known.Args, declared.Args) {
			return refuse("two adapters declare the `%s` block with different arguments. Report the adapters.", declared.Name)
		}

		byName[declared.Name] = declared
	}

	return nil
}
