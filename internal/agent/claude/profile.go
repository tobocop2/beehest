// Package claude is the agent adapter for the Claude Code CLI.
package claude

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// Name is the name the Claude Code agent is chosen by.
const Name model.Agent = "claude"

// Adapter is the Claude Code CLI.
type Adapter struct {
	// env is the environment of the caller, which the usage read passes to the CLI.
	env map[string]string
	// outer is the outer layer under which the usage read starts the CLI, or nil for none.
	outer sandbox.Enforcer
}

// New returns the Claude Code adapter. env is the environment of the caller, which the usage read passes to the CLI.
func New(env map[string]string) Adapter { return Adapter{env: env} }

// Under returns the adapter whose usage read starts the CLI under the outer layer, which is nil on a system that has none.
func (a Adapter) Under(outer sandbox.Enforcer) Adapter {
	a.outer = outer

	return a
}

// ReadUsage returns the usage of one runner, read through the CLI.
func (a Adapter) ReadUsage(ctx context.Context, runner model.Runner) model.Reading {
	return UsageReader{Base: a.env, Outer: a.outer}.Read(ctx, runner)
}

// ConfigFix is the fix of the doctor check of the config folder: how a person logs in to the CLI in dir.
func ConfigFix(dir string) string {
	return "Log in to it: CLAUDE_CONFIG_DIR=" + dir + " claude"
}

// TokenFix is the fix of the doctor check of the Keychain: how a person stores the token of the CLI in the entry.
func TokenFix(entry string) string {
	return "Run `claude setup-token`, then: security add-generic-password -s " + entry + " -a $USER -w"
}

// Profile returns the command line and the login variables of Claude Code.
// Print mode cannot ask for permission, so a call that needs it is refused. "--allowedTools Bash" runs shell commands.
// "--permission-mode acceptEdits" (EditArgs, left out for a step with edits = False) accepts the file tools
// inside the work folder and refuses them outside it, except in a sandboxed run, where the CLI forces the mode default and the Edit allow rule of the
// work folder opens the file tools (Sandbox). It does not fence Bash: a shell command can write outside the work folder unless the sandbox confines it.
// The prompt arrives on stdin, so the list after --allowedTools takes no prompt by mistake.
func (Adapter) Profile() agent.Profile {
	return agent.Profile{ //nolint:gosec // the token variable name, not a credential
		Binary:     "claude",
		Args:       []string{"-p", "--output-format", streamJSON, "--verbose", "--allowedTools", bashTool},
		EditArgs:   []string{"--permission-mode", "acceptEdits"},
		ConfigVars: []string{"CLAUDE_CONFIG_DIR", "CLAUDE_SECURESTORAGE_CONFIG_DIR"},
		ConfigHome: ".claude",
		TokenVar:   "CLAUDE_CODE_OAUTH_TOKEN",
		ModelFlag:  "--model",
		Resume:     func(id string) []string { return []string{"--resume", id} },
		SkillLine:  func(name string) string { return "/" + pluginName + ":" + name },
		TurnsFlag:  "--max-turns",
		BudgetFlag: "--max-budget-usd",
		Windows:    usageWindows(), Answers: sessionAnswers,
		Sandbox:    true,
		MinVersion: minSandboxVersion,
		Binds:      []string{".git", ".git/hooks", ".claude", ".claude/hooks", ".claude/settings.json", ".claude/settings.local.json"},
		OuterOS:    scrubOpensWritesOn,
		Input:      messageInput(),

		// A project agent with permissionMode: acceptEdits edits files in a run with the permission mode default (testdata/subagents-edit.jsonl).
		SubagentsEdit: true,
	}
}

// attribution is the attribution setting of Claude Code. An empty commit and pr and a false sessionUrl omit the Co-Authored-By trailer of commits, the
// attribution text of pull requests and the session link. Every Claude Code version reads this form; the value false needs v2.1.281.
type attribution struct {
	Commit     string `json:"commit"`
	PR         string `json:"pr"`
	SessionURL bool   `json:"sessionUrl"`
}

// noAttribution is the attribution setting that every launch carries: the commits of an agent have no trailer that names the CLI.
func noAttribution() *attribution { return &attribution{Commit: "", PR: "", SessionURL: false} }

// noSettingSources is the flag that loads no user, project or local settings file, with an empty value.
func noSettingSources() []string { return []string{"--setting-sources", ""} }

// plainSettings is the settings of one run with no sandbox: the attribution and the allow rules of the output files.
type plainSettings struct {
	Attribution *attribution `json:"attribution,omitempty"`
	Permissions *allowOnly   `json:"permissions,omitempty"`
}

// allowOnly is the permission rules of a run with no sandbox: allow rules only.
type allowOnly struct {
	Allow []string `json:"allow"`
}

// Plain returns `--settings` with inline JSON for a run with no sandbox.
// The empty setting sources load no settings file of the runner, so no skill, hook or plugin of the runner loads; the --settings JSON is the whole
// settings of the run. The model, the permission mode and the allowed tools reach the CLI as flags, and the login as the variables of the profile.
// A run that may start no subagent has the subagent tools removed (denyTools) and the skills of the CLI itself turned off (subagentEnv), and does not start
// with a skill that starts one by itself (forkRefusal).
// Each file of in.Write is opened to the file tools by the same rules and working directory as in the sandbox.
// The skills reach the CLI as the plugin folder of the sandbox does, so a run with no sandbox loads them too. Every launch carries noAttribution in the same settings.
func (Adapter) Plain(in agent.LaunchInput) agent.Launch {
	settings := plainSettings{Attribution: noAttribution()}

	if len(in.Write) > 0 {
		settings.Permissions = &allowOnly{Allow: outputRules(in.Write)}
	}

	plugin := skillsPlugin(in.Skills, in.RunDir)
	args := slices.Concat(noSettingSources(), denyTools(subagentTools(in)), addDirs(slices.Concat(outputDirs(in.Write), plugin.readDirs())), plugin.args)

	raw, _ := json.Marshal(settings) //nolint:errcheck,errchkjson // a struct of strings always encodes
	args = append(args, "--settings", string(raw))

	return agent.Launch{Args: args, Env: subagentEnv(in), Files: plugin.files, Copies: plugin.copies, Refusal: forkRefusal(in)}
}

// streamLine is the part of a stream-json line that names the session and holds the last message.
type streamLine struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	SessionID string `json:"session_id"`
	Result    string `json:"result"`
}

// Line reads the session id from the init line and the final message from the result line of the stream.
func (Adapter) Line(line string) (string, string) {
	parsed, err := model.Decode[streamLine]("the claude output", line)
	if err != nil {
		return "", ""
	}

	switch {
	case parsed.Type == systemType && parsed.Subtype == initSubtype:
		return parsed.SessionID, ""
	case parsed.Type == "result":
		return parsed.SessionID, parsed.Result
	}

	return "", ""
}

// TranscriptPath returns <configDir>/projects/<dir with each other character as '-'>/<session>.jsonl.
func (Adapter) TranscriptPath(configDir, dir, session string) string {
	folder := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}

		return '-'
	}, dir)

	return filepath.Join(configDir, "projects", folder, session+".jsonl")
}
