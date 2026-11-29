// Package trellotest is a fake of the Trello REST API for the tests of the Trello store, and a check of that fake against the published description of the API.
// This is the only file of the package, with the check in spec.go, that imports net/http. A switch of the transport changes this file and the client of the store.
package trellotest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store"
)

const (
	// Key and Token are the credentials that the fake accepts.
	Key   = "key-0123456789abcdef"
	Token = "token-0123456789abcdef0123456789abcdef"
	// Me is the id of the account of the token, and Other is the id of another member of the board.
	Me    = "m-me"
	Other = "m-other"
	// Board is the id of the board that the fake serves.
	Board = "b1"
	// Closed is the name of the list that a closed card moves to. Todo is the list of the open cards.
	Closed = "Done"
	Todo   = "Todo"
	// basePath is the path that the base URL of the fake ends in.
	basePath = "/1"
	// defaultPage is the number of comment actions of one page, as the API serves.
	defaultPage = 50
	// secondsInMinute keeps the dates of the comments that the fake makes inside one minute.
	secondsInMinute = 60
)

// Card is a card of the fake board. Creator is the id of the member that created it, or empty when no createCard action names it.
type Card struct {
	ShortLink string
	Name      string
	Desc      string
	List      string
	Members   []string
	Labels    []string
	Creator   string
	// Untitled leaves the name out of the answer, as a card with no readable title would.
	Untitled bool
}

// Comment is a comment on a card.
type Comment struct {
	ID      string
	Date    string
	Creator string
	Text    string
}

// Request is one request that the fake received.
type Request struct {
	Method string
	// Path is the path below the base URL of the API.
	Path  string
	Query url.Values
	// URL is the whole URL of the request, as a log would hold it.
	URL string
	// Authorization is the header of the request.
	Authorization string
}

// Fake is a Trello server over one board. Its zero state has the lists Todo and Done and no card.
type Fake struct {
	Server *httptest.Server

	mu         sync.Mutex
	lists      []list
	cards      []*Card
	comments   map[string][]Comment
	requests   []Request
	failWith   int
	failMethod string
	failPrefix string
	page       int
	sequence   int
	endless    bool
}

type list struct{ id, name string }

// New starts a fake with the lists Todo and Done. The test stops it.
func New(t *testing.T) *Fake {
	t.Helper()

	fake := &Fake{lists: []list{{"l-todo", Todo}, {"l-done", Closed}}, comments: map[string][]Comment{}, page: defaultPage}
	fake.Server = httptest.NewServer(fake.routes())
	t.Cleanup(fake.Server.Close)

	return fake
}

// Block returns the trello block of a project that uses the fake: the board, the closed list and the files "key" and "token", which Load reads.
func Block() *model.Block {
	return model.NewBlock("test", []model.BlockEntry{
		model.TextEntry("board", Board), model.TextEntry("closed_list", Closed), model.TextEntry("key_file", "key"), model.TextEntry("token_file", "token"),
	})
}

// Load reads the credential files of Block: the file "key" holds Key and the file "token" holds Token.
func Load(file string) (string, error) {
	switch file {
	case "key":
		return Key, nil
	case "token":
		return Token, nil
	}

	return "", fmt.Errorf("no credential file %q", file)
}

// BaseURL is the base URL of the API of the fake.
func (f *Fake) BaseURL() string { return f.Server.URL + basePath }

// Doer is the client that sends to the fake.
func (f *Fake) Doer() *http.Client { return f.Server.Client() }

// Fail makes every route answer with the status, or answer normally again for 0.
func (f *Fake) Fail(status int) { f.FailRoute("", "", status) }

// FailRoute makes the requests with the method (any method when empty) and a path that starts with the prefix answer with the status. A status of 0 ends it.
func (f *Fake) FailRoute(method, prefix string, status int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.failWith, f.failMethod, f.failPrefix = status, method, basePath+prefix
}

// PageSize sets the number of comment actions of one page.
func (f *Fake) PageSize(size int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.page = size
}

// AddList adds an open list with the name and returns its id.
func (f *Fake) AddList(name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.sequence++
	id := "l-" + strconv.Itoa(f.sequence)
	f.lists = append(f.lists, list{id, name})

	return id
}

// AddCard adds a card. An empty List puts it in Todo.
func (f *Fake) AddCard(card Card) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if card.List == "" {
		card.List = "l-todo"
	}

	f.cards = append(f.cards, &card)
}

// AddComment adds a comment to a card. An empty Creator is the account of the token.
func (f *Fake) AddComment(shortLink string, comment Comment) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.addComment(shortLink, comment)
}

func (f *Fake) addComment(shortLink string, comment Comment) {
	f.sequence++

	if comment.ID == "" {
		comment.ID = fmt.Sprintf("a-%06d", f.sequence)
	}

	if comment.Date == "" {
		comment.Date = fmt.Sprintf("2026-01-01T00:00:%02d.000Z", f.sequence%secondsInMinute)
	}

	if comment.Creator == "" {
		comment.Creator = Me
	}

	f.comments[shortLink] = append(f.comments[shortLink], comment)
}

// Requests returns the requests that the fake received, oldest first.
func (f *Fake) Requests() []Request {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.requests)
}

// Moves counts the PUT requests that moved a card.
func (f *Fake) Moves() int {
	count := 0

	for _, one := range f.Requests() {
		if one.Method == http.MethodPut {
			count++
		}
	}

	return count
}

// Probe reads back what a writer did, for storetest.CheckCommentAndClose.
type Probe struct{ Fake *Fake }

// Status is closed when the card is in the closed list and open otherwise.
func (p Probe) Status(id string) store.Status {
	p.Fake.mu.Lock()
	defer p.Fake.mu.Unlock()

	for _, one := range p.Fake.cards {
		if "tr-"+one.ShortLink == id && p.Fake.name(one.List) == Closed {
			return store.StatusClosed
		}
	}

	return store.StatusOpen
}

// Comments counts the comments of the card.
func (p Probe) Comments(id string) int {
	p.Fake.mu.Lock()
	defer p.Fake.mu.Unlock()

	return len(p.Fake.comments[strings.TrimPrefix(id, "tr-")])
}

func (f *Fake) name(listID string) string {
	for _, one := range f.lists {
		if one.id == listID {
			return one.name
		}
	}

	return ""
}

func (f *Fake) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+basePath+"/cards/{id}", f.serve(f.getCard))
	mux.HandleFunc("PUT "+basePath+"/cards/{id}", f.serve(f.putCard))
	mux.HandleFunc("GET "+basePath+"/cards/{id}/actions", f.serve(f.cardActions))
	mux.HandleFunc("POST "+basePath+"/cards/{id}/actions/comments", f.serve(f.postComment))
	mux.HandleFunc("GET "+basePath+"/boards/{id}/cards", f.serve(f.boardCards))
	mux.HandleFunc("GET "+basePath+"/boards/{id}/lists", f.serve(f.boardLists))
	mux.HandleFunc("GET "+basePath+"/boards/{id}/members", f.serve(f.boardMembers))
	mux.HandleFunc("GET "+basePath+"/boards/{id}/labels", f.serve(f.boardLabels))
	mux.HandleFunc("GET "+basePath+"/boards/{id}/actions", f.serve(f.boardActions))
	mux.HandleFunc("GET "+basePath+"/members/{id}", f.serve(f.member))

	return mux
}

// handler answers one request with a status and a JSON value.
type handler func(r *http.Request) (int, any)

// serve records the request, checks the header, and writes the answer of the handler.
func (f *Fake) serve(next handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()

		f.requests = append(f.requests, Request{Method: r.Method, Path: strings.TrimPrefix(r.URL.Path, basePath), Query: r.URL.Query(), URL: r.URL.String(), Authorization: r.Header.Get("Authorization")})

		status, body := f.answer(r, next)

		text, isText := body.(string)
		if !isText {
			encoded, err := json.Marshal(body)
			if err != nil {
				status, encoded = http.StatusInternalServerError, []byte(err.Error())
			}

			text = string(encoded)
		}

		http.Error(w, text, status)
	}
}

func (f *Fake) answer(r *http.Request, next handler) (int, any) {
	if f.failWith != 0 && strings.HasPrefix(r.URL.Path, f.failPrefix) && (f.failMethod == "" || f.failMethod == r.Method) {
		return f.failWith, "failed"
	}

	if r.Header.Get("Authorization") != fmt.Sprintf(`OAuth oauth_consumer_key=%q, oauth_token=%q`, Key, Token) {
		return http.StatusUnauthorized, "invalid key"
	}

	return next(r)
}
