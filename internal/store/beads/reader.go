package beads

import (
	"context"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store"
)

var (
	_ store.Reader       = (*Store)(nil)
	_ store.ParentReader = (*Store)(nil)
)

// Comments returns the comments of the item, oldest first, from bd comments. A marker line that a write added is dropped.
// beads holds only the text of the owner, so each comment has AssociationOwner.
func (s *Store) Comments(ctx context.Context, id string) ([]model.ItemComment, error) {
	done := s.run.Run(ctx, []string{argComments, id, argJSON})
	if done.ExitCode != 0 {
		return nil, store.Refuse("REFUSE: cannot read the comments of item %s in beads", id)
	}

	rows, err := model.Decode[[]bdComment]("bd comments", done.Stdout)
	if err != nil {
		return nil, store.Unreadable(err)
	}

	comments := make([]model.ItemComment, len(rows))
	for i, row := range rows {
		comments[i] = model.ItemComment{Text: store.Visible(row.Text), Association: model.AssociationOwner}
	}

	return comments, nil
}

// Author returns AssociationOwner: beads holds only the text of the owner.
func (*Store) Author(context.Context, string) (model.Association, error) {
	return model.AssociationOwner, nil
}

// Parent returns the parent field of bd show, or an empty text for an item with no parent.
func (s *Store) Parent(ctx context.Context, id string) (string, error) {
	row, err := s.shown(ctx, id)
	if err != nil || row.Parent == "" {
		return "", err
	}

	return readableID(row.Parent)
}
