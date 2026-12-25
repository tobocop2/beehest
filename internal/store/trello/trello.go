// Package trello implements store.Tracker, store.Reader and store.Writer over the REST API of Trello. A card is an item, and the cards of one board are the items of the project.
// A card has no parent link, so the store has no Parent method and does not implement store.ParentReader.
package trello

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store"
)

// Tracker is the name the Trello tracker is chosen by.
const Tracker model.TrackerName = "trello"

const (
	// IDPrefix makes the short link of a card an item id of the form that the engine accepts, and is the prefix that the tracker claims.
	IDPrefix   = "tr-"
	epicPrefix = "epic:"
	holdLabel  = "hold"
	// cardCap is the number of cards at which a list may be cut off. The API gives no page of the cards of a board.
	cardCap = 1000
	// actionPage is the number of actions of one page of the actions of a board.
	actionPage = 1000
	// paramFields is the query parameter that picks the fields of an answer.
	paramFields = "fields"
	// labelCap is the number of labels at which a list may be cut off. A read of the labels of a board takes at most this many.
	labelCap = 1000
	// maxPages is the number of pages that one read of actions follows before it refuses.
	maxPages = 50
)

var (
	_ store.Tracker = (*Store)(nil)
	_ store.Reader  = (*Store)(nil)
	_ store.Writer  = (*Store)(nil)
)

// Options set the transport. The zero value sends to api.trello.com with a client that has a timeout and follows no redirect.
// A Doer that the caller passes in gets no redirect protection from the store: the caller must refuse a redirect to keep the key and the token on the API address.
type Options struct {
	Doer    Doer
	BaseURL string
}

// Store is the cards of one board. It holds no file and no connection, so it needs no Close.
type Store struct {
	api        *client
	board      string
	closedList string
}

// New returns the store that the trello block describes. load reads the key file and the token file. A blank board or closed list, and an unreadable or empty file, are refusals.
func New(block *model.Block, load Loader, opts Options) (*Store, error) {
	cfg, err := readSettings(block)
	if err != nil {
		return nil, err
	}

	key, token, err := readCredentials(block, load)
	if err != nil {
		return nil, err
	}

	return &Store{api: newClient(opts.Doer, opts.BaseURL, key, token), board: cfg.board, closedList: cfg.closedList}, nil
}

// card is the part of a Trello card that the store reads.
type card struct {
	ShortLink string   `json:"shortLink"`
	Name      *string  `json:"name"`
	Desc      string   `json:"desc"`
	IDList    string   `json:"idList"`
	IDMembers []string `json:"idMembers"`
	IDLabels  []string `json:"idLabels"`
}

// label is a label of the board. The description of a card lists the ids of its labels, so the names come from the labels of the board.
type label struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Shapes returns an empty value of each type that the store decodes, keyed by the schema of the published description that describes it.
// The test of the fake checks each field of these types against the description.
func Shapes() map[string]any {
	return map[string]any{"Card": card{}, "Label": label{}, "Member": member{}, "TrelloList": list{}, "Action": action{}}
}

// ItemFields declares the fields that Item returns.
func (*Store) ItemFields() []string { return model.ItemFields() }

// shortLink returns the short link inside an item id, or a refusal when the id has another form.
func shortLink(id string) (string, error) {
	link, found := strings.CutPrefix(id, IDPrefix)
	if !found || link == "" || strings.IndexFunc(link, model.NotAlnum) >= 0 {
		return "", store.Refuse("REFUSE: %q is not a Trello card. The id of a card is tr- and its short link", id)
	}

	return link, nil
}

// Item returns the id, title, body and severity of a card. A missing card is an error.
func (s *Store) Item(ctx context.Context, id string) (map[string]string, error) {
	link, err := shortLink(id)
	if err != nil {
		return nil, err
	}

	found, names, err := s.labeledCard(ctx, link)
	if err != nil {
		return nil, err
	}

	title, err := store.ReadableTitle(found.Name)
	if err != nil {
		return nil, err
	}

	return map[string]string{"id": IDPrefix + link, "title": title, "body": found.Desc, "severity": string(severityOf(labelsOf(found, names)))}, nil
}

// labeledCard reads a card and the names of the labels of the board.
func (s *Store) labeledCard(ctx context.Context, link string) (card, map[string]string, error) {
	var found card
	if err := read(ctx, s.api, "/cards/"+link, url.Values{paramFields: {"shortLink,name,desc,idLabels"}}, &found); err != nil {
		return card{}, nil, err
	}

	names, err := s.labelNames(ctx)

	return found, names, err
}

// severityOf gives the first label that names a severity, or P? when none does.
func severityOf(labels []string) model.Severity {
	for _, name := range labels {
		if parsed, err := model.ParseSeverity(name); err == nil {
			return parsed
		}
	}

	return model.SeverityUnknown
}

// ItemList lists the open cards of the board that are not in the closed list and are not epics, in the order of the board. With a label, only the cards that carry it.
func (s *Store) ItemList(ctx context.Context, label string) ([]model.Item, error) {
	found, err := s.lookups(ctx)
	if err != nil {
		return nil, err
	}

	var cards []card
	if err = read(ctx, s.api, "/boards/"+s.board+"/cards", nil, &cards); err != nil {
		return nil, err
	}

	if len(cards) >= cardCap {
		return nil, store.Refuse("store: the board has %d cards or more, the list may be cut off; refusing", cardCap)
	}

	return found.rows(cards, label)
}

// rows makes the items of the cards that are open, carry the label and are not epics.
func (l lookup) rows(cards []card, label string) ([]model.Item, error) {
	items := make([]model.Item, 0, len(cards))

	for _, one := range cards {
		if one.IDList == l.closed || !hasLabel(labelsOf(one, l.labels), label) {
			continue
		}

		title, err := store.ReadableTitle(one.Name)
		if err != nil {
			return nil, err
		}

		if !strings.HasPrefix(title, epicPrefix) {
			items = append(items, l.item(one, title))
		}
	}

	return items, nil
}

// hasLabel says whether a card carries the label. An empty label matches every card.
func hasLabel(labels []string, label string) bool {
	return label == "" || slices.Contains(labels, label)
}

// labelsOf gives the names of the labels of a card. A label with no name, or that the board no longer lists, is left out.
func labelsOf(one card, names map[string]string) []string {
	found := make([]string, 0, len(one.IDLabels))

	for _, id := range one.IDLabels {
		if name := names[id]; name != "" {
			found = append(found, name)
		}
	}

	return found
}

// labelNames maps the id of each label of the board to its name.
func (s *Store) labelNames(ctx context.Context) (map[string]string, error) {
	var labels []label
	if err := read(ctx, s.api, "/boards/"+s.board+"/labels", url.Values{paramFields: {"name"}, "limit": {strconv.Itoa(labelCap)}}, &labels); err != nil {
		return nil, err
	}

	if len(labels) >= labelCap {
		return nil, store.Refuse("store: the board has %d labels or more, the list may be cut off; refusing", labelCap)
	}

	names := make(map[string]string, len(labels))
	for _, one := range labels {
		names[one.ID] = one.Name
	}

	return names, nil
}

// lookup holds what one list needs besides the cards: the id of the closed list, the user names of the members, the account of the token and the creator of each card.
type lookup struct {
	closed   string
	labels   map[string]string
	members  map[string]string
	me       string
	creators map[string]string
}

func (s *Store) lookups(ctx context.Context) (lookup, error) {
	closed, err := s.closedListID(ctx)
	if err != nil {
		return lookup{}, err
	}

	members, err := s.memberNames(ctx)
	if err != nil {
		return lookup{}, err
	}

	labels, err := s.labelNames(ctx)
	if err != nil {
		return lookup{}, err
	}

	got := lookup{closed: closed, members: members, labels: labels}
	err = s.authors(ctx, &got)

	return got, err
}

// Author says how the creator of the card stands to the account of the token. A card that no createCard action of the board names has no known creator.
func (s *Store) Author(ctx context.Context, id string) (model.Association, error) {
	link, err := shortLink(id)
	if err != nil {
		return "", err
	}

	var found lookup
	if err = s.authors(ctx, &found); err != nil {
		return "", err
	}

	return associationOf(found.creators[link], found.me), nil
}

// authors fills the account of the token and the creator of each card.
func (s *Store) authors(ctx context.Context, into *lookup) error {
	me, err := s.self(ctx)
	if err != nil {
		return err
	}

	creators, err := s.creators(ctx)
	if err != nil {
		return err
	}

	into.me, into.creators = me, creators

	return nil
}

// item makes the row of a card: severity, hold and assignees from the card, and the association from the creator of the card.
func (l lookup) item(one card, title string) model.Item {
	labels := labelsOf(one, l.labels)

	return model.Item{
		ID: IDPrefix + one.ShortLink, Severity: severityOf(labels), Hold: slices.Contains(labels, holdLabel), Assignee: l.names(one.IDMembers),
		HeldBy: l.names(l.others(one.IDMembers)), Title: title, Labels: labels, Association: associationOf(l.creators[one.ShortLink], l.me),
	}
}

// others returns the members that are not the account of the token.
func (l lookup) others(ids []string) []string {
	return slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return id == l.me })
}

// names joins the user names of the members. A member that the board does not list keeps its id.
func (l lookup) names(ids []string) string {
	names := make([]string, len(ids))

	for index, id := range ids {
		names[index] = l.members[id]
		if names[index] == "" {
			names[index] = id
		}
	}

	return strings.Join(names, ",")
}

// associationOf says how the creator of a card stands to the account of the token. The same account is the owner, another account is a member, and no known creator is none.
func associationOf(creator, me string) model.Association {
	switch creator {
	case "":
		return model.AssociationNone
	case me:
		return model.AssociationOwner
	}

	return model.AssociationMember
}

// member is a member of the board.
type member struct {
	ID       string `json:"id"`
	Username string `json:"username"`
}

func (s *Store) memberNames(ctx context.Context) (map[string]string, error) {
	var members []member
	if err := read(ctx, s.api, "/boards/"+s.board+"/members", nil, &members); err != nil {
		return nil, err
	}

	names := make(map[string]string, len(members))
	for _, one := range members {
		names[one.ID] = one.Username
	}

	return names, nil
}

// self returns the id of the account that the token belongs to.
func (s *Store) self(ctx context.Context) (string, error) {
	var me member
	if err := read(ctx, s.api, "/members/me", url.Values{paramFields: {"id"}}, &me); err != nil {
		return "", err
	}

	if me.ID == "" {
		return "", store.Refuse("store: Trello gave no id for the account of the token; refusing")
	}

	return me.ID, nil
}

// action is the part of an action of Trello that the store reads.
type action struct {
	ID        string `json:"id"`
	Date      string `json:"date"`
	CreatorID string `json:"idMemberCreator"`
	Data      struct {
		Text string `json:"text"`
		Card struct {
			ShortLink string `json:"shortLink"`
		} `json:"card"`
	} `json:"data"`
}

// creators maps the short link of each card to the id of the member that created it, from the createCard actions of the board.
// A card that no such action names, for example a card that moved in from another board, has no entry.
func (s *Store) creators(ctx context.Context) (map[string]string, error) {
	made := map[string]string{}

	for page := range maxPages {
		actions, err := s.createdPage(ctx, page)
		if err != nil {
			return nil, err
		}

		for _, one := range actions {
			if _, seen := made[one.Data.Card.ShortLink]; !seen {
				made[one.Data.Card.ShortLink] = one.CreatorID
			}
		}

		if len(actions) < actionPage {
			return made, nil
		}
	}

	return nil, store.Refuse("store: the board has more than %d pages of createCard actions; refusing", maxPages)
}

// createdPage reads one page of the createCard actions of the board.
func (s *Store) createdPage(ctx context.Context, page int) ([]action, error) {
	var actions []action

	query := url.Values{"filter": {"createCard"}, "limit": {strconv.Itoa(actionPage)}, "page": {strconv.Itoa(page)}}
	err := read(ctx, s.api, "/boards/"+s.board+"/actions", query, &actions)

	return actions, err
}
