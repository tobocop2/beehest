package opencode

import (
	"encoding/json"
	"path/filepath"

	"github.com/tobocop2/beehest/internal/agent"
)

// Plain returns the launch of a run with no sandbox. The run stays open, and the launch only opens each file of write to the file tools (see openOutput); with no file it is empty.
// The skills list is not used: OpenCode has no plugin of skills.
func (Adapter) Plain(_ string, write, _ []string) agent.Launch {
	return openOutput(agent.Launch{}, write)
}

// Sandbox returns the closed-run launch and the variables that OpenCode needs inside the confinement that the runner gives it. OpenCode has no sandbox setting: the runner starts
// the whole CLI under the enforcer of beehest, which closes every path that the plan does not list, the home folder included. The temporary, cache and state folders of
// OpenCode then lie in the temporary folder of the plan, the one place that the plan lets the CLI write besides the work folder.
// XDG_CONFIG_HOME names the login folder of the run, so OpenCode reads the opencode.json that the runner seeds there from the runner folder (see Profile), and no other file of the owner.
// The launch closes the run: the project config, the Claude Code files and the external skills are off, and no update or download runs.
func (Adapter) Sandbox(plan agent.SandboxPlan, runDir string, write, _ []string) agent.Launch {
	box := openOutput(closedRun(runDir), write)

	box.Env["XDG_CONFIG_HOME"] = plan.LoginFolder()
	box.Env["TMPDIR"] = plan.Temp
	box.Env["XDG_CACHE_HOME"] = filepath.Join(plan.Temp, "cache")
	box.Env["XDG_STATE_HOME"] = filepath.Join(plan.Temp, "state")

	return box
}

// configContent is the variable that holds a config for the run, over the config files.
const configContent = "OPENCODE_CONFIG_CONTENT"

// permissionConfig is the config that opens folders outside the work folder to the file tools. OPENCODE_PERMISSION is not used: the profile sets it for a step with no edits.
type permissionConfig struct {
	Permission struct {
		ExternalDirectory map[string]string `json:"external_directory"`
	} `json:"permission"`
}

// openOutput returns the launch with the folder of each file of write allowed for the file tools, as a pattern of the folder with a /* tail.
func openOutput(launch agent.Launch, write []string) agent.Launch {
	if len(write) == 0 {
		return launch
	}

	var config permissionConfig

	config.Permission.ExternalDirectory = map[string]string{}
	for _, file := range write {
		config.Permission.ExternalDirectory[filepath.Dir(file)+"/*"] = "allow"
	}

	raw, _ := json.Marshal(config) //nolint:errcheck,errchkjson // a struct of strings always encodes

	if launch.Env == nil {
		launch.Env = map[string]string{}
	}

	launch.Env[configContent] = string(raw)

	return launch
}

// closedRun returns the closed-run environment.
func closedRun(runDir string) agent.Launch {
	return agent.Launch{Env: map[string]string{
		"OPENCODE_CONFIG_DIR":              filepath.Join(runDir, "config"),
		"XDG_CONFIG_HOME":                  filepath.Join(runDir, "xdg"),
		"OPENCODE_DISABLE_PROJECT_CONFIG":  "1",
		"OPENCODE_DISABLE_CLAUDE_CODE":     "1",
		"OPENCODE_DISABLE_EXTERNAL_SKILLS": "1",
		"OPENCODE_DISABLE_AUTOUPDATE":      "1",
		"OPENCODE_DISABLE_MODELS_FETCH":    "1",
		"OPENCODE_DISABLE_LSP_DOWNLOAD":    "1",
	}}
}
