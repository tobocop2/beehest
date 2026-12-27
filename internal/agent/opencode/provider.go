package opencode

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

// configCommand names the printed config in a decode error.
const configCommand = "opencode debug config"

// planAgent is the agent that OpenCode 1.x runs when the config turns defaultAgent off or hides it.
const planAgent = "plan"

// subagentMode is the mode of an agent that only another agent can start.
const subagentMode = "subagent"

var (
	errNoDefaultAgent = errors.New("the default agent of the OpenCode config is off, hidden, a subagent or missing. Correct the agent or default_agent in that config")
	errAgentUnknown   = errors.New("the OpenCode config turns the agents build and plan off or hides them, and its other agents name no model in common. " +
		"Name the model in the step, or set default_agent in that config")
)

// printedConfig is the part of the config that "opencode debug config" prints: the models that a run with no --model uses, and the base URL of each provider.
// A provider names the URL in its options, or as the api of the provider or of one of its models.
type printedConfig struct {
	Model        string `json:"model"`
	DefaultAgent string `json:"default_agent"`
	Agent        map[string]struct {
		Model   string `json:"model"`
		Mode    string `json:"mode"`
		Disable bool   `json:"disable"`
		Hidden  bool   `json:"hidden"`
	} `json:"agent"`
	Provider map[string]struct {
		API     string `json:"api"`
		Options struct {
			BaseURL string `json:"baseURL"`
		} `json:"options"`
		Models map[string]struct {
			Provider struct {
				API string `json:"api"`
			} `json:"provider"`
		} `json:"models"`
	} `json:"provider"`
}

// providerQuery returns how the runner learns the provider of a model from OpenCode 1.x, which has no server that names it (see server).
func providerQuery() *agent.ProviderQuery {
	return &agent.ProviderQuery{Args: []string{"debug", "config"}, BaseURL: configBaseURL}
}

// configBaseURL returns the base URL of the model, named as provider/model, in the order in which OpenCode 1.19.5 picks it: the options of the provider,
// the model, the provider. It is empty for a provider that the config does not hold, such as a built-in one. A step that names no model runs the model of its
// agent (see agentModel).
func configBaseURL(printed, name string) (string, error) {
	config, err := model.Decode[printedConfig](configCommand, strings.TrimSpace(printed))
	if err != nil {
		return "", fmt.Errorf("%w. Run the command by hand to see what it prints", err)
	}

	if name == "" {
		if name, err = config.agentModel(); err != nil {
			return "", err
		}
	}

	id, modelID, _ := strings.Cut(name, "/")
	provider := config.Provider[id]

	return cmp.Or(provider.Options.BaseURL, provider.Models[modelID].Provider.API, provider.API), nil
}

// agentModel returns the model of the agent that runs the prompt of a step with no named model, else the model of the config. OpenCode 1.x takes the default
// agent of the config, and fails when that agent cannot run. With no default agent it takes build, then plan, then the first other agent in the order of the
// config files. A decoded map has no order, so the other agents must agree on one model. An error means that the model is in doubt, and no port opens.
func (c printedConfig) agentModel() (string, error) {
	if c.DefaultAgent != "" {
		_, own := c.Agent[c.DefaultAgent]
		if !c.runs(c.DefaultAgent) || !own && c.DefaultAgent != defaultAgent && c.DefaultAgent != planAgent {
			return "", errNoDefaultAgent
		}

		return c.modelOf(c.DefaultAgent), nil
	}

	for _, name := range []string{defaultAgent, planAgent} {
		if c.runs(name) {
			return c.modelOf(name), nil
		}
	}

	return c.commonModel()
}

// commonModel returns the one model that every agent of the config that can run names, or an error when there is no such agent or more than one model.
func (c printedConfig) commonModel() (string, error) {
	var models []string

	for name := range c.Agent {
		if c.runs(name) {
			models = append(models, c.modelOf(name))
		}
	}

	slices.Sort(models)

	if models = slices.Compact(models); len(models) != 1 {
		return "", errAgentUnknown
	}

	return models[0], nil
}

// runs reports whether the config lets an agent run a prompt: it is not off, not hidden and no subagent.
func (c printedConfig) runs(name string) bool {
	set := c.Agent[name]

	return !set.Disable && !set.Hidden && set.Mode != subagentMode
}

// modelOf returns the model of an agent: its own, else the model of the config.
func (c printedConfig) modelOf(name string) string {
	return cmp.Or(c.Agent[name].Model, c.Model)
}
