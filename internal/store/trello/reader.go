package trello

import (
	"cmp"
	"context"
	"net/url"
	"slices"
	"strconv"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store"
)

// Comments returns every comment of the card, oldest first, with no marker line. The API does not state the order of the actions, so the store sorts them by date and then by id.
// The association of a comment is OWNER when the account of the token wrote it and MEMBER when another account did.
func (s *Store) Comments(ctx context.Context, id string) ([]model.ItemComment, error) {
	link, err := shortLink(id)
	if err != nil {
		return nil, err
	}

	actions, err := s.commentActions(ctx, link)
	if err != nil {
		return nil, err
	}

	me, err := s.self(ctx)
	if err != nil {
		return nil, err
	}

	return commentRows(actions, me), nil
}

// commentRows makes the comments of the actions, with the association that the account of the token gives each.
func commentRows(actions []action, me string) []model.ItemComment {
	rows := make([]model.ItemComment, len(actions))
	for index, one := range actions {
		rows[index] = model.ItemComment{Text: store.Visible(one.Data.Text), Association: associationOf(one.CreatorID, me)}
	}

	return rows
}

// commentActions reads the comment actions of a card page by page until a page is empty, oldest first. It refuses after maxPages pages.
func (s *Store) commentActions(ctx context.Context, link string) ([]action, error) {
	var all []action

	for page := range maxPages {
		var got []action

		query := url.Values{"filter": {"commentCard"}, "page": {strconv.Itoa(page)}}
		if err := read(ctx, s.api, "/cards/"+link+"/actions", query, &got); err != nil {
			return nil, err
		}

		if len(got) == 0 {
			slices.SortStableFunc(all, byDate)

			return all, nil
		}

		all = append(all, got...)
	}

	return nil, store.Refuse("store: the card has more than %d pages of comments; refusing", maxPages)
}

// byDate orders actions by date, and by id when two have one date.
func byDate(a, b action) int {
	return cmp.Or(cmp.Compare(a.Date, b.Date), cmp.Compare(a.ID, b.ID))
}
