package opencode

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

// modelsCommand names the answer of the models route in a decode error.
const modelsCommand = "opencode api GET /api/model"

// listenText comes before the URL in the line that "opencode serve" prints on its stdout once it listens.
const listenText = "server listening on "

// server is the server that OpenCode 2.x runs each step through: "serve" on the loopback port, "run --server" for the step, and the models route that
// names the base URL of each model.
func server() agent.Server {
	return agent.Server{
		From:     privateServerFrom,
		Password: "OPENCODE_PASSWORD",
		Serve: func(port int) []string {
			return []string{"serve", "--port", strconv.Itoa(port), "--hostname", "127.0.0.1"}
		},
		Attach:    func(url string) []string { return []string{"--server", url} },
		Models:    func(url string) []string { return []string{"api", "GET", "/api/model", "--server", url} },
		BaseURL:   baseURL,
		Listening: listening,
	}
}

// listening returns the URL that follows listenText in the line. A line with no URL after listenText is not the listen line.
func listening(line string) (string, bool) {
	_, address, found := strings.Cut(line, listenText)
	address = strings.TrimSpace(address)

	return address, found && address != ""
}

// modelList is the answer of the models route: each model with its provider and, in its settings, the base URL that OpenCode calls for it.
type modelList struct {
	Data []struct {
		ID         string `json:"id"`
		ProviderID string `json:"providerID"`
		Settings   struct {
			BaseURL string `json:"baseURL"`
		} `json:"settings"`
	} `json:"data"`
}

// baseURL returns the base URL of the model, named as provider/model, from the answer of the models route. A model that the answer lacks, or that has no base
// URL, is an error that wraps agent.ErrModelNotNamed and says how to name the host instead.
func baseURL(printed, name string) (string, error) {
	answer, err := model.Decode[modelList](modelsCommand, strings.TrimSpace(printed))
	if err != nil {
		return "", err
	}

	for _, entry := range answer.Data {
		if entry.ProviderID+"/"+entry.ID == name && entry.Settings.BaseURL != "" {
			return entry.Settings.BaseURL, nil
		}
	}

	return "", fmt.Errorf("OpenCode names no provider host for the model %s, %w", name, agent.ErrModelNotNamed)
}
