package opencode

import (
	"cmp"
	_ "embed" // the plugin
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/agent"
)

const (
	// longWait is the shortest wait that ends the run, so beehest waits and not OpenCode. A shorter reset time has passed before the wait of a step starts,
	// so it counts as none.
	longWait = time.Minute
	// longestWait is the longest reset time that counts. No quota window is longer than a month.
	longestWait = 31 * 24 * time.Hour
)

// The HTTP statuses with which a provider refuses a call for a time. Some providers say with statusOverloaded that they are too busy.
const (
	statusPaymentRequired = 402
	statusTooManyRequests = 429
	statusUnavailable     = 503
	statusOverloaded      = 529
)

// limitsFolder is the folder of the run folder that holds the plugin. OpenCode 2.x loads a plugin only from a folder.
const limitsFolder = "limits"

// limitsPlugin is the OpenCode plugin that ends the long wait for a limit. LIMIT_RULES stands for the rules in it.
//
//go:embed limits.js
var limitsPlugin string

// limitRules is what the plugin and limitOf must agree on: which refusals are limits, and the shortest wait that beehest takes over.
type limitRules struct {
	LongWait int64    `json:"longWait"`
	Types    []string `json:"types"`
	Statuses []int    `json:"statuses"`
}

// limitsFiles returns the plugin as a file of the launch, with the rules of this package.
func limitsFiles() map[string]string {
	rules, _ := json.Marshal(limitRules{longWait.Milliseconds(), limitTypes(), limitStatuses()}) //nolint:errcheck,errchkjson // numbers and strings always encode

	return map[string]string{limitsFolder + "/index.js": strings.Replace(limitsPlugin, "= LIMIT_RULES", "= "+string(rules), 1)}
}

// installedFolder is the folder of the run folder that holds the files of a config folder in which OpenCode 1.x finds its npm package installed.
const installedFolder = "installed"

// installedFiles returns the two files that OpenCode 1.x looks at before it installs @opencode-ai/plugin in a config folder: a node_modules folder, and a lock
// file that lists the package. A run with a plugin waits for the end of that install, and the config folder of a confined run is new each time. The plugin
// of beehest does not use the package.
func installedFiles() map[string]string {
	return map[string]string{
		installedFolder + "/node_modules/.keep": "",
		installedFolder + "/package-lock.json":  `{"packages":{"":{"dependencies":{"@opencode-ai/plugin":"*"}}}}` + "\n",
	}
}

// limitTypes returns the types of the errors in which OpenCode 2.x reports a limit of the provider.
func limitTypes() []string {
	return []string{"provider.rate-limit", "provider.quota", "provider.free-limit", "provider.chatgpt-limit", "provider.chatgpt-workspace-limit"}
}

// limitStatuses returns the HTTP statuses that are a limit in every version of OpenCode. A server error such as 500 is none, whatever wait it names.
func limitStatuses() []int {
	return []int{statusPaymentRequired, statusTooManyRequests, statusUnavailable, statusOverloaded}
}

// limitOf returns the limit that an error line reports, or nil for an error that no wait cures. OpenCode prints the line when it gives up, after its own retries.
// The type tells it in 2.x, and the status of the answer in both 1.x and 2.x. A busy provider that names no time is an overload.
func limitOf(line streamLine) *agent.Limit {
	refused := line.Error.refused
	status := cmp.Or(refused.Status, refused.Data.StatusCode)

	if !slices.Contains(limitStatuses(), status) && !slices.Contains(limitTypes(), refused.Type) {
		return nil
	}

	limit := &agent.Limit{Kind: agent.LimitProvider, Said: line.Error.Message, ResetsAt: resetOf(line.Timestamp, refused.RetryAfterMs)}
	if busy := status == statusUnavailable || status == statusOverloaded; busy && limit.ResetsAt.IsZero() {
		limit.Kind = agent.LimitOverload
	}

	return limit
}

// resetOf returns the time that is wait milliseconds after the timestamp of a line. It returns the zero time for a wait that is too short or too long to count,
// and for a timestamp that is no number of milliseconds.
func resetOf(timestamp json.RawMessage, wait float64) time.Time {
	var printed int64

	if wait < float64(longWait.Milliseconds()) || wait > float64(longestWait.Milliseconds()) || json.Unmarshal(timestamp, &printed) != nil {
		return time.Time{}
	}

	return time.UnixMilli(printed + int64(wait)).UTC()
}
