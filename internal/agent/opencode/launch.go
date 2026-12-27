package opencode

import (
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

// Plain returns the launch of a run with no sandbox. The run stays open: the launch only opens each file of in.Write to the file tools, gives the CLI each
// skill of in.Skills, denies the edits and the subagents of a run that may not use them and loads the plugin that ends a long wait (see inlineConfig). It also
// opens the path of a work folder that goes through a link.
func (Adapter) Plain(in agent.LaunchInput) agent.Launch {
	return inlineConfig(agent.Launch{}, in, linkedSpelling(in.Dir)...)
}

// Sandbox returns the closed-run launch and the variables that OpenCode needs inside the confinement that the runner gives it. OpenCode has no sandbox setting: the runner starts
// the whole CLI under the enforcer of beehest, which closes every path that the plan does not list, the home folder included. The temporary, cache and state folders of
// OpenCode then lie in the temporary folder of the plan, the one place that the plan lets the CLI write besides the work folder.
// XDG_CONFIG_HOME names the login folder of the run, and OPENCODE_CONFIG_DIR its opencode folder, so OpenCode reads the opencode.json that the runner seeds
// there from the runner folder (see Profile), and no other file of the owner.
// The launch closes the run: the project config, the Claude Code files and the external skills are off, and no update or download runs. The CLI still
// loads each skill of in.Skills, from its copy in the run folder, which the plan opens with the rest of the run folder.
// The Go module cache of the plan is open to the file tools and to the go command of the shell. The enforcer keeps it read only.
func (Adapter) Sandbox(plan agent.SandboxPlan, in agent.LaunchInput) agent.Launch {
	box := inlineConfig(closedRun(), in, slices.Concat(cacheFolders(plan), linkedSpelling(in.Dir))...)
	maps.Copy(box.Env, plan.ConfinedGoEnv())
	maps.Copy(box.Files, installedFiles())
	box.LoginCopies = map[string]string{seededConfig: filepath.Join(in.RunDir, installedFolder)}

	box.Env["XDG_CONFIG_HOME"] = plan.LoginFolder()
	box.Env["OPENCODE_CONFIG_DIR"] = filepath.Join(plan.LoginFolder(), seededConfig)
	box.Env["TMPDIR"] = plan.Temp
	box.Env["TMPPREFIX"] = filepath.Join(plan.Temp, "zsh")
	box.Env["XDG_CACHE_HOME"] = filepath.Join(plan.Temp, "cache")
	box.Env["XDG_STATE_HOME"] = filepath.Join(plan.Temp, "state")
	// OpenCode reads the .opencode folder of the home folder, and stops when the plan refuses that read. This variable moves what OpenCode takes as the home
	// folder. The shell of the run keeps HOME.
	box.Env["OPENCODE_TEST_HOME"] = plan.LoginFolder()

	return box
}

// configContent is the variable that holds a config for the run, over the config files.
const configContent = "OPENCODE_CONFIG_CONTENT"

// seededConfig is the folder of the login folder that holds the opencode.json that the runner seeds (see Profile).
const seededConfig = "opencode"

// skillsFolder is the folder of the run folder that holds the copy of each skill of the run, one folder per skill.
const skillsFolder = "skills"

// defaultAgent is the agent of OpenCode that runs a prompt when no config names another one. A run with a denied tool names it itself.
const defaultAgent = "build"

// deny is the permission value that takes a tool away from the run.
const deny = "deny"

// runConfig is the inline config of a run. Permission opens folders outside the work folder to the file tools and takes tools away; OPENCODE_PERMISSION is
// not used, because OpenCode 2.x does not read it. Agent holds the denials again for the agent of the run, whose own permission in a config file wins over
// Permission. Mode holds them once more, because OpenCode 1.x merges "mode" after "agent". DefaultAgent, set for a run that may not edit, keeps a config file
// from naming another agent, which has no denial. Skills names the folders that the CLI loads skills from, over the skill folders of its config.
// Plugin names the plugin of beehest. OpenCode adds it to the plugins of its config.
type runConfig struct {
	Permission   permission             `json:"permission,omitzero"`
	Agent        map[string]agentConfig `json:"agent,omitempty"`
	Mode         map[string]agentConfig `json:"mode,omitempty"`
	DefaultAgent string                 `json:"default_agent,omitempty"`
	Skills       []string               `json:"skills,omitempty"`
	Plugin       []string               `json:"plugin"`
}

// agentConfig is the part of runConfig for one agent of OpenCode.
type agentConfig struct {
	Permission permission `json:"permission"`
}

// permission is the permission part of runConfig.
type permission struct {
	ExternalDirectory map[string]string `json:"external_directory,omitempty"`
	Edit              string            `json:"edit,omitempty"`
	Task              string            `json:"task,omitempty"`
	Subagent          string            `json:"subagent,omitempty"`
}

// cacheFolders returns the Go module cache of the plan, or no folder for a plan with none.
func cacheFolders(plan agent.SandboxPlan) []string {
	if plan.ModuleCache == "" {
		return nil
	}

	return []string{plan.ModuleCache}
}

// inlineConfig returns the launch with the folder of each file of in.Write, and each folder of open, allowed for the file tools, as a pattern of the folder with a /* tail, each
// folder of in.Skills copied into the skills folder of the run folder, which the config names, and the file edits and the subagents denied for a run that may not use them.
// The denial of the edits takes the write tool away too, so the prompt of such a run ends with the shell command that writes each file of in.Write.
// Every run gets the plugin that ends a long wait for the provider (see limits.js), so beehest waits and the time limit of the step does not run out.
func inlineConfig(launch agent.Launch, in agent.LaunchInput, open ...string) agent.Launch {
	launch.Files = limitsFiles()

	if len(in.Skills) > 0 {
		launch.Copies = skillCopies(in.Skills)
	}

	raw, _ := json.Marshal(configOf(in, open)) //nolint:errcheck,errchkjson // a struct of strings always encodes

	if launch.Env == nil {
		launch.Env = map[string]string{}
	}

	launch.Env[configContent] = string(raw)

	if !in.Edits {
		launch.PromptEnd = shellWrites(in.Write)
	}

	return launch
}

// shellWrites returns the end of the prompt of a run with no write tool: the shell command that writes each file of write, or "" with no file. A model that
// gets the path alone looks for a file tool, tries the code tool of OpenCode 2.x, which has no file access, and ends with its answer as text.
// The command is a printf and no here-document, which needs a temporary file. It is no echo, because some shells change a backslash in the text of an echo.
func shellWrites(write []string) string {
	var text strings.Builder

	for _, file := range write {
		text.WriteString("\n\nThis step has no tool that edits files. Only the shell tool can write the output file. " +
			"Before you finish, run this command with the shell tool, with your JSON object in place of {}:\n\n" +
			`printf '%s\n' '{}' > ` + model.ShellQuote(file) + "\n\n" +
			`Keep the single quotes around the JSON, and write an apostrophe inside it as \u0027.` + "\n")
	}

	return text.String()
}

// configOf returns the inline config of a run. open lists the folders that the file tools may use beside the ones of in.Write.
func configOf(in agent.LaunchInput, open []string) runConfig {
	config := runConfig{Permission: denials(in), Plugin: []string{"file://" + filepath.Join(in.RunDir, limitsFolder)}}
	config.Permission.ExternalDirectory = openFolders(slices.Concat(agent.FoldersOf(in.Write), open))

	if !in.Edits || !in.Subagents {
		denied := map[string]agentConfig{defaultAgent: {Permission: denials(in)}}
		config.Agent, config.Mode = denied, denied
	}

	if !in.Edits {
		config.DefaultAgent = defaultAgent
	}

	if len(in.Skills) > 0 {
		config.Skills = []string{filepath.Join(in.RunDir, skillsFolder)}
	}

	return config
}

// denials returns the permission that takes the file edits and the subagent tool away from a run that may not use them. It is empty for a run that may use both.
// A run that may not edit gets no subagent, because a subagent has the permission of its own config. The tool is "task" in OpenCode 1.x and "subagent" in 2.x.
func denials(in agent.LaunchInput) permission {
	switch {
	case !in.Edits:
		return permission{Edit: deny, Task: deny, Subagent: deny}
	case !in.Subagents:
		return permission{Task: deny, Subagent: deny}
	default:
		return permission{}
	}
}

// openFolders returns the rules that allow each folder for the file tools, or nil with no folder.
func openFolders(folders []string) map[string]string {
	if len(folders) == 0 {
		return nil
	}

	allowed := make(map[string]string, len(folders))
	for _, folder := range folders {
		allowed[folder+"/*"] = "allow"
	}

	return allowed
}

// linkedSpelling returns the work folder dir when its path goes through a link, and nothing for any other path. OpenCode takes the target of the link as the work
// folder, so a path that spells the link would be an outside folder to its file tools.
func linkedSpelling(dir string) []string {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || real == filepath.Clean(dir) {
		return nil
	}

	return []string{dir}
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
