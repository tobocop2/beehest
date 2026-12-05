package model

// FindingKind names a rule a shell command broke.
type FindingKind string

// The rules a shell command can break.
const (
	FindingBulkStaging  FindingKind = "bulk-staging"
	FindingRemoteDelete FindingKind = "remote-delete"
	FindingDeleteText   FindingKind = "delete-text"
	FindingLocalDelete  FindingKind = "local-delete"
	FindingUnparsed     FindingKind = "unparsed"
	FindingOpaque       FindingKind = "opaque-command"
	FindingGitAuthor    FindingKind = "git-author"
	FindingGitBypass    FindingKind = "git-bypass"
	FindingEnvOverride  FindingKind = "env-override"
	FindingConfigRead   FindingKind = "config-read"
	FindingGitWrite     FindingKind = "git-write"
	FindingProtected    FindingKind = "protected-path"
	FindingZshExpansion FindingKind = "zsh-expansion"
	FindingLaptopCopy   FindingKind = "laptop-copy"
)

// FindingKinds returns the fourteen kinds, sorted by name.
func FindingKinds() []FindingKind {
	return []FindingKind{
		FindingBulkStaging, FindingConfigRead, FindingDeleteText, FindingEnvOverride, FindingGitAuthor,
		FindingGitBypass, FindingGitWrite, FindingLaptopCopy, FindingLocalDelete, FindingOpaque, FindingProtected, FindingRemoteDelete, FindingUnparsed, FindingZshExpansion,
	}
}

// FindingKindNames returns the names of the kinds, in the order of FindingKinds.
func FindingKindNames() []string {
	kinds := FindingKinds()
	names := make([]string, 0, len(kinds))

	for _, kind := range kinds {
		names = append(names, string(kind))
	}

	return names
}

// Finding is one forbidden command found in a shell command, with the text that matched.
type Finding struct {
	Kind FindingKind
	Text string
}
