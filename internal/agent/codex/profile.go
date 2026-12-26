package codex

import (
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/tobocop2/beehest/internal/agent"
)

// pinnedVersion is the Codex version that the recorded output in testdata comes from, and the oldest version that the adapter supports.
const pinnedVersion = "0.173.0"

// shellTool is the name that Codex gives its shell tool.
const shellTool = "Bash"

// firstUnsupported is the first Codex version that the adapter refuses: it has no recording in testdata.
const firstUnsupported = "0.174.0"

// modelServer points Codex at the model server of the runner with config overrides, which win over config.toml. The server must answer the Responses API.
// Codex reads the key from the variable that env_key names, so no argument holds it.
func modelServer(base, keyVar, key string) ([]string, map[string]string) {
	const provider = "model_providers.beehest."

	args := []string{
		"-c", `model_provider="beehest"`,
		"-c", provider + `name="beehest"`,
		"-c", provider + "base_url=" + strconv.Quote(base),
		"-c", provider + `wire_api="responses"`,
	}

	if keyVar == "" {
		return args, nil
	}

	return append(args, "-c", provider+"env_key="+strconv.Quote(keyVar)), map[string]string{keyVar: key}
}

// Profile returns the command line and the login variables of Codex.
// The prompt arrives on stdin: with no prompt argument, "codex exec" reads it from there, also after "resume".
// The native sandbox of Codex always applies: workspace-write for a step that edits, read-only for a step with edits = False.
// The sandbox plan of beehest has no form in the Codex sandbox, so Sandbox and Confine are false and a step with a sandbox plan does not start.
// Codex reports tokens only, so a cost cap refuses the run. The login is auth.json in the folder that CODEX_HOME names.
func (Adapter) Profile() agent.Profile {
	return agent.Profile{
		Binary:      "codex",
		Args:        []string{"exec", "--json"},
		EditArgs:    []string{"--sandbox", "workspace-write"},
		NoEditArgs:  []string{"--sandbox", "read-only"},
		ModelServer: modelServer,
		ConfigVars:  []string{"CODEX_HOME"},
		ConfigHome:  ".codex",
		ModelFlag:   "--model",
		Resume:      func(id string) []string { return []string{"resume", id} },
		ResumeLast:  true,

		SessionTotal: SessionTotal,

		SupportedFrom:   pinnedVersion,
		SupportedBefore: firstUnsupported,
		DefaultTimeout:  time.Hour,
	}
}

// TranscriptPath returns the rollout file of the session, found by its name under <configDir>/sessions in whatever dated folder Codex put it.
// A session with no such file gets <configDir>/sessions/<session>, a path that no file holds, so a start after a lost run begins again with the note.
func (Adapter) TranscriptPath(configDir, _, session string) string {
	root := filepath.Join(configDir, "sessions")
	if found := findRollout(root, session); found != "" {
		return found
	}

	return filepath.Join(root, session)
}

// findRollout returns the rollout file of the session under root, or "" when root is missing or holds none.
// The trailing separator makes the walk enter root when it is a symlink, as Codex does. A folder that cannot be read is skipped, so it hides no file after it.
func findRollout(root, session string) string {
	rollout, found := rolloutName(session), ""
	err := filepath.WalkDir(root+string(filepath.Separator), func(path string, entry fs.DirEntry, err error) error {
		switch {
		case entry == nil:
			return err
		case err == nil && !entry.IsDir() && rollout.MatchString(entry.Name()):
			found = path

			return filepath.SkipAll
		}

		return nil
	})
	if err != nil {
		return ""
	}

	return found
}

// rolloutName matches the file name that Codex gives the rollout of one thread: rollout-<time>-<id>.jsonl, with the id taken whole.
func rolloutName(session string) *regexp.Regexp {
	return regexp.MustCompile(`^rollout-\d{4}-\d{2}-\d{2}T\d{2}-\d{2}-\d{2}-` + regexp.QuoteMeta(session) + `\.jsonl$`)
}
