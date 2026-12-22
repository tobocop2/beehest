package gemini

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/tobocop2/beehest/internal/agent"
)

const (
	// settingsVar names the system settings file that Gemini reads in place of the one of the machine. System settings win over the user file and the project file.
	settingsVar = "GEMINI_CLI_SYSTEM_SETTINGS_PATH"
	// defaultsVar names the system defaults file. Without it, Gemini looks for the file beside the system settings file.
	defaultsVar = "GEMINI_CLI_SYSTEM_DEFAULTS_PATH"
	// defaultsFile is the name of the system defaults file beside the system settings file of the machine.
	defaultsFile = "system-defaults.json"
	// runSettings is the system settings file of a run in its run folder.
	runSettings = "gemini-system-settings.json"
	// subagentTool is the tool that starts a subagent.
	subagentTool = "invoke_agent"
	// switchLines is the settings that turn subagents off: the feature, and the tool that Gemini 0.72.0 lists even with the feature off.
	switchLines = `{"experimental":{"enableAgents":false},"tools":{"exclude":["` + subagentTool + `"]}}`
)

// SystemSettings returns the system settings file that Gemini reads on the system goos when no variable names another one.
func SystemSettings(goos string) string {
	switch goos {
	case "darwin":
		return "/Library/Application Support/GeminiCli/settings.json"
	case "windows":
		return `C:\ProgramData\gemini-cli\settings.json`
	default:
		return "/etc/gemini-cli/settings.json"
	}
}

// subagentsOff returns the launch that turns subagents off with a system settings file in runDir. machine is the system settings file of the machine.
// When that file exists and holds the switch, the file of the run is a copy of it: the policy of the machine stays, and a sandboxed Gemini, which cannot
// read the file of the machine on macOS, can read the copy. When it does not hold the switch, the launch refuses, because a file of the run would drop the policy.
func subagentsOff(machine, runDir string) agent.Launch {
	settings := switchLines + "\n"
	raw, err := os.ReadFile(machine) //nolint:gosec // the settings file that Gemini itself reads on this machine

	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err == nil && holdsSwitch(raw):
		settings = string(raw)
	default:
		return agent.Launch{Refusal: "this step may start no subagent, and the Gemini settings file of this machine, " + machine +
			", does not turn subagents off in a form that beehest can read. The step did not start. Merge " + switchLines + " into that file, which must be JSON with no comments, or set subagents = True on the step."}
	}

	return agent.Launch{
		Env:   map[string]string{settingsVar: filepath.Join(runDir, runSettings), defaultsVar: filepath.Join(filepath.Dir(machine), defaultsFile)},
		Files: map[string]string{runSettings: settings},
	}
}

// holdsSwitch reports whether the settings turn the subagents off and exclude the tool that starts one.
func holdsSwitch(raw []byte) bool {
	var settings struct {
		Experimental struct {
			EnableAgents *bool `json:"enableAgents"`
		} `json:"experimental"`
		Tools struct {
			Exclude []string `json:"exclude"`
		} `json:"tools"`
	}

	if json.Unmarshal(raw, &settings) != nil {
		return false
	}

	enabled := settings.Experimental.EnableAgents

	return enabled != nil && !*enabled && slices.Contains(settings.Tools.Exclude, subagentTool)
}
