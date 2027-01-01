// Package model holds the domain types and enums every other package shares.
package model

import (
	"os"
	"strings"
	"time"
)

// Agent names an agent CLI that beehest can start. The agent package of each CLI exports its name.
type Agent string

// Runner is one agent login. It holds no token: Keychain names the entry that does.
type Runner struct {
	Name      string
	Agent     Agent
	ConfigDir string
	Keychain  string
	// BaseURL is the address of the model server that the CLI calls in place of its hosted service, or "".
	BaseURL string `json:",omitempty"`
	// APIKeyEnv names the variable of beehest that holds the key of that server, or "". The runner holds the name, never the key.
	APIKeyEnv string `json:",omitempty"`
}

// Project is one project profile, from projects/<name>.star. Forge is empty for a project with no forge.
// Source is a git URL or an absolute path, and is empty for a project that gets its clone URL from its forge.
type Project struct {
	Name    string
	Repo    string
	Source  string
	Tracker TrackerName
	Claims  ClaimsName
	Forge   ForgeName
	// Blocks are the config blocks of the tracker, the claim store and the forge that the project names, by block name. An adapter that declares a block reads its own by that name.
	// The block of the build host adapter is in Host.Block.
	Blocks map[string]*Block
	// Tools is the programs that the project needs on the path, git first: the registry computes it from the adapters the project names.
	Tools      []string
	BaseBranch string
	Gate       string
	// GateSteps is the ordered gate list: one named command for each step. A project sets Gate or GateSteps, never both.
	GateSteps []GateSpec
	// TestReport is the report glob of a gate string. A gate list sets Report on each step instead.
	TestReport string
	// Notify is the program and its arguments that the engine runs when a wait for the owner opens. Empty means no notice.
	Notify []string
	// NotifyTimeout is the limit on the notify command. The config fills it, from one second to ten minutes. Zero (a profile built outside the config) means the default of 30 seconds.
	NotifyTimeout time.Duration
	PinFile       string
	// GateProgram lists the repository paths that hold the program of the gate: files, and directories that end in a slash. The config joins the files that the gate tools read with a non-empty owner list. Empty means the gate runs as it always did.
	GateProgram []string
	// PRLabel is the label that every pull request opened by the engine carries. The config fills it, so it is never empty for a loaded project.
	PRLabel   string
	BuildHost string
	// BuildHosts is every build host that a project with more than one declares, and BuildHost is the first: the default of a run.
	// It is empty when BuildHost is the only one.
	BuildHosts []string
	// Host is the host block of BuildHost. It is nil when BuildHost is "local".
	Host *HostConfig
	// ClusterHosts is the host block of each cluster when the project gives each cluster its own, or when the shared block has limits for some of them. It is nil when every cluster shares Host.
	ClusterHosts map[string]*HostConfig
	// LikeHosts is true when the blocks of ClusterHosts come from one shared block with limits, so a gate may be placed on any of the clusters.
	LikeHosts  bool
	Visibility Visibility
	// Sandbox is the default for a step that sets no sandbox. SandboxRead and SandboxDeny extend the read base and the credential list of the engine.
	Sandbox     SandboxMode
	SandboxRead []string
	SandboxDeny []string
	// GateNetwork lists the domains that the gate command may reach, and GateAllowWrite the extra paths that it may write. The gate runs under the
	// same denied reads as an agent step. A gate on a build host runs outside the sandbox.
	GateNetwork    []string
	GateAllowWrite []string
	// GateEnv names the variables of beehest that a gate command gets under the sandbox, besides the short list of a command step.
	GateEnv []string
	// SandboxEnforcer is "auto" or the name of the enforcer that runs the gate under the sandbox. Empty means "auto".
	SandboxEnforcer string
	// MaxSpawnDepth is the deepest level of spawn below the run a user started. The config fills it, so it is 1 or more for a loaded project.
	MaxSpawnDepth int
	// LaneStartGap is the least time between the starts of two lanes of a round of the project. 0 means no limit.
	LaneStartGap time.Duration
	// Needs names the programs that the gate calls. It is empty for a project that names none.
	Needs Needs
	// SecurityAlerts is true when a merge must find no open security alert at the gated head. A forge that cannot read alerts refuses the start.
	SecurityAlerts bool
	// Credentials says where the engine reads the token of each role. A project with none runs its forge calls with the login of the owner.
	Credentials map[Role]Credential
	// TrustedAuthors is the accounts whose items, pull requests and comments count as the owner's. A project that sets none has nil.
	TrustedAuthors TrustedAuthors `json:",omitempty"`
	// MergeHolders names whose reviews and review threads hold the merge of a pull request of the owner. Empty means every account. A forge that cannot tell the accounts apart refuses the start.
	MergeHolders MergeHolders `json:",omitempty"`

	// Vars are the free settings of the workflow of the project, as the file wrote them. The engine reads two keys, ci_once (CIOnceVar) and allow_no_checks (AllowNoChecksVar), and no other. The values are JSON values:
	// nil, bool, string, json.Number, []any and map[string]any. A project that sets none has nil.
	Vars map[string]any
	// RunnerSkillLoads maps the name of each runner of the config to whether its agent CLI has a line that loads a skill before the first turn. The engine fills it from the runner profiles.
	RunnerSkillLoads map[string]bool
}

// HasRepository reports whether the project has a git repository: it sets a source or a forge, and the forge gives the clone URL.
// A project with no repository runs its items in plain folders, and it cannot call a builtin that the step modules mark as needing a repository.
func (p Project) HasRepository() bool { return p.Source != "" || p.Forge != "" }

// Needs is what a run looks for before its first agent step: each program, on the PATH that the shell text Setup leaves.
type Needs struct {
	Programs []string
	Setup    string
}

// ToolGit is the program that every project needs on the path. The tools of an adapter arrive with its registration.
const ToolGit = "git"

// GitHooksKey is the config key of the hooks folder of git.
const GitHooksKey = "core.hooksPath"

// GitHooksValue is the one value of GitHooksKey that turns the hooks off: the empty place.
const GitHooksValue = os.DevNull

// GitHooksOff is the setting that points the hooks folder of git at the empty place. A caller passes it after the -c flag of git.
const GitHooksOff = GitHooksKey + "=" + GitHooksValue

func joinNames[T ~string](items []T) string {
	names := make([]string, len(items))
	for i, item := range items {
		names[i] = string(item)
	}

	return strings.Join(names, ", ")
}
