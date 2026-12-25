package opencode

import (
	"cmp"
	"strings"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

// configCommand names the printed config in a decode error.
const configCommand = "opencode debug config"

// printedConfig is the part of the config that "opencode debug config" prints: the models that a run with no --model uses, and the base URL of each provider.
// A provider names the URL in its options, or as the api of the provider or of one of its models.
type printedConfig struct {
	Model        string `json:"model"`
	DefaultAgent string `json:"default_agent"`
	Agent        map[string]struct {
		Model string `json:"model"`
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
// the model, the provider. It is empty for a provider that the config does not hold, such as a built-in one. A step that names no model runs the model of the
// agent that runs its prompt, else the model of the config.
func configBaseURL(printed, name string) (string, error) {
	config, err := model.Decode[printedConfig](configCommand, strings.TrimSpace(printed))
	if err != nil {
		return "", err
	}

	used := config.Agent[cmp.Or(config.DefaultAgent, defaultAgent)]
	id, modelID, _ := strings.Cut(cmp.Or(name, used.Model, config.Model), "/")
	provider := config.Provider[id]

	return cmp.Or(provider.Options.BaseURL, provider.Models[modelID].Provider.API, provider.API), nil
}
