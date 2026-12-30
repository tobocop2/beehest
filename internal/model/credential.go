package model

// Role names the forge identity that a credential belongs to: a role of the engine, or the name that a step asks for with sandbox(credential = ...).
type Role string

// RoleWriter is the identity that every push, comment and merge of the engine runs as.
const RoleWriter Role = "writer"

// RoleTracker is the identity that the engine calls the issue tracker as, for a tracker that holds its own token.
const RoleTracker Role = "tracker"

// Engine reports whether the role is one that only the engine uses. Any other name is a credential that a step can ask for.
func (r Role) Engine() bool { return r == RoleWriter || r == RoleTracker }

// CredentialEnv lists the variables of a step with a credential: the token, the config folder of gh, and no question of gh.
func CredentialEnv(token, folder string) []string {
	return []string{"GH_TOKEN=" + token, "GH_CONFIG_DIR=" + folder, "GH_PROMPT_DISABLED=1"}
}

// CredentialVars lists the names that the env of a step with a credential cannot set: those of CredentialEnv and the second name of the token.
func CredentialVars() []string {
	return []string{"GH_TOKEN", "GH_CONFIG_DIR", "GH_PROMPT_DISABLED", "GITHUB_TOKEN"}
}

// HasWriter reports whether the project declares a writer credential.
func (p Project) HasWriter() bool {
	_, declared := p.Credentials[RoleWriter]

	return declared
}

// Credential says where the engine reads the token of a role. It sets File or Command, never both.
type Credential struct {
	// File is a path inside ~/.config/beehest/credentials. A leading ~/ means the home folder.
	File string
	// Command is a program and its arguments, run once at start with no shell. Its trimmed output is the token.
	Command []string
	// CILocked is the statement of the owner that the token cannot change CI files, for a token whose permissions the forge does not show.
	CILocked bool
}

// CIWrite is the answer of a forge to whether a token can change the CI files of the repository.
type CIWrite uint8

// The closed set of answers. The zero value is CIWriteUnknown, so an answer that was never read is never CIWriteNo.
const (
	CIWriteUnknown CIWrite = iota
	CIWriteNo
	CIWriteYes
)
