package cli

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// InitAgent is what init writes and says for one agent.
type InitAgent struct {
	Name model.Agent
	// Title is the product name of the agent.
	Title string
	// Binary is the program of the agent CLI, which init looks for on PATH.
	Binary string
	// ConfigDir is the login folder of the runner that init writes.
	ConfigDir string
	// Model is the model that init writes with no --model. It is empty for an agent whose model the user names.
	Model string
	// ListModels tells the user how to see the model names. It is empty for an agent with a Model.
	ListModels string
	// OwnSandbox is true for a CLI that runs in its own sandbox only, so the project turns the sandbox of beehest off.
	OwnSandbox bool
	// NeedsPrice is true for a CLI that reports no dollars, so a dollar cap needs a price call.
	NeedsPrice bool
}

// InitAgents are the agents that init can set up.
type InitAgents struct {
	// List holds the agents in the order of the messages.
	List []InitAgent
	// Default returns the agent of a step that names no runner, or "" for no runner.
	Default func([]model.Runner) model.Agent
}

// chosen returns the agent that the user named, else the default agent of the runners, else the one agent whose CLI is on PATH.
func (a InitAgents) chosen(named string, runners []model.Runner, path string) (InitAgent, error) {
	if named == "" && len(runners) > 0 {
		named = string(a.Default(runners))
	}

	if named == "" {
		return a.onPath(path)
	}

	at := slices.IndexFunc(a.List, func(agent InitAgent) bool { return string(agent.Name) == named })
	if at < 0 {
		return InitAgent{}, fmt.Errorf("beehest has no agent %q. The agents are %s", named, inWords(a.names(a.List), "and"))
	}

	return a.List[at], nil
}

// onPath returns the one agent whose CLI is on path, and refuses none or more than one.
func (a InitAgents) onPath(path string) (InitAgent, error) {
	found := slices.DeleteFunc(slices.Clone(a.List), func(agent InitAgent) bool {
		_, err := proc.LookPath(agent.Binary, path)

		return err != nil
	})

	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return InitAgent{}, a.noneFound()
	}

	names := a.names(found)

	return InitAgent{}, fmt.Errorf("found %d agents on PATH: %s. Name one: beehest init --%s %s", len(found), strings.Join(names, ", "), initAgentFlag, names[0])
}

// noneFound is the refusal for a PATH with no agent CLI.
func (a InitAgents) noneFound() error {
	titles := make([]string, 0, len(a.List))
	for _, agent := range a.List {
		titles = append(titles, agent.Title)
	}

	return fmt.Errorf("found no agent on PATH. Install %s, log in, then run beehest init again. To name one that is not on PATH, use --%s", inWords(titles, "or"), initAgentFlag)
}

func (InitAgents) names(agents []InitAgent) []string {
	names := make([]string, 0, len(agents))
	for _, agent := range agents {
		names = append(names, string(agent.Name))
	}

	return names
}

// inWords joins the words as a sentence does, with last before the last word.
func inWords(words []string, last string) string {
	end := len(words) - 1
	if end < 1 {
		return strings.Join(words, "")
	}

	return strings.Join(words[:end], ", ") + " " + last + " " + words[end]
}

// modelOf returns the model that the workflow names: the one of --model, else the one of the agent.
func modelOf(agent InitAgent, named string) (string, error) {
	switch {
	case strings.TrimSpace(named) != "":
		return named, nil
	case agent.Model != "":
		return agent.Model, nil
	}

	return "", fmt.Errorf("%s needs a model name. %s, then run: beehest init --%s %s --%s <name>", agent.Name, agent.ListModels, initAgentFlag, agent.Name, initModelFlag)
}

// runnerLine is the call of runners.star that declares a runner of the agent.
func runnerLine(agent InitAgent) string {
	name := starlark.String(agent.Name).String()

	return fmt.Sprintf("runner(name = %s, agent = %s, config_dir = %s)", name, name, starlark.String(agent.ConfigDir).String())
}

// runnersText is the text of a new runners.star, with the dollar cap in a comment.
func runnersText(agent InitAgent, modelName string) string {
	text := runnerLine(agent) + "\n\n# A dollar cap for each run and for the week. Both are off until you remove the \"#\".\n# A round does not start without the cap for the week. For a local model or a subscription,\n# replace that cap with allow_uncapped_rounds = True.\n# agents(max_run_budget_usd = 5, max_week_budget_usd = 50)\n"
	if !agent.NeedsPrice {
		return text
	}

	return text + fmt.Sprintf("# The cap needs the price of the model, in dollars for each million tokens:\n# price(model = %s, input = 0, output = 0)\n", starlark.String(modelName).String())
}

// runnerChoice says what init does about runners.star: newFile is true when the folder has none, and runner is the runner that the workflow must
// name because the default runner of the file is of another agent.
type runnerChoice struct {
	newFile bool
	runner  string
}

// choiceOf reads the choice from the runners of the file at path, and refuses a file with no runner of the agent.
func (a InitAgents) choiceOf(agent InitAgent, runners []model.Runner, path string) (runnerChoice, error) {
	if _, err := os.Lstat(path); err != nil {
		return runnerChoice{newFile: true}, nil //nolint:nilerr // no file is the case that init writes one
	}

	at := slices.IndexFunc(runners, func(runner model.Runner) bool { return runner.Agent == agent.Name })
	if at < 0 {
		return runnerChoice{}, fmt.Errorf("%s has no runner of the agent %s. Add this line, then run beehest init again:\n  %s", path, agent.Name, runnerLine(agent))
	}

	if a.Default(runners) == agent.Name {
		return runnerChoice{}, nil
	}

	return runnerChoice{runner: runners[at].Name}, nil
}

// refuseNoCheck fails, when needed is true, for a repository with no `make check`, which is the gate with no --gate.
func refuseNoCheck(ctx context.Context, repo string, needed bool) error {
	if !needed {
		return nil
	}

	// A missing make says nothing about the repository, so it gets its own message.
	if _, err := proc.LookPath("make", ""); err != nil {
		return fmt.Errorf("`make` is not installed, so beehest cannot run `%s`. Install make, or name the command that runs the tests, and the JUnit XML files that it writes:\n  beehest init --%s \"<command>\" --%s \"<glob>\"",
			initGateDefault, initGateFlag, initTestReportFlag)
	}

	result := proc.NewExecRunner("make", repo).Run(ctx, []string{"-n", "check"})
	if result.ExitCode == 0 && result.SetupErr == nil {
		return nil
	}

	return fmt.Errorf("this repository has no `%s`. Name the command that runs its tests, and the JUnit XML files that it writes:\n  beehest init --%s \"<command>\" --%s \"<glob>\"\nIf your CI runs a script, that script is a good gate",
		initGateDefault, initGateFlag, initTestReportFlag)
}
