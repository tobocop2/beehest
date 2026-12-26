package model

import (
	"errors"
	"fmt"
	"slices"
)

// Association is how the author of an issue or a pull request stands to its repository, as the forge reports it.
type Association string

// The associations that the forge reports. Only AssociationOwner is the owner.
const (
	AssociationOwner                Association = "OWNER"
	AssociationMember               Association = "MEMBER"
	AssociationCollaborator         Association = "COLLABORATOR"
	AssociationContributor          Association = "CONTRIBUTOR"
	AssociationFirstTimeContributor Association = "FIRST_TIME_CONTRIBUTOR"
	AssociationFirstTimer           Association = "FIRST_TIMER"
	AssociationMannequin            Association = "MANNEQUIN"
	AssociationNone                 Association = "NONE"
)

// ErrUnknownAssociation is returned for text that names no association that the forge reports.
var ErrUnknownAssociation = errors.New("unknown author association")

// ParseAssociation returns the association that text names.
func ParseAssociation(text string) (Association, error) {
	all := []Association{
		AssociationOwner, AssociationMember, AssociationCollaborator, AssociationContributor,
		AssociationFirstTimeContributor, AssociationFirstTimer, AssociationMannequin, AssociationNone,
	}
	if found := Association(text); slices.Contains(all, found) {
		return found, nil
	}

	return "", fmt.Errorf("%w %q", ErrUnknownAssociation, text)
}

// foreign is the one rule that says whether another account wrote something: the author is not the owner, and the project does not list the author.
// An empty association counts as foreign. Every row that carries an author asks it.
func foreign(by Association, listed bool) bool { return by != AssociationOwner && !listed }

// Trusted reports whether the forge says the account is the owner, a member or a collaborator, so that its review can approve. Any other value, and an empty one, is not trusted.
// The list of a project does not count here: a listed author is no approver.
func (a Association) Trusted() bool {
	return a == AssociationOwner || a == AssociationMember || a == AssociationCollaborator
}

// Authored is one issue or pull request of an item and the association of its author. Number 0 is an item with no such thing.
// Named is true for an item that its tracker keys with no issue number and whose author the tracker named.
// Account is the author on the forge, empty when the read gave none. Listed is true when the project lists that account.
type Authored struct {
	Number      int
	Association Association
	Named       bool
	Account     Account
	Listed      bool
}

// Foreign reports whether another account wrote it. An item with no such issue or pull request is not foreign.
func (a Authored) Foreign() bool {
	return (a.Number != 0 || a.Named) && foreign(a.Association, a.Listed)
}

// Foreign reports whether another account wrote the item.
func (i Item) Foreign() bool { return foreign(i.Association, i.Listed) }

// Foreign reports whether another account wrote the comment.
func (c ItemComment) Foreign() bool { return foreign(c.Association, c.Listed) }

// Foreign reports whether another account wrote the pull request.
func (p OpenPull) Foreign() bool { return foreign(p.Association, p.Listed) }

// Foreign reports whether another account wrote the pull request.
func (p PullRequest) Foreign() bool { return foreign(p.AuthorAssociation, p.Listed) }

// Foreign reports whether another account wrote the review.
func (r Review) Foreign() bool { return foreign(r.AuthorAssociation, r.Listed) }

// Foreign reports whether another account wrote the comment.
func (c Comment) Foreign() bool { return foreign(c.AuthorAssociation, c.Listed) }

// Foreign reports whether another account wrote the comment.
func (n ThreadNote) Foreign() bool { return foreign(n.Association, n.Listed) }

// Authored is the pull request of the facts with its author. Facts with number 0 have no pull request.
func (f PullFacts) Authored() Authored {
	return Authored{Number: f.Number, Association: f.Association, Account: f.Writer, Listed: f.Listed}
}

// Origin is who wrote an item: its issue on the forge, and its pull request.
type Origin struct {
	Issue Authored
	Pull  Authored
}
