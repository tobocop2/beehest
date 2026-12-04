package codex

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tobocop2/beehest/internal/model"
)

// hooksFile is the part of hooks.json that tells whether it holds a hook: the groups of each event. A group is not decoded, because Codex reads it with
// its own key rules, which the decoder here does not share (it matches a key such as "hooKs" for "hooks"). Any group of any event counts as a hook.
type hooksFile struct {
	Hooks map[string][]json.RawMessage `json:"hooks"`
}

const hooksFileName = "hooks.json"

// foreignHookProblem says why a step with a guard cannot start with the config folder, or returns "". Codex reads hooks.json there whatever the launch sets,
// and the bypass flag of the guard trusts it, so a hook that beehest did not write would run. A file that cannot be read or decoded is refused too.
// Codex reads no hook file from the work folder, so the work folder is not read.
func foreignHookProblem(configFolder, _ string) string {
	raw, err := fs.ReadFile(os.DirFS(configFolder), hooksFileName)
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}

	if err != nil {
		return refusal(configFolder, "cannot be read: "+err.Error())
	}

	file, err := model.Decode[hooksFile](hooksFileName, string(raw))
	if err != nil {
		return refusal(configFolder, "cannot be decoded: "+err.Error())
	}

	if file.holdsHook() {
		return refusal(configFolder, "holds a hook that beehest did not write")
	}

	return ""
}

// holdsHook is true when any event of the file has a group.
func (f hooksFile) holdsHook() bool {
	for _, groups := range f.Hooks {
		if len(groups) > 0 {
			return true
		}
	}

	return false
}

// refusal is the reason that the step does not start, with the fix.
func refusal(configFolder, why string) string {
	return "the file " + filepath.Join(configFolder, hooksFileName) + " " + why + ", and Codex would run it with the hook of forbid_commands. Remove the hooks from the file, or use another config_dir for the runner."
}
