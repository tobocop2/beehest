package trello

import (
	"context"
	"net/url"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/store"
)

// Create refuses. beehest files no card on a Trello board, because the board has no list that an open card belongs to and no label that marks it.
func (*Store) Create(context.Context, string, store.NewItem) (string, bool, error) {
	return "", false, store.Refuse("REFUSE: beehest files no card on a Trello board. Use the local, beads or github tracker for a workflow that creates items")
}

// SetStatus moves a card to the closed list of the project. It sends nothing when the card is in that list. A card has no open state or hold state in Trello, so those refuse.
func (s *Store) SetStatus(ctx context.Context, id string, status store.Status) error {
	link, listID, err := s.closeTarget(ctx, id, status)
	if err != nil {
		return err
	}

	there, err := s.isIn(ctx, link, listID)
	if err != nil || there {
		return err
	}

	return s.api.put(ctx, "/cards/"+link, url.Values{"idList": {listID}})
}

// closeTarget checks that the status is closed and returns the short link of the card and the id of the closed list.
func (s *Store) closeTarget(ctx context.Context, id string, status store.Status) (link, listID string, err error) {
	if status != store.StatusClosed {
		return "", "", store.Refuse("REFUSE: a Trello card has no %s state. beehest only closes a card, by a move to the list %q", status, s.closedList)
	}

	if link, err = shortLink(id); err != nil {
		return "", "", err
	}

	listID, err = s.closedListID(ctx)

	return link, listID, err
}

// isIn says whether the list holds the card.
func (s *Store) isIn(ctx context.Context, link, listID string) (bool, error) {
	var now card
	if err := read(ctx, s.api, "/cards/"+link, url.Values{paramFields: {"idList"}}, &now); err != nil {
		return false, err
	}

	return now.IDList == listID, nil
}

// list is a list of the board.
type list struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// closedListID returns the id of the open list that has the closed list name. A name that matches no list or two lists is a refusal that names the open lists.
func (s *Store) closedListID(ctx context.Context) (string, error) {
	var lists []list
	if err := read(ctx, s.api, "/boards/"+s.board+"/lists", url.Values{paramFields: {"name"}}, &lists); err != nil {
		return "", err
	}

	matches := slices.DeleteFunc(slices.Clone(lists), func(one list) bool { return one.Name != s.closedList })
	if len(matches) == 1 {
		return matches[0].ID, nil
	}

	names := make([]string, len(lists))
	for index, one := range lists {
		names[index] = one.Name
	}

	return "", store.Refuse("REFUSE: %d open lists of the board are named %q (closed_list). The open lists are: %s", len(matches), s.closedList, strings.Join(names, ", "))
}

// Comment adds a comment with the marker line of the key at its end, once for each card and key: it reads the comments first and returns when one holds the marker.
// The read and the write are two calls, so two writers of one key at the same time can add two comments.
func (s *Store) Comment(ctx context.Context, id, key, text string) error {
	link, err := shortLink(id)
	if err != nil {
		return err
	}

	seen, err := s.commentActions(ctx, link)
	if err != nil {
		return err
	}

	if slices.ContainsFunc(seen, func(one action) bool { return store.HasMarker(one.Data.Text, key) }) {
		return nil
	}

	return s.api.post(ctx, "/cards/"+link+"/actions/comments", url.Values{"text": {store.WithMarker(text, key)}})
}
