// Package store holds the contracts of the issue tracker and the claim rows, with their errors. Each backend is a child package.
package store

import (
	"context"

	"github.com/tobocop2/beehest/internal/model"
)

// Tracker is an issue tracker: work items and their parents. beads, GitHub Issues and the local store implement it. The claim rows are not part of it.
// ItemFields lists the names of the fields that Item returns; every tracker declares id, title and body. It needs no call to the tracker.
// Item reads one item and returns one value for each declared field. A failed read is an error.
// ItemList returns the open items that carry the label, or every open item when label is empty. A label that no item carries gives an empty list. The tracker applies the label itself.
type Tracker interface {
	ItemFields() []string
	Item(ctx context.Context, id string) (map[string]string, error)
	ItemList(ctx context.Context, label string) ([]model.Item, error)
}

// Reader is a tracker that a workflow can read beyond the fields of Item. It is a separate contract from Tracker, so a tracker with no read of comments
// stays valid; a caller asks for it with a type assertion and refuses the call when the tracker lacks it.
//
// Comments returns every comment of the item, oldest first, with its text and the association of its author, and with no marker line that a write added.
// A tracker whose comments come only from the owner gives AssociationOwner to each. An item with no comment gives an empty list.
type Reader interface {
	Comments(ctx context.Context, id string) ([]model.ItemComment, error)
}

// ParentReader is a tracker whose items have a parent link. A tracker with no such link does not implement it, and a caller refuses a parent read on it.
//
// Parent returns the id of the parent item, or an empty text when the item has none. An item that the tracker does not have, and a read that fails, are errors.
type ParentReader interface {
	Parent(ctx context.Context, id string) (string, error)
}

// AuthorReader is a tracker that names who created an item. A tracker whose items come only from the owner implements it and gives AssociationOwner.
// Any other tracker that can name an author implements it too, so the engine never reads an item as the owner's by default.
//
// Author returns how the creator of the item stands to the account of the token. An item with no known creator gives an association that counts as foreign.
// A read that fails is an error, never an association.
type AuthorReader interface {
	Author(ctx context.Context, id string) (model.Association, error)
}

// ClaimRows stores the claim rows of the project. The claim store keeps one row for each item and grants the lease, which bd renews on Beat.
// beads and the local store fill it, whatever tracker the project uses, because both have atomic operations and leases.
//
// A method that cannot read or write its backend returns an error and never a guess: a failed read is no answer.
// TryHold sets the holder only when no holder is set. It returns nil when it lost, so a caller reads HeldRows to learn the winner.
// Reclaim frees the row only when the lease of its holder ended, and reports whether it did.
// Free changes the row only while row.Holder holds it. A row of another holder stays as it is, and the call returns model.ErrRowMoved. Free on a missing row is not an error.
type ClaimRows interface {
	HeldRows(ctx context.Context) ([]model.ClaimRow, error)
	TryHold(ctx context.Context, row model.ClaimRow) error
	Beat(ctx context.Context, holder string) error
	Reclaim(ctx context.Context, item string) (bool, error)
	Free(ctx context.Context, row model.ClaimRow) error
}
