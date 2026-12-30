package model

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// SSHAgentVar is the variable that holds the socket of the SSH agent of the owner. No step gets it.
const SSHAgentVar = "SSH_AUTH_SOCK"

// DatabaseVar is the variable that holds the address of the Postgres database of the state, with its password. No step gets it.
const DatabaseVar = "BEEHEST_DATABASE_URL"

// Sandbox is the sandbox setting of one agent step as the run records it. A step with no sandbox records no value (nil), and a record
// without the value replays as a step with no sandbox. Network lists the domains that the shell may reach. Credential names the credential of the project whose token
// a command or write step gets, or is empty. It holds the name and never the token, because the run records it.
type Sandbox struct {
	Network    []string `json:"network,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

// SandboxMode is the sandbox default of a project: whether a step that sets no sandbox runs in the sandbox.
type SandboxMode string

// The values of the sandbox key of a project file.
const (
	SandboxOn  SandboxMode = "on"
	SandboxOff SandboxMode = "off"
)

// ErrUnknownSandboxMode is returned when text names no sandbox mode.
var ErrUnknownSandboxMode = errors.New("unknown sandbox mode")

// ParseSandboxMode returns the sandbox mode that text names.
func ParseSandboxMode(text string) (SandboxMode, error) {
	for _, mode := range []SandboxMode{SandboxOn, SandboxOff} {
		if string(mode) == text {
			return mode, nil
		}
	}

	return "", fmt.Errorf("%w %q: use one of on, off", ErrUnknownSandboxMode, text)
}

// SandboxByDefault is true when the project has the sandbox on: its file says sandbox = "on" or sets no sandbox key.
func (p Project) SandboxByDefault() bool { return p.Sandbox == SandboxOn }

// SandboxOffLine is the line that a run prints when its sandbox mode is off. It names the setting and what it does.
const SandboxOffLine = `sandbox = "off": the agent steps of this run start with no sandbox, except a step that sets sandbox(...)`

// RunSandboxMode is the sandbox mode that a run of the project stores when it starts: on when the project has the sandbox on, and off otherwise.
func (p Project) RunSandboxMode() SandboxMode {
	if p.SandboxByDefault() {
		return SandboxOn
	}

	return SandboxOff
}

// domainName is a host name for the network list: labels of letters, digits and hyphens, with an optional leading "*." for all subdomains.
var domainName = regexp.MustCompile(`^(\*\.)?[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)+$`)

// skillName is the name of the folder of one skill: letters, digits, dots, underscores and hyphens, starting with a letter or a digit.
var skillName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// CheckSkill refuses a skill name that is no folder name, such as a path, "..", or an empty name, because the engine finds the skill in a folder of that name.
func CheckSkill(name string) error {
	if !skillName.MatchString(name) {
		return fmt.Errorf("%q is not the name of a skill. Write the name of the folder of the skill, such as review, with no path", name)
	}

	return nil
}

// CheckStepCredential refuses the name of a credential that no step may get: a text that is no plain name, and the roles that the engine keeps for itself.
func CheckStepCredential(name string) error {
	if !skillName.MatchString(name) {
		return fmt.Errorf("%q is not the name of a credential. Write a name of letters, digits, dots, underscores and hyphens, such as notes", name)
	}

	if Role(name).Engine() {
		return fmt.Errorf("the credential %q belongs to the engine, and no step gets it. Add a credential of its own for the step, with a token that can do only what the step needs", name)
	}

	return nil
}

// CheckNetwork refuses a network entry that is not a domain name. A URL, a path, a port or a bare "*" would name more than one host or none.
func CheckNetwork(domains []string) error {
	for _, domain := range domains {
		if !domainName.MatchString(domain) {
			return fmt.Errorf("sandbox network lists %q, which is not a domain name. Write a domain such as api.example.org, with no scheme, port or path", domain)
		}
	}

	return nil
}

// EnvPrefix starts the name of every file that the sandbox treats as a credential file, at any depth of the work folder.
const EnvPrefix = ".env"

// CredentialPatterns lists the credential paths of the engine, relative to the home folder. A step cannot remove an entry, and the project file can add to the list.
// An entry with * is a glob that the plan expands to the paths that exist. This list is the one source for the plan and for the check of the path lists.
func CredentialPatterns() []string {
	return []string{
		".ssh", ".aws", ".config/gh", ".config/gcloud", ".azure", ".gnupg", ".netrc", ".npmrc", ".pypirc", ".git-credentials", ".docker", ".kube",
		".cargo/credentials*", ".terraform.d", ".config/op", ".config/beehest", ".claude*", "Library/Keychains", ".local/share/keyrings",
	}
}

// ClosedNames lists the names that the sandbox of an agent keeps closed to writes at the top of the work folder: the git folder, the settings folder
// of the agent CLI and the two usual hook folders. A write there runs later, outside the sandbox, as the owner. An allow_write path with one of these
// names at any depth is refused.
func ClosedNames() []string {
	return []string{".git", ".claude", ".husky", ".githooks"}
}

// EnvOpenNames lists the whole file names, in any case, of the example files that start with the credential file prefix and that hold no secret. A regular
// file with one of these names does not stop a step from starting under an enforcer that cannot close a single file inside a folder that the step may read.
func EnvOpenNames() []string {
	return []string{".env.example", ".env.sample", ".env.template", ".env.dist"}
}

// parts splits a path into its names, without empty names, "." and the home mark.
func parts(path string) []string {
	var out []string

	for _, name := range strings.Split(path, "/") {
		if name != "" && name != "." && name != "~" {
			out = append(out, name)
		}
	}

	return out
}

// ClosedPart returns the name in path that is a closed name or starts with the credential file prefix, or "" when there is none.
func ClosedPart(path string) string {
	for _, name := range parts(path) {
		if slices.ContainsFunc(ClosedNames(), func(closed string) bool { return strings.EqualFold(closed, name) }) || isEnvName(name) {
			return name
		}
	}

	return ""
}

// isEnvName reports whether a name starts with the credential file prefix, in any case: a case-insensitive disk reads .ENV as .env.
func isEnvName(name string) bool {
	return len(name) >= len(EnvPrefix) && strings.EqualFold(name[:len(EnvPrefix)], EnvPrefix)
}

// EnvPart returns the name in path that starts with the credential file prefix, or "" when there is none.
func EnvPart(path string) string {
	for _, name := range parts(path) {
		if isEnvName(name) {
			return name
		}
	}

	return ""
}

// HomeCredential returns the credential path (written ~/...) that a path under the home folder is, is inside, or holds, or "" when there is none.
// A path that is not written ~ or ~/... returns "". The home folder itself holds every credential path.
func HomeCredential(path string) string {
	if !IsHomePath(path) {
		return ""
	}

	rest := parts(path)
	if len(rest) == 0 {
		return "~/"
	}

	for _, pattern := range CredentialPatterns() {
		if sameStart(strings.Split(pattern, "/"), rest) {
			return "~/" + pattern
		}
	}

	return ""
}

// sameStart reports whether the names of two paths agree, without case, as far as the shorter one goes, where a name of the pattern may hold a glob.
func sameStart(pattern, names []string) bool {
	for i := range min(len(pattern), len(names)) {
		if ok, err := filepath.Match(strings.ToLower(pattern[i]), strings.ToLower(names[i])); err != nil || !ok {
			return false
		}
	}

	return true
}

// StepDeniedEnv lists the variables that no step and no sandboxed gate gets: the forge tokens, the socket of the SSH agent and the address of the database.
func StepDeniedEnv() []string {
	return []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GITLAB_TOKEN", "CI_JOB_TOKEN", SSHAgentVar, DatabaseVar}
}

// envNamePattern matches the name of an environment variable that a shell can read.
var envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// CheckGateEnv refuses a gate_env entry that is not the name of a variable, such as a NAME=value pair, or that names a variable that no gate gets: one of
// StepDeniedEnv or one of logins, the login variables of the agents. The message gives the position of a malformed entry and not its text, which can be a secret.
func CheckGateEnv(names, logins []string) error {
	for i, name := range names {
		if !envNamePattern.MatchString(name) {
			return fmt.Errorf("entry %d of gate_env is not the name of a variable. Write the name alone, such as \"JAVA_HOME\", with no value", i+1)
		}

		if slices.Contains(StepDeniedEnv(), name) || slices.Contains(logins, name) {
			return fmt.Errorf("gate_env lists %s, which no gate in the sandbox gets, because the gate runs code that an agent wrote. Remove the name", name)
		}
	}

	return nil
}

// CheckAllowWrite refuses an allow_write entry that is empty, that holds a parent reference, which could leave the folder it starts from, or that
// reopens what the sandbox keeps closed: a credential path under the home folder, a .env file, .git, .claude, .husky or .githooks.
func CheckAllowWrite(paths []string) error {
	for _, path := range paths {
		if strings.TrimSpace(path) == "" {
			return errors.New("sandbox allow_write holds an empty path. Give a path")
		}

		if strings.Contains(path, "..") {
			return fmt.Errorf("sandbox allow_write lists %q, which holds \"..\". Write the path without it", path)
		}

		if name := ClosedPart(path); name != "" {
			return fmt.Errorf("sandbox allow_write lists %q, which reaches %s. The sandbox keeps that name closed. Remove the path", path, name)
		}

		if secret := HomeCredential(path); secret != "" {
			return fmt.Errorf("sandbox allow_write lists %q, which overlaps the credential path %s. Remove the path", path, secret)
		}
	}

	return nil
}

// CheckSandboxRead refuses a sandbox_read entry that opens a credential: the whole file system, the home folder, a credential path under the home
// folder or a path that holds one, and a .env file. Plan time checks the absolute paths against the real home folder.
func CheckSandboxRead(paths []string) error {
	for _, path := range paths {
		switch {
		case len(parts(path)) == 0:
			return fmt.Errorf("sandbox_read lists %q, which is the file system or the home folder. List the folders that the shell needs", path)
		case HomeCredential(path) != "":
			return fmt.Errorf("sandbox_read lists %q, which overlaps the credential path %s. Remove the path", path, HomeCredential(path))
		case EnvPart(path) != "":
			return fmt.Errorf("sandbox_read lists %q, which reaches %s. The sandbox keeps that name closed. Remove the path", path, EnvPart(path))
		}
	}

	return nil
}
