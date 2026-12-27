package gemini

import (
	"cmp"
	"path/filepath"

	"github.com/tobocop2/beehest/internal/agent"
)

// pinnedVersion is the first Gemini version that the adapter has a recording of, and firstUnsupported is the first one it refuses.
const (
	pinnedVersion    = "0.72.0"
	firstUnsupported = "0.73.0"
)

const (
	// shellTool is the name that Gemini gives its shell tool in the output stream.
	shellTool = "run_shell_command"
	// homeVar names the folder that holds settingsFolder.
	homeVar = "GEMINI_CLI_HOME"
	// settingsFolder is the folder that holds the settings and the temporary files of Gemini, in the config home.
	settingsFolder = ".gemini"
)

// noKey is the key that Gemini gets for a model server that takes none, because it reads a key for such a server from a variable.
const noKey = "none"

// modelServer points Gemini at the model server of the runner. Gemini reads the address and the key from variables only.
func modelServer(base, _, key string) ([]string, map[string]string) {
	return nil, map[string]string{"GOOGLE_GEMINI_BASE_URL": base, "GEMINI_API_KEY": cmp.Or(key, noKey)}
}

// Profile returns the command line and the login variables of Gemini.
// The prompt arrives on stdin. A step with a sandbox plan runs the whole CLI under the enforcer (Confine); Seed lists the two login files that the engine copies into the folder of the run.
// Gemini reports tokens only, so a cost cap refuses the run. GEMINI_CLI_HOME is the folder that holds .gemini, so the config folder of a runner is that folder.
func (*Adapter) Profile() agent.Profile {
	return agent.Profile{
		Binary:             "gemini",
		Args:               []string{"--output-format", "stream-json"},
		EditArgs:           []string{"--approval-mode", "yolo"},
		NoEditArgs:         []string{"--approval-mode", "plan"},
		ConfigVars:         []string{homeVar},
		ConfigHome:         ".",
		LoginDir:           settingsFolder,
		ModelFlag:          "--model",
		Resume:             func(id string) []string { return []string{"--resume", id} },
		Sandbox:            true,
		Confine:            true,
		Shell:              "bash",
		Seed:               []string{settingsFolder + "/oauth_creds.json", settingsFolder + "/google_accounts.json"},
		ModelServer:        modelServer,
		ServerNeedsSandbox: true,
		SupportedFrom:      pinnedVersion,
		SupportedBefore:    firstUnsupported,
	}
}

// TranscriptPath returns <configDir>/.gemini/tmp/<session>, a path that no file holds. Gemini names a session file by time and keeps it in a folder of the work folder,
// so a start after a lost run begins again with the note.
func (*Adapter) TranscriptPath(configDir, _, session string) string {
	return filepath.Join(configDir, settingsFolder, "tmp", session)
}
