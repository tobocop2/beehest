package model

import (
	"errors"
	"fmt"
	"slices"
)

// MergeHolders names whose reviews and review threads hold the merge of a pull request of the owner. Empty is the same as HoldersAnyone.
type MergeHolders string

// The holders: every account, or only an account that has a relation to the repository.
const (
	HoldersAnyone  MergeHolders = "anyone"
	HoldersRelated MergeHolders = "related"
)

// ErrUnknownMergeHolders is returned when text names no holders.
var ErrUnknownMergeHolders = errors.New("unknown merge holders")

// ParseMergeHolders returns the holders that text names.
func ParseMergeHolders(text string) (MergeHolders, error) {
	all := []MergeHolders{HoldersAnyone, HoldersRelated}
	if found := MergeHolders(text); slices.Contains(all, found) {
		return found, nil
	}

	return "", fmt.Errorf("%w %q: use one of %s", ErrUnknownMergeHolders, text, joinNames(all))
}

// SetsAside is the one rule that says whether a review on the pull request does not hold its merge: the setting is on, the pull request is the owner's, and the forge says that the reviewer has no relation to the repository.
// An account that can push, a bot and an account that the project lists always hold. An account that is gone, and a relation or a push access that cannot be read, hold too.
func (h MergeHolders) SetsAside(pull Authored, by ThreadNote) bool {
	return h.sorts(pull) && by.stranger()
}

// SetsThreadAside says the same of a review thread. One comment of an account that holds makes the thread hold, and so does a comment that was not read.
func (h MergeHolders) SetsThreadAside(pull Authored, thread Thread) bool {
	known := len(thread.Comments) > 0 && !thread.More

	return h.sorts(pull) && known && !slices.ContainsFunc(thread.Comments, func(note ThreadNote) bool { return !note.stranger() })
}

// sorts reports whether the setting tells accounts apart on the pull request: it is on, and the pull request is the owner's.
func (h MergeHolders) sorts(pull Authored) bool {
	return h == HoldersRelated && !foreign(pull.Association, pull.Listed)
}

// stranger reports whether the forge says that the author is a person with no relation to the repository and no push access. The relation alone is not enough: GitHub gives NONE for some accounts that can push.
func (n ThreadNote) stranger() bool {
	none := []Association{AssociationNone, AssociationFirstTimeContributor, AssociationFirstTimer}

	return n.Author != "" && n.NoPush && !n.Bot && !n.Listed && slices.Contains(none, n.Association)
}
