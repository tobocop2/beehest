package gemini

import (
	"encoding/json"
	"path/filepath"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	// ledgerPath is the file where the hook writes a line before it runs the guard and a line after the guard ends, inside the run folder.
	ledgerPath = "beehest-guard-ledger"
	// hookTimeoutMillis is the time that Gemini gives the hook before it counts as failed, and a failed hook lets the call run. The guard command ends in milliseconds.
	hookTimeoutMillis = 300000
	// refusalPrefix starts the line of text that the wrapper prints when the guard ends in a way that gives no refusal.
	refusalPrefix = "beehest guard:"
)

// hookSettings is the settings file of the launch: it switches the hooks on and holds one BeforeTool hook.
type hookSettings struct {
	HooksConfig struct {
		Enabled bool `json:"enabled"`
	} `json:"hooksConfig"`
	Hooks struct {
		BeforeTool []hookGroup `json:"BeforeTool"`
	} `json:"hooks"`
	// Security names the auth type of the owner. The guard leaves it out; CarryLogin sets it.
	Security *securitySettings `json:"security,omitempty"`
}

// securitySettings is the security part of a settings file: the auth type that the CLI uses when no variable of the environment selects one.
type securitySettings struct {
	Auth struct {
		SelectedType string `json:"selectedType"`
	} `json:"auth"`
}

// text returns the settings file as JSON.
func (s hookSettings) text() string {
	raw, _ := json.Marshal(s) //nolint:errcheck,errchkjson // a struct of strings, booleans and numbers always encodes

	return string(raw)
}

// hookGroup is the hooks of one tool matcher.
type hookGroup struct {
	Matcher string        `json:"matcher"`
	Hooks   []hookCommand `json:"hooks"`
}

// hookCommand is one command hook, with its timeout in milliseconds.
type hookCommand struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

// Guard returns the launch that makes Gemini run command before each shell call of one run, through the BeforeTool hook of the user settings file of a private config folder.
// The runner makes the folder and GEMINI_CLI_HOME names it (Launch.LoginFiles). Gemini loads a user settings file with no ownership check, and skips a system settings file
// unless root owns the file and its folder, so the launch sets no system settings path.
// The hook command writes to the ledger of Launch.Ledger before the guard and after the guard ends, so the runner sees a hook that did not load as Result.GuardMissing and a hook that
// Gemini stopped before the guard ended as Result.DroppedHooks. Gemini runs the hook for a shell call only, so the ledger exists only after a call (LoadedOnCall).
// Gemini loads no hook of a settings file in a folder it does not trust, so GEMINI_CLI_TRUST_WORKSPACE trusts the work folder. GEMINI_SANDBOX=false keeps a
// container sandbox of the owner from dropping the settings file, and --extensions none closes the hooks of extensions.
// Gemini reads the settings of the work folder after the user settings, and no flag closes them: the Preflight of the profile refuses a step when that file holds a hook or sets hooksConfig.
// The settings of the owner are not read, and CarryLogin of the profile adds the auth type that the owner selected to the settings file of the launch.
// Each folder of a file of write is opened to the file tools (--include-directories), with or without a command. The skills list is not used: the profile has no SkillLine.
func (*Adapter) Guard(command, runDir string, write, _ []string) agent.Launch {
	launch := agent.Launch{Args: includeDirs(write)}

	if command == "" {
		return launch
	}

	launch.Args = append(launch.Args, "--extensions", "none")
	launch.LoginFiles = map[string]string{filepath.Join(settingsFolder, settingsName): settingsOf(wrapper(filepath.Join(runDir, ledgerPath), command))}
	launch.Env = map[string]string{
		"GEMINI_CLI_TRUST_WORKSPACE": "true",
		"GEMINI_SANDBOX":             "false",
	}
	launch.Ledger, launch.Hooked, launch.LoadedOnCall = ledgerPath, true, true

	return launch
}

// Sandbox returns the launch of Guard. The profile has no Sandbox, so the runner never asks for a plan.
func (a *Adapter) Sandbox(_ agent.SandboxPlan, guard, runDir string, write, skills []string) agent.Launch {
	return a.Guard(guard, runDir, write, skills)
}

// includeDirs returns --include-directories for the folder of each file of write, once for each folder.
func includeDirs(write []string) []string {
	var args []string

	for _, dir := range agent.FoldersOf(write) {
		args = append(args, "--include-directories", dir)
	}

	return args
}

// settingsOf returns the settings file with one BeforeTool hook on the shell tool that runs command.
func settingsOf(command string) string {
	var settings hookSettings

	settings.HooksConfig.Enabled = true
	settings.Hooks.BeforeTool = []hookGroup{{Matcher: shellTool, Hooks: []hookCommand{{Type: "command", Command: command, Timeout: hookTimeoutMillis}}}}

	return settings.text()
}

// wrapper returns the shell text of the hook: it writes "start" to the ledger, runs the guard command with the event on stdin, writes "decided" to the ledger, and ends with exit 2 and a line of text on
// stderr for every end of the guard except exit 0 and exit 2 with text. Gemini lets a call run when the hook ends with another code or with no text, so the wrapper
// closes both. The line starts with "beehest guard:" and is not JSON, because Gemini reads a text that is a JSON object as an answer, and an answer with no decision allows the call.
// The text of the guard goes to stderr unchanged, and its stdout is dropped, because Gemini reads stdout as JSON first.
func wrapper(ledger, command string) string {
	quoted := model.ShellQuote(ledger)

	return "echo start >> " + quoted + "; " +
		"text=$({ " + command + "; } 2>&1 >/dev/null); code=$?; " +
		"echo decided >> " + quoted + "; " +
		`[ "$code" -eq 0 ] && exit 0; ` +
		`[ "$code" -eq 2 ] && [ -n "$text" ] && { printf '%s\n' "$text" >&2; exit 2; }; ` +
		"echo \"" + refusalPrefix + " the command guard ended with code $code and no refusal, so the call is refused\" >&2; exit 2"
}
