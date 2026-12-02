package codex

import (
	"path/filepath"
	"time"

	"github.com/tobocop2/beehest/internal/agent"
)

// pinnedVersion is the first Codex version that has the failure policy onFailure of a hook, and the version that the recorded output in testdata comes from.
const pinnedVersion = "0.173.0"

// firstUnsupported is the first Codex version that the adapter refuses: it has no recording in testdata.
const firstUnsupported = "0.174.0"

// Profile returns the command line and the login variables of Codex.
// The prompt arrives on stdin: with no prompt argument, "codex exec" reads it from there, also after "resume".
// The native sandbox of Codex always applies: workspace-write for a step that edits, read-only for a step with edits = False.
// The sandbox plan of beehest has no form in the Codex sandbox, so Sandbox and Confine are false and a step with a sandbox plan does not start.
// Codex reports tokens only, so a cost cap refuses the run. The login is auth.json in the folder that CODEX_HOME names.
func (Adapter) Profile() agent.Profile {
	return agent.Profile{
		Binary:     "codex",
		Args:       []string{"exec", "--json"},
		EditArgs:   []string{"--sandbox", "workspace-write"},
		NoEditArgs: []string{"--sandbox", "read-only"},
		ConfigVars: []string{"CODEX_HOME"},
		ConfigHome: ".codex",
		ModelFlag:  "--model",
		Resume:     func(id string) []string { return []string{"resume", id} },
		ResumeLast: true,

		SupportedFrom:   pinnedVersion,
		SupportedBefore: firstUnsupported,
		GuardPosixOnly:  true,
		DefaultTimeout:  time.Hour,
		Preflight:       foreignHookProblem,
	}
}

// TranscriptPath returns <configDir>/sessions/<session>, a path that no file holds. Codex names its session files by date, so a start after a lost run
// finds no file and begins again with the note of the lost run.
func (Adapter) TranscriptPath(configDir, _, session string) string {
	return filepath.Join(configDir, "sessions", session)
}
