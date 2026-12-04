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

// settingsHooks is the part of a settings file that tells whether it adds a hook or turns one off. An entry of an event is not decoded, because Gemini reads it with its own rules.
// Any entry of any event counts as a hook, and any name in the list of disabled hooks counts as a way to turn the hook of the guard off.
type settingsHooks struct {
	Hooks       map[string][]json.RawMessage `json:"hooks"`
	HooksConfig struct {
		Disabled []string `json:"disabled"`
	} `json:"hooksConfig"`
}

// foreignHookProblem says why a step with a guard cannot start with the config home and the work folder, or returns "". Gemini merges the settings of the owner and of the
// checkout with the settings of the guard, runs their hooks next to the hook of the guard, and no flag turns that off. A file that cannot be read or decoded is refused too.
func foreignHookProblem(configHome, dir string) string {
	for _, folder := range []string{configHome, dir} {
		if problem := settingsProblem(filepath.Join(folder, settingsFolder, settingsName)); problem != "" {
			return problem
		}
	}

	return ""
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
	case len(file.HooksConfig.Disabled) > 0:
		return refusal(path, "lists disabled hooks, and one of them could turn off the hook of forbid_commands")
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
	return "the file " + path + " " + why + ", and Gemini would read it with the hook of forbid_commands. Remove the hooks from the file, or use another config_dir or another work folder."
}
