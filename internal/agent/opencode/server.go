package opencode

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

// modelsCommand names the answer of the models route in a decode error.
const modelsCommand = "opencode api GET /api/model"

// configRoute shows the config files that OpenCode read, jobsRoute lists the jobs in the background, and activeRoute the sessions that work.
const (
	configRoute = "/api/config"
	jobsRoute   = "/api/experimental/job"
	activeRoute = "/api/session/active"
)

// errNoData is the error of an answer with no data, or with a field that beehest does not know, such as the cursor of a next page.
var errNoData = errors.New("the answer is not one data field")

// listenText comes before the URL in the line that "opencode serve" prints on its stdout once it listens.
const listenText = "server listening on "

// portTakenText comes before the port in the line that "opencode serve" prints on its stderr when the port is in use.
const portTakenText = "Failed to start server. Is port "

// serverFlag comes before the URL of the server in the arguments of each client.
const serverFlag = "--server"

// server is the server that OpenCode 2.x runs each step through: "serve" on the loopback port, "run --server" for the step, the models route that
// names the base URL of each model, and the routes of the open work.
type server struct{}

func (server) From() string { return privateServerFrom }

func (server) Password() string { return "OPENCODE_PASSWORD" }

func (server) Serve(port int) []string {
	return []string{"serve", "--port", strconv.Itoa(port), "--hostname", "127.0.0.1"}
}

func (server) Attach(url string) []string { return []string{serverFlag, url} }

func (server) Models(url string) []string {
	return get("/api/model", url)
}

func (server) Config(url string) []string {
	return get(configRoute, url)
}

// configDocument is one entry of the answer of configRoute, in the order in which OpenCode applies them. A folder entry has no info.
type configDocument struct {
	Info struct {
		Model        *modelName `json:"model"`
		DefaultAgent string     `json:"default_agent"`
		Agents       map[string]struct {
			Model *modelName `json:"model"`
		} `json:"agents"`
	} `json:"info"`
}

// modelName is a model in the answer of configRoute.
type modelName struct {
	ProviderID string `json:"providerID"`
	Model      string `json:"model"`
}

// Named returns the model of the agent that OpenCode runs, else the model of the config: the order in which OpenCode 2.x picks the model of a new session.
func (server) Named(printed string) (string, error) {
	answer, err := model.Decode[struct {
		Data []configDocument `json:"data"`
	}]("opencode api GET "+configRoute, strings.TrimSpace(printed))
	if err != nil {
		return "", err
	}

	if chosen := cmp.Or(agentModel(answer.Data), lastModel(answer.Data)); chosen != nil {
		return chosen.ProviderID + "/" + chosen.Model, nil
	}

	return "", nil
}

// lastModel returns the model of the last document that names one, or nil.
func lastModel(documents []configDocument) *modelName {
	var found *modelName

	for _, document := range documents {
		found = cmp.Or(document.Info.Model, found)
	}

	return found
}

// agentModel returns the model of the default agent, or of the agent build when no document names a default agent, or nil.
func agentModel(documents []configDocument) *modelName {
	name := ""
	for _, document := range documents {
		name = cmp.Or(document.Info.DefaultAgent, name)
	}

	var found *modelName

	for _, document := range documents {
		found = cmp.Or(document.Info.Agents[cmp.Or(name, defaultAgent)].Model, found)
	}

	return found
}

// Work asks for the jobs first: a job that ends wakes its session, so a session that the second answer does not name has no news from the first.
func (server) Work(url string) [][]string {
	return [][]string{get(jobsRoute, url), get(activeRoute, url)}
}

// get returns the arguments that read a route of the server at url.
func get(route, url string) []string { return []string{"api", "GET", route, serverFlag, url} }

// job is one entry of the answer of jobsRoute. The id of a shell command is its shell id.
type job struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

// ended reports whether the job is over. OpenCode lists such a job until its session has the result.
func (j job) ended() bool {
	return slices.Contains([]string{"completed", "error", "cancelled"}, j.Status) //nolint:misspell // the state word of OpenCode
}

// Open returns the id of each job that is not over and of each session that works, also the session of a subagent. The sessions alone do not name all work:
// a subagent that waits for its own command does not work until the command ends, and its result is still to come. The server runs the sessions of one step
// only.
func (server) Open(printed []string) ([]string, error) {
	jobs, jobsErr := dataOf[[]job](jobsRoute, printed[0])
	sessions, sessionsErr := dataOf[map[string]json.RawMessage](activeRoute, printed[1])
	ids := slices.Collect(maps.Keys(sessions))

	for _, j := range jobs {
		if !j.ended() {
			ids = append(ids, j.ID)
		}
	}

	return ids, errors.Join(jobsErr, sessionsErr)
}

// dataOf returns the data of an answer that has this field alone.
func dataOf[T any](route, printed string) (T, error) { //nolint:ireturn // the decoder returns the caller's own type
	answer, err := model.Decode[map[string]*T]("opencode api GET "+route, strings.TrimSpace(printed))
	if data := answer["data"]; err == nil && data != nil && len(answer) == 1 {
		return *data, nil
	}

	var none T

	return none, cmp.Or(err, fmt.Errorf("opencode api GET %s: %w", route, errNoData))
}

// Listening returns the URL that follows listenText in the line. A line with no URL after listenText is not the listen line.
func (server) Listening(line string) (string, bool) {
	_, address, found := strings.Cut(line, listenText)
	address = strings.TrimSpace(address)

	return address, found && address != ""
}

// PortTaken reports whether the line is the error of a port that is in use.
func (server) PortTaken(line string) bool { return strings.Contains(line, portTakenText) }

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

// BaseURL returns the base URL of the model, named as provider/model, from the answer of the models route. A model that the answer lacks, or that has no base
// URL, is an error that wraps agent.ErrModelNotNamed and says how to name the host instead.
func (server) BaseURL(printed, name string) (string, error) {
	answer, err := model.Decode[modelList](modelsCommand, strings.TrimSpace(printed))
	if err != nil {
		return "", err
	}

	for _, entry := range answer.Data {
		if entry.ProviderID+"/"+entry.ID == name && entry.Settings.BaseURL != "" {
			return entry.Settings.BaseURL, nil
		}
	}

	return "", fmt.Errorf("OpenCode names no provider host for the model %s, %w. Also check the config of OpenCode: "+
		"OpenCode skips, with no error, a part of its config that it does not accept", name, agent.ErrModelNotNamed)
}
