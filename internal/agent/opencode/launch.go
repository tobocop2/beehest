package opencode

import (
	"encoding/json"
	"path/filepath"

	"github.com/tobocop2/beehest/internal/agent"
)

// Plain returns the launch of a run with no sandbox. The run stays open: the launch only opens each file of write to the file tools and gives the CLI each
// skill of skills (see inlineConfig). With no file and no skill it is empty.
func (Adapter) Plain(runDir string, write, skills []string) agent.Launch {
	return inlineConfig(agent.Launch{}, runDir, write, skills)
}

// Sandbox returns the closed-run launch and the variables that OpenCode needs inside the confinement that the runner gives it. OpenCode has no sandbox setting: the runner starts
// the whole CLI under the enforcer of beehest, which closes every path that the plan does not list, the home folder included. The temporary, cache and state folders of
// OpenCode then lie in the temporary folder of the plan, the one place that the plan lets the CLI write besides the work folder.
// XDG_CONFIG_HOME names the login folder of the run, and OPENCODE_CONFIG_DIR its opencode folder, so OpenCode reads the opencode.json that the runner seeds
// there from the runner folder (see Profile), and no other file of the owner.
// The launch closes the run: the project config, the Claude Code files and the external skills are off, and no update or download runs. The CLI still
// loads each skill of skills, from its copy in the run folder, which the plan opens with the rest of the run folder.
func (Adapter) Sandbox(plan agent.SandboxPlan, runDir string, write, skills []string) agent.Launch {
	box := inlineConfig(closedRun(), runDir, write, skills)

	box.Env["XDG_CONFIG_HOME"] = plan.LoginFolder()
	box.Env["OPENCODE_CONFIG_DIR"] = filepath.Join(plan.LoginFolder(), seededConfig)
	box.Env["TMPDIR"] = plan.Temp
	box.Env["XDG_CACHE_HOME"] = filepath.Join(plan.Temp, "cache")
	box.Env["XDG_STATE_HOME"] = filepath.Join(plan.Temp, "state")

	return box
}

// configContent is the variable that holds a config for the run, over the config files.
const configContent = "OPENCODE_CONFIG_CONTENT"

// seededConfig is the folder of the login folder that holds the opencode.json that the runner seeds (see Profile).
const seededConfig = "opencode"

// skillsFolder is the folder of the run folder that holds the copy of each skill of the run, one folder per skill.
const skillsFolder = "skills"

// runConfig is the inline config of a run. Permission opens folders outside the work folder to the file tools; OPENCODE_PERMISSION is not used, because the
// profile sets it for a step with no edits. Skills names the folders that the CLI loads skills from, over the skill folders of its config.
type runConfig struct {
	Permission *permission `json:"permission,omitempty"`
	Skills     []string    `json:"skills,omitempty"`
}

// permission is the permission part of runConfig.
type permission struct {
	ExternalDirectory map[string]string `json:"external_directory"`
}

// inlineConfig returns the launch with the folder of each file of write allowed for the file tools, as a pattern of the folder with a /* tail, and each
// folder of skills copied into the skills folder of runDir, which the config names. With no file and no skill the launch is unchanged.
func inlineConfig(launch agent.Launch, runDir string, write, skills []string) agent.Launch {
	if len(write) == 0 && len(skills) == 0 {
		return launch
	}

	config := runConfig{Permission: writePermission(write)}

	if len(skills) > 0 {
		config.Skills = []string{filepath.Join(runDir, skillsFolder)}
		launch.Copies = skillCopies(skills)
	}

	raw, _ := json.Marshal(config) //nolint:errcheck,errchkjson // a struct of strings always encodes

	if launch.Env == nil {
		launch.Env = map[string]string{}
	}

	launch.Env[configContent] = string(raw)

	return launch
}

// writePermission returns the permission that allows the folder of each file of write for the file tools, or nil with no file.
func writePermission(write []string) *permission {
	if len(write) == 0 {
		return nil
	}

	allowed := permission{ExternalDirectory: make(map[string]string, len(write))}
	for _, file := range write {
		allowed.ExternalDirectory[filepath.Dir(file)+"/*"] = "allow"
	}

	return &allowed
}

// skillCopies maps the folder of each skill in the skills folder of the run, named as its source folder, to the source folder.
func skillCopies(skills []string) map[string]string {
	copies := make(map[string]string, len(skills))
	for _, source := range skills {
		copies[filepath.Join(skillsFolder, filepath.Base(source))] = source
	}

	return copies
}

// closedRun returns the closed-run environment.
func closedRun() agent.Launch {
	return agent.Launch{Env: map[string]string{
		"OPENCODE_DISABLE_PROJECT_CONFIG":  "1",
		"OPENCODE_DISABLE_CLAUDE_CODE":     "1",
		"OPENCODE_DISABLE_EXTERNAL_SKILLS": "1",
		"OPENCODE_DISABLE_AUTOUPDATE":      "1",
		"OPENCODE_DISABLE_MODELS_FETCH":    "1",
		"OPENCODE_DISABLE_LSP_DOWNLOAD":    "1",
	}}
}
