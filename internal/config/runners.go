package config

import (
	"cmp"
	"errors"
	"maps"
	"math"
	"slices"
	"strings"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"

	"github.com/tobocop2/beehest/internal/model"
)

const (
	maxPercent        = 100.0
	defaultConcurrent = 2
)

// Pool holds the usage caps of one agent for the runner pool, in percent, by the name of the usage window. A runner at or over a cap is not picked.
// A window with no cap is not limited.
type Pool map[string]float64

// declaredWindows returns the usage windows that the agents of the registry declare, once for each name, sorted by name.
// Two agents that declare one name must declare one default cap.
func declaredWindows(adapters Adapters) ([]model.WindowSpec, error) {
	owners := map[string]model.Agent{}
	seen := map[string]model.WindowSpec{}

	for _, agent := range slices.Sorted(maps.Keys(adapters.Agents)) {
		for _, window := range adapters.Agents[agent].Windows {
			if first, declared := seen[window.Name]; declared && first.DefaultMax != window.DefaultMax {
				return nil, refuse("the agents `%s` and `%s` declare the usage window `%s` with the default caps %g and %g. Declare one default for the name.",
					owners[window.Name], agent, window.Name, first.DefaultMax, window.DefaultMax)
			}

			if _, declared := seen[window.Name]; !declared {
				owners[window.Name], seen[window.Name] = agent, window
			}
		}
	}

	return slices.SortedFunc(maps.Values(seen), func(a, b model.WindowSpec) int { return strings.Compare(a.Name, b.Name) }), nil
}

// defaultPools returns the caps of each agent that declares a usage window, each at the default of its window.
func defaultPools(adapters Adapters) map[model.Agent]Pool {
	pools := map[model.Agent]Pool{}

	for agent, entry := range adapters.Agents {
		if len(entry.Windows) == 0 {
			continue
		}

		pool := Pool{}
		for _, window := range entry.Windows {
			pool[window.Name] = window.DefaultMax
		}

		pools[agent] = pool
	}

	return pools
}

// agents holds the limits on agent processes.
type agents struct {
	// MaxConcurrent is the global limit on agent processes. A laptop wants 2, a build host more.
	MaxConcurrent int
	// MaxReviewConcurrent is the limit on agent processes of the steps with edits = False. It is separate from MaxConcurrent: the two queues do not lend slots.
	MaxReviewConcurrent int
	// MaxWaiting is the most items that give their place in an items queue back while they wait for a person. Nil means that the config sets none: read it through Waiting.
	MaxWaiting *int
	// PerLogin is the most agent steps that one login runs at once, in each of the two agent queues. The default is 1.
	PerLogin int
	// Concurrency is the mode of the cap of the agents queue. The default is ConcurrencyStatic.
	Concurrency Concurrency
	// MaxTurns is the most agentic turns of one agent run. 0 means no cap.
	MaxTurns int
	// MaxBudgetUSD is the most dollars that one agent run spends on API calls. 0 means no cap.
	MaxBudgetUSD float64
	// ReviewPollMinutes is the minutes between two review polls. 0 means no poll.
	ReviewPollMinutes int
	// ReviewLookbackDays is the days that the review poll looks back for replies. The default is 3.
	ReviewLookbackDays int
	// MaxRunBudgetUSD is the most dollars that the agent steps of one item run spend in all, failed runs included. An agent step does not start when the sum is at or past it, so the last step can pass it by its own cost.
	// A child workflow that the run spawns starts its own sum. 0 means no cap.
	MaxRunBudgetUSD float64
	// MaxTreeBudgetUSD is the most dollars that the agent steps of an item tree spend in all: the root run and every run it spawns. An agent step does not start when the sum is at or past it.
	// A spawned run uses the cap of its root. 0 means no cap.
	MaxTreeBudgetUSD float64
	// MaxWeekBudgetUSD is the most dollars that the agent steps of all items spend in any seven days. An agent step does not start when the sum of the steps that ended in the last seven days is at or past it.
	// The sum reads the recorded runs of the store, so a `agents.retention_days` from 1 to 6 is refused with this cap. 0 means no cap.
	MaxWeekBudgetUSD float64
	// AllowUncappedRounds lets a round start when MaxWeekBudgetUSD is 0, for a local model or a subscription. The default is false.
	AllowUncappedRounds bool
	// RetentionDays is the age in days at which `beehest run` deletes a finished run, with its recorded steps. The default is 7. 0 keeps every finished run.
	// A failed or canceled run is never deleted, because `beehest resume` can reopen it.
	RetentionDays int
	// TraceParent passes a W3C TRACEPARENT to each agent process, built from the run and the step. The default is false: no trace variable reaches an agent.
	TraceParent bool
	// ContextWindowTokens is the context window of the agent model in tokens. The max_context_percent of a step counts against it. The default is DefaultContextWindowTokens.
	// 0 means the window is unknown, and no context limit fires.
	ContextWindowTokens int
	// ReapLeftovers stops the processes that an agent step, a command step, a gate or a sandboxed command leaves behind when it ends, also those that left the process group with setsid. The default is true.
	// False keeps the kill of the process group only. On a host where no systemd user scope starts, all of them keep it too, with one warning.
	ReapLeftovers bool
}

// Waiting is agents.max_waiting, or agents.max_concurrent when the config sets none.
func (a agents) Waiting() int {
	if a.MaxWaiting == nil {
		return a.MaxConcurrent
	}

	return *a.MaxWaiting
}

// runnersFile is the result of evaluating runners.star. A block that the file leaves out keeps its default.
type runnersFile struct {
	*loader

	agents   agents
	pools    map[model.Agent]Pool
	windows  []model.WindowSpec
	counted  []CountedWindow
	runners  []model.Runner
	prices   map[string]model.Price
	adapters Adapters
}

// The schemas of the constructors of the runners file.
func agentsSpec() spec {
	return spec{"agents", []string{"max_concurrent?", "max_review_concurrent?", "max_turns?", "max_budget_usd?", "review_poll_minutes?", "max_run_budget_usd?", "retention_days?", "max_tree_budget_usd?", "per_login?", "review_lookback_days?", "concurrency?", "trace_parent?", "max_week_budget_usd?", "context_window_tokens?", "reap_leftovers?", "max_waiting?", "allow_uncapped_rounds?"}}
}

// poolSpec takes one optional argument for each usage window that an agent declares.
func poolSpec(windows []model.WindowSpec) spec {
	args := make([]string, len(windows))
	for i, window := range windows {
		args[i] = window.Name + "?"
	}

	return spec{"pool", args}
}

func runnerSpec() spec {
	return spec{"runner", []string{"name", "agent", "config_dir?", "keychain?", "base_url?", "api_key_env?"}}
}

// priceSpec declares the price of one model, in dollars for one million tokens.
func priceSpec() spec { return spec{"price", []string{"model", "input", "output", "cached_input?"}} }

func runnersSpecs(windows []model.WindowSpec) []spec {
	return []spec{agentsSpec(), poolSpec(windows), runnerSpec(), priceSpec(), usageWindowSpec()}
}

// loadRunnersFile evaluates runners.star. The pools hold the default caps of each agent; the pool call changes them.
func loadRunnersFile(path string, adapters Adapters, windows []model.WindowSpec, pools map[model.Agent]Pool) (agents, map[model.Agent]Pool, []model.Runner, map[string]model.Price, []CountedWindow, error) {
	file := &runnersFile{loader: newLoader(path, runnersSpecs(windows)), agents: DefaultConfig().Agents, pools: pools, windows: windows, adapters: adapters, prices: map[string]model.Price{}}

	err := file.run(
		file.constructor(agentsSpec(), true, file.addAgents),
		file.constructor(poolSpec(windows), true, file.addPool),
		file.constructor(runnerSpec(), false, file.addRunner),
		file.constructor(priceSpec(), false, file.addPrice),
		file.constructor(usageWindowSpec(), false, file.addUsageWindow),
	)
	if err != nil {
		return agents{}, nil, nil, nil, nil, err
	}

	return file.agents, file.pools, file.runners, file.prices, file.counted, nil
}

func (f *runnersFile) addAgents(at syntax.Position, kwargs []starlark.Tuple) error {
	budget, runBudget, treeBudget, weekBudget := number(f.agents.MaxBudgetUSD), number(f.agents.MaxRunBudgetUSD), number(f.agents.MaxTreeBudgetUSD), number(f.agents.MaxWeekBudgetUSD)
	var mode starlark.Value = starlark.String(f.agents.Concurrency)

	var waiting whole

	if err := agentsSpec().unpack(at, kwargs, &f.agents.MaxConcurrent, &f.agents.MaxReviewConcurrent, &f.agents.MaxTurns, &budget, &f.agents.ReviewPollMinutes, &runBudget, &f.agents.RetentionDays, &treeBudget, &f.agents.PerLogin, &f.agents.ReviewLookbackDays, &mode, &f.agents.TraceParent, &weekBudget, &f.agents.ContextWindowTokens, &f.agents.ReapLeftovers, &waiting, &f.agents.AllowUncappedRounds); err != nil {
		return err
	}

	text, isText := starlark.AsString(mode)
	if !isText {
		return refuseAt(at, "agents.concurrency is %s: set it to %q or %q. Set it in %s or in %s.", mode, ConcurrencyStatic, ConcurrencyAdaptive, f.path, envConcurrency)
	}

	f.agents.Concurrency, f.agents.MaxWaiting = Concurrency(text), waiting.pointer()

	f.agents.MaxBudgetUSD, f.agents.MaxRunBudgetUSD, f.agents.MaxTreeBudgetUSD, f.agents.MaxWeekBudgetUSD = float64(budget), float64(runBudget), float64(treeBudget), float64(weekBudget)

	return nil
}

func (f *runnersFile) addPool(at syntax.Position, kwargs []starlark.Tuple) error {
	if err := f.refuseUnknownCaps(at, kwargs); err != nil {
		return err
	}

	windows := f.windowSpecs()
	caps, dests := capDests(windows)

	if err := poolSpec(windows).unpack(at, kwargs, dests...); err != nil {
		return err
	}

	for i, window := range windows {
		capWindow(f.pools, window.Name, float64(caps[i]))
	}

	return nil
}

// capDests returns one cap for each window, set to its default, and the pointers that the unpack of the pool call fills.
func capDests(windows []model.WindowSpec) ([]number, []any) {
	caps := make([]number, len(windows))
	dests := make([]any, len(windows))

	for i := range windows {
		caps[i], dests[i] = number(windows[i].DefaultMax), &caps[i]
	}

	return caps, dests
}

// capWindow sets the cap of a usage window in the pool of every agent that declares it.
func capWindow(pools map[model.Agent]Pool, name string, percent float64) {
	for _, pool := range pools {
		if _, declared := pool[name]; declared {
			pool[name] = percent
		}
	}
}

// refuseUnknownCaps refuses a pool key that is not the name of a usage window. The refusal lists the names, and names the new form of a key that ends in _max.
func (f *runnersFile) refuseUnknownCaps(at syntax.Position, kwargs []starlark.Tuple) error {
	windows := f.windowSpecs()
	names := make([]string, len(windows))

	for i, window := range windows {
		names[i] = window.Name
	}

	for _, pair := range kwargs {
		key, _ := starlark.AsString(pair[0])

		if slices.Contains(names, key) {
			continue
		}

		return refuseKey(at, key, names)
	}

	return nil
}

// refuseKey refuses a pool key that names no window. A key of a window with _max is the old form: the refusal names the new form.
func refuseKey(at syntax.Position, key string, names []string) error {
	if window, old := strings.CutSuffix(key, "_max"); old && slices.Contains(names, window) {
		return refuseAt(at, "`%s` is not a pool key. Write `%s = N` to cap the %s window.", key, window, window)
	}

	if len(names) == 0 {
		return refuseAt(at, "`%s` is not a usage window: no agent declares one.", key)
	}

	return refuseAt(at, "`%s` is not a usage window of any agent. Use one of: %s.", key, strings.Join(names, ", "))
}

func (f *runnersFile) addRunner(at syntax.Position, kwargs []starlark.Tuple) error {
	runner, err := f.readRunner(at, kwargs)
	if err != nil {
		return err
	}

	if slices.ContainsFunc(f.runners, func(seen model.Runner) bool { return seen.Name == runner.Name }) {
		return refuseAt(at, "runner `%s` appears twice. Give each runner its own name.", runner.Name)
	}

	f.runners = append(f.runners, runner)

	return nil
}

func (f *runnersFile) readRunner(at syntax.Position, kwargs []starlark.Tuple) (model.Runner, error) {
	var (
		name, agent         string
		configDir, keychain text
		baseURL, apiKeyEnv  text
	)

	if err := runnerSpec().unpack(at, kwargs, &name, &agent, &configDir, &keychain, &baseURL, &apiKeyEnv); err != nil {
		return model.Runner{}, err
	}

	runner, err := f.buildRunner(at, name, agent, configDir, keychain)
	if err != nil {
		return model.Runner{}, err
	}

	return f.withModelServer(at, runner, baseURL, apiKeyEnv)
}

func (f *runnersFile) buildRunner(at syntax.Position, name, agent string, configDir, keychain text) (model.Runner, error) {
	if err := errors.Join(requireText(at, "name", name), requireText(at, "agent", agent)); err != nil {
		return model.Runner{}, err
	}

	parsed, err := f.adapters.parseAgent(agent)
	if err != nil {
		return model.Runner{}, refuseAt(at, "runner `%s`: %w.", name, err)
	}

	dir, err := optionalText(at, "config_dir", configDir, expandHome)
	if err != nil {
		return model.Runner{}, err
	}

	login, err := optionalText(at, "keychain", keychain, func(value string) (string, error) { return value, nil })

	return model.Runner{Name: name, Agent: parsed, ConfigDir: dir, Keychain: login}, err
}

// withModelServer returns the runner with its base_url and api_key_env. No refusal quotes a value.
func (f *runnersFile) withModelServer(at syntax.Position, runner model.Runner, baseURL, apiKeyEnv text) (model.Runner, error) {
	asIs := func(value string) (string, error) { return value, nil }

	base, baseErr := optionalText(at, "base_url", baseURL, asIs)
	keyVar, keyErr := optionalText(at, "api_key_env", apiKeyEnv, asIs)

	if err := cmp.Or(baseErr, keyErr); err != nil {
		return model.Runner{}, err
	}

	runner.BaseURL, runner.APIKeyEnv = base, keyVar

	return runner, f.checkModelServer(at, runner)
}

// checkModelServer refuses a base_url on an agent whose CLI takes none, an api_key_env with no base_url, and a value that model.ParseBaseURL or
// model.CheckKeyEnv refuses.
func (f *runnersFile) checkModelServer(at syntax.Position, runner model.Runner) error {
	switch entry := f.adapters.Agents[runner.Agent]; {
	case runner.BaseURL == "" && runner.APIKeyEnv == "":
		return nil
	case runner.BaseURL == "":
		return refuseAt(at, "runner `%s`: `api_key_env` names the key of the server at `base_url`, and the runner has no `base_url`. Set `base_url`, or remove `api_key_env`.", runner.Name)
	case entry == nil || !entry.BaseURL:
		return refuseAt(at, "runner `%s`: agent `%s` takes no `base_url`. Only a runner of these agents takes one: %s. Remove it.%s",
			runner.Name, runner.Agent, strings.Join(f.adapters.agentsWithBaseURL(), ", "), f.adapters.noBaseURLNote(runner.Agent))
	}

	return checkModelServerValues(at, runner)
}

// checkModelServerValues refuses the text of base_url and of api_key_env.
func checkModelServerValues(at syntax.Position, runner model.Runner) error {
	if _, err := model.ParseBaseURL(runner.BaseURL); err != nil {
		return refuseAt(at, "runner `%s`: `base_url`: %w.", runner.Name, err)
	}

	if runner.APIKeyEnv == "" {
		return nil
	}

	if err := model.CheckKeyEnv(runner.APIKeyEnv); err != nil {
		return refuseAt(at, "runner `%s`: `api_key_env`: %w.", runner.Name, err)
	}

	return nil
}

// optionalText returns "" for an absent key, and the converted text for a present one.
func optionalText(at syntax.Position, key string, value text, convert func(string) (string, error)) (string, error) {
	if !value.Set {
		return "", nil
	}

	if err := requireText(at, key, value.Value); err != nil {
		return "", err
	}

	return convert(value.Value)
}

// addPrice keeps the price of one call. A model has one price call.
func (f *runnersFile) addPrice(at syntax.Position, kwargs []starlark.Tuple) error {
	name, price, err := readPrice(at, kwargs)
	if err != nil {
		return err
	}

	if _, declared := f.prices[name]; declared {
		return refuseAt(at, "the model `%s` has two price calls. Keep one.", name)
	}

	f.prices[name] = price

	return nil
}

// readPrice reads one price call. A refusal names the model of the call, when the call gives one, and the argument.
func readPrice(at syntax.Position, kwargs []starlark.Tuple) (string, model.Price, error) {
	var (
		name                  string
		input, output, cached number
	)

	if err := priceSpec().unpack(at, kwargs, &name, &input, &output, &cached); err != nil {
		return "", model.Price{}, refuse("%w%s", err, calledFor(kwargs))
	}

	if err := requireText(at, "model", name); err != nil {
		return "", model.Price{}, err
	}

	price := model.Price{Input: float64(input), CachedInput: float64(cached), Output: float64(output)}

	return name, price, checkPrice(at, name, price)
}

// calledFor is the sentence that names the model of a call, or "" for a call that gives no model text.
func calledFor(kwargs []starlark.Tuple) string {
	for _, pair := range kwargs {
		key, _ := starlark.AsString(pair[0])
		if name, ok := starlark.AsString(pair[1]); ok && key == "model" {
			return " The call is for the model `" + name + "`."
		}
	}

	return ""
}

// checkPrice refuses a price that is negative, infinite or not a number. The negated form also refuses NaN, which fails every comparison.
func checkPrice(at syntax.Position, name string, price model.Price) error {
	for _, given := range []struct {
		key     string
		dollars float64
	}{{"input", price.Input}, {"cached_input", price.CachedInput}, {"output", price.Output}} {
		if !(given.dollars >= 0) || math.IsInf(given.dollars, 0) {
			return refuseAt(at, "the price of the model `%s`: `%s` is %g. Write the dollars for one million tokens: a finite number, 0 or more.", name, given.key, given.dollars)
		}
	}

	return nil
}
