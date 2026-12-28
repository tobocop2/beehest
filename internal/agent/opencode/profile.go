// Package opencode is the agent adapter for the OpenCode CLI.
// The limits that a step author must know are in docs/design/agent-runs.md.
package opencode

import (
	"path/filepath"
	"time"

	"github.com/tobocop2/beehest/internal/agent"
)

// binary is the program that the profile runs.
const binary = "opencode"

// pinnedVersion is the OpenCode version that the recorded output in testdata comes from, and the oldest version that the adapter supports.
const pinnedVersion = "1.19.5"

// firstUnsupported is the first OpenCode version that the adapter refuses: the 3.x line has no recording in testdata.
const firstUnsupported = "3.0.0"

// privateServerFrom is the first OpenCode version that runs through a shared background service unless told otherwise. The runner starts a server of the run
// itself (Server), so the environment of the run (the login folder) is the one that applies.
const privateServerFrom = "2.0.0"

// Adapter is the OpenCode CLI.
type Adapter struct{}

// New returns the OpenCode adapter.
func New() Adapter { return Adapter{} }

// Profile returns the command line and the login variables of OpenCode.
// The prompt arrives on stdin and no message argument follows "run". The profile never passes --auto: without it OpenCode rejects a permission request
// in a run that cannot ask. OpenCode 1.x asks for a path outside the work folder, so the file tools cannot reach it. 2.x asks only when a config says so.
// The launch of a step with edits = False sets the permission "edit" to deny in the inline config (see inlineConfig). The shell stays open, as for Claude; the sandbox confines it.
// A subagent has the permission of its own config, so it can edit files in such a step (SubagentsEdit).
// OpenCode has no sandbox of its own, and its permission rules do not bind its shell. A step with a sandbox runs the whole CLI under the enforcer of beehest (Confine),
// so the shell has the limits of the plan.
// The login and the session store are in the folder that XDG_DATA_HOME names, which is the config_dir of the runner. A confined run neither reads nor writes that folder: the engine copies auth.json
// and opencode.json (the provider block of the operator, such as a local server) from it into a folder of the run before the enforcer starts, when the runner folder holds them,
// so the session store of the run lives for the step only. OpenCode reads the copy of opencode.json as its global config, and no other file of the operator.
// OpenCode has no flag for turns or dollars. The runner counts shell calls for the turn cap and sums the dollars of each step for the cost cap.
func (Adapter) Profile() agent.Profile {
	return withConfigs(agent.Profile{
		Binary:          binary,
		Args:            []string{"run", "--format", "json"},
		ConfigVars:      []string{"XDG_DATA_HOME"},
		ModelFlag:       "--model",
		Resume:          func(id string) []string { return []string{"--session", id} },
		Holds:           HoldsBy(binary),
		StreamsCost:     true,
		Sandbox:         true,
		Confine:         true,
		Seed:            []string{"opencode/auth.json", "opencode/opencode.json"},
		Server:          server{},
		Provider:        providerQuery(),
		SupportedFrom:   pinnedVersion,
		SupportedBefore: firstUnsupported,
		DefaultTimeout:  time.Hour,
		SubagentsEdit:   true,
	})
}

// TranscriptPath returns <configDir>/opencode/session/<session>, a path that no file holds. OpenCode keeps every session in one database, so it has no file for
// one session. The check before a resume is Holds, which asks OpenCode.
func (Adapter) TranscriptPath(configDir, _, session string) string {
	return filepath.Join(configDir, "opencode", "session", session)
}
