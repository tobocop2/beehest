package gemini

import (
	"path/filepath"

	"github.com/tobocop2/beehest/internal/agent"
)

// pinnedVersion is the first Gemini version that the adapter has a recording of, and firstUnsupported is the first one it refuses.
const (
	pinnedVersion    = "0.72.0"
	firstUnsupported = "0.73.0"
)

// Profile returns the command line and the login variables of Gemini.
// The prompt arrives on stdin. Gemini has its own sandbox, but the plan of beehest has no form in it, so Sandbox and Confine are false and a step with a sandbox plan does not start.
// Gemini reports tokens only, so a cost cap refuses the run. GEMINI_CLI_HOME is the folder that holds .gemini, so the config folder of a runner is that folder.
// A step with a guard gets a private copy of that folder with the two login files of Seed and its own settings file. Only the auth type that the owner selected is carried into that file (carryAuth).
func (*Adapter) Profile() agent.Profile {
	return agent.Profile{
		Binary:     "gemini",
		Args:       []string{"--output-format", "stream-json"},
		EditArgs:   []string{"--approval-mode", "yolo"},
		NoEditArgs: []string{"--approval-mode", "plan"},
		ConfigVars: []string{"GEMINI_CLI_HOME"},
		ConfigHome: ".",
		Seed:       []string{settingsFolder + "/oauth_creds.json", settingsFolder + "/google_accounts.json"},
		CarryLogin: carryAuth,
		ModelFlag:  "--model",
		Resume:     func(id string) []string { return []string{"--resume", id} },

		SupportedFrom:   pinnedVersion,
		SupportedBefore: firstUnsupported,
		GuardPosixOnly:  true,
		Preflight:       foreignHookProblem,
	}
}

// TranscriptPath returns <configDir>/.gemini/tmp/<session>, a path that no file holds. Gemini names a session file by time and keeps it in a folder of the work folder,
// so a start after a lost run begins again with the note.
func (*Adapter) TranscriptPath(configDir, _, session string) string {
	return filepath.Join(configDir, settingsFolder, "tmp", session)
}
