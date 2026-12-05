package gemini

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/tailscale/hujson"

	"github.com/tobocop2/beehest/internal/model"
)

// settingsFolder is the folder that holds the settings of Gemini, in the config home and in the work folder. settingsName is the file in it.
const (
	settingsFolder = ".gemini"
	settingsName   = "settings.json"
)

// settingsHooks is the part of a settings file that tells whether it adds a hook or touches the hook settings. An entry of an event is not decoded, because Gemini reads it with its own rules.
// Any entry of any event counts as a hook, and the presence of the hooksConfig key, with any value, counts as a way to turn the hook of the guard off.
type settingsHooks struct {
	Hooks       map[string][]json.RawMessage `json:"hooks"`
	HooksConfig json.RawMessage              `json:"hooksConfig"`
}

// foreignHookProblem says why a step with a guard cannot start with the work folder, or returns "". The guard sits in the user settings of a private config folder, and
// Gemini merges the settings of the work folder after the user settings (mergeSettings of 0.72.0: system defaults, user, work folder, system). The system settings, which come last,
// load only when root owns the file and its folders, so no file that beehest writes can hold the guard there. A work folder that holds a hook runs it next to the guard, and a work
// folder that sets hooksConfig can turn all hooks off, so the step does not start. A file that cannot be read or decoded is refused too.
// The config folder of the runner is not read: a guarded step gets its own config folder, so Gemini never reads the settings of the owner.
func foreignHookProblem(_, dir string) string {
	return settingsProblem(filepath.Join(dir, settingsFolder, settingsName))
}

// settingsProblem says why the settings file at path stops the step, or returns "" when the file is missing or holds no hook.
func settingsProblem(path string) string {
	raw, err := fs.ReadFile(os.DirFS(filepath.Dir(path)), settingsName)
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}

	if err != nil {
		return refusal(path, "cannot be read: "+err.Error())
	}

	return hookProblem(path, raw)
}

// hookProblem says why the settings text read from path stops the step, or returns "" when it holds no hook.
// Gemini removes the comments of the file before it reads it (settings.ts of 0.72.0 calls stripJsonComments), so hujson removes them here before the decode.
// hujson wants a line break at the end of a // comment, and stripJsonComments does not, so one line break is added after the text.
func hookProblem(path string, raw []byte) string {
	standard, err := hujson.Standardize(slices.Concat(raw, []byte{'\n'}))
	if err != nil {
		return refusal(path, "cannot be decoded: "+err.Error())
	}

	file, err := model.Decode[settingsHooks](settingsName, string(standard))
	if err != nil {
		return refusal(path, "cannot be decoded: "+err.Error())
	}

	switch {
	case file.holdsHook():
		return refusal(path, "holds a hook that beehest did not write")
	case len(file.HooksConfig) > 0:
		return refusal(path, "sets hooksConfig, which can turn off the hook of forbid_commands")
	}

	return ""
}

// holdsHook is true when any event of the file has an entry.
func (f settingsHooks) holdsHook() bool {
	for _, entries := range f.Hooks {
		if len(entries) > 0 {
			return true
		}
	}

	return false
}

// refusal is the reason that the step does not start, with the fix.
func refusal(path, why string) string {
	return "the file " + path + " " + why + ", and Gemini reads it after the hook of forbid_commands. Remove the hooks and hooksConfig from the file, or use another work folder."
}
