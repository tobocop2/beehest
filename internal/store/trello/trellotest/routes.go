package trellotest

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

const (
	notFound = "The requested resource was not found."
	// The keys and values of the answers that the routes repeat.
	keyName     = "name"
	keyUsername = "username"
	keyType     = "type"
	commentCard = "commentCard"
	createCard  = "createCard"
)

// Endless makes the two routes of actions answer a full page for every page number, as a service that never ends a list would.
func (f *Fake) Endless() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.endless = true
}

func (f *Fake) find(shortLink string) *Card {
	for _, one := range f.cards {
		if one.ShortLink == shortLink {
			return one
		}
	}

	return nil
}

// pick keeps the keys that the fields parameter names, and every key when it is empty.
func pick(all map[string]any, fields string) map[string]any {
	if fields == "" {
		return all
	}

	kept := map[string]any{}

	for name := range strings.SplitSeq(fields, ",") {
		if value, found := all[name]; found {
			kept[name] = value
		}
	}

	return kept
}

func (f *Fake) cardJSON(card *Card, fields string) map[string]any {
	labels := make([]string, len(card.Labels))
	for index, name := range card.Labels {
		labels[index] = labelID(name)
	}

	members := card.Members
	if members == nil {
		members = []string{}
	}

	all := map[string]any{"shortLink": card.ShortLink, keyName: card.Name, "desc": card.Desc, "idList": card.List, "idMembers": members, "idLabels": labels}
	if card.Untitled {
		delete(all, keyName)
	}

	return pick(all, fields)
}

func (f *Fake) getCard(r *http.Request) (int, any) {
	card := f.find(r.PathValue("id"))
	if card == nil {
		return http.StatusNotFound, notFound
	}

	return http.StatusOK, f.cardJSON(card, r.URL.Query().Get("fields"))
}

func (f *Fake) putCard(r *http.Request) (int, any) {
	card := f.find(r.PathValue("id"))
	if card == nil {
		return http.StatusNotFound, notFound
	}

	target := r.URL.Query().Get("idList")
	if f.name(target) == "" {
		return http.StatusBadRequest, "invalid value for idList"
	}

	card.List = target

	return http.StatusOK, f.cardJSON(card, "")
}

func (f *Fake) boardCards(*http.Request) (int, any) {
	rows := make([]map[string]any, len(f.cards))
	for index, card := range f.cards {
		rows[index] = f.cardJSON(card, "")
	}

	return http.StatusOK, rows
}

func (f *Fake) boardLists(r *http.Request) (int, any) {
	fields := r.URL.Query().Get("fields")
	if fields != "" {
		fields += ",id" // the service always gives the id
	}

	rows := make([]map[string]any, len(f.lists))
	for index, one := range f.lists {
		rows[index] = pick(map[string]any{"id": one.id, keyName: one.name}, fields)
	}

	return http.StatusOK, rows
}

func labelID(name string) string { return "lbl-" + name }

// boardLabels lists each label name that a card carries, once, in the order of first use.
func (f *Fake) boardLabels(r *http.Request) (int, any) {
	fields := r.URL.Query().Get("fields")
	if fields != "" {
		fields += ",id" // the service always gives the id
	}

	rows := []map[string]any{}
	seen := map[string]bool{}

	for _, card := range f.cards {
		for _, name := range card.Labels {
			if !seen[name] {
				seen[name] = true
				rows = append(rows, pick(map[string]any{"id": labelID(name), keyName: name}, fields))
			}
		}
	}

	return http.StatusOK, rows
}

func (*Fake) boardMembers(*http.Request) (int, any) {
	return http.StatusOK, []map[string]any{{"id": Me, keyUsername: "me-user"}, {"id": Other, keyUsername: "other-user"}}
}

func (*Fake) member(r *http.Request) (int, any) {
	if r.PathValue("id") != "me" {
		return http.StatusNotFound, notFound
	}

	return http.StatusOK, pick(map[string]any{"id": Me, keyUsername: "me-user"}, r.URL.Query().Get("fields"))
}

// window cuts the page of a list of rows. An endless fake repeats the first rows for every page.
func window[T any](f *Fake, rows []T, page, size int) []T {
	if f.endless {
		return slices.Repeat(rows[:min(1, len(rows))], size)
	}

	from := min(page*size, len(rows))

	return rows[from:min(from+size, len(rows))]
}

// number reads a whole number from the query. ok is false when the value is not one.
func number(query url.Values, name string) (value int, ok bool) {
	value, err := strconv.Atoi(query.Get(name))

	return value, err == nil
}

func (f *Fake) boardActions(r *http.Request) (int, any) {
	query := r.URL.Query()
	if query.Get("filter") != createCard {
		return http.StatusBadRequest, "invalid value for filter"
	}

	size, sized := number(query, "limit")
	page, paged := number(query, "page")

	if !sized || !paged {
		return http.StatusBadRequest, "invalid value for limit or page"
	}

	return http.StatusOK, window(f, f.createActions(), page, size)
}

// createActions makes the createCard action of each card that has a creator.
func (f *Fake) createActions() []map[string]any {
	rows := []map[string]any{}

	for _, card := range f.cards {
		if card.Creator != "" {
			rows = append(rows, map[string]any{
				"id": "c-" + card.ShortLink, keyType: createCard, "idMemberCreator": card.Creator, "date": "2026-01-01T00:00:00.000Z",
				"data": map[string]any{"card": map[string]any{"shortLink": card.ShortLink}},
			})
		}
	}

	return rows
}

func (f *Fake) cardActions(r *http.Request) (int, any) {
	query := r.URL.Query()
	if query.Get("filter") != commentCard || f.find(r.PathValue("id")) == nil {
		return http.StatusNotFound, notFound
	}

	rows := []map[string]any{}

	// The API does not state an order, so the fake serves the newest comment first.
	for _, one := range slices.Backward(f.comments[r.PathValue("id")]) {
		rows = append(rows, map[string]any{"id": one.ID, keyType: commentCard, "idMemberCreator": one.Creator, "date": one.Date, "data": map[string]any{"text": one.Text}})
	}

	page, paged := number(query, "page")
	if !paged {
		return http.StatusBadRequest, "invalid value for page"
	}

	return http.StatusOK, window(f, rows, page, f.page)
}

func (f *Fake) postComment(r *http.Request) (int, any) {
	if f.find(r.PathValue("id")) == nil {
		return http.StatusNotFound, notFound
	}

	text := r.URL.Query().Get("text")
	if text == "" {
		return http.StatusBadRequest, "invalid value for text"
	}

	f.addComment(r.PathValue("id"), Comment{Text: text})

	return http.StatusOK, map[string]any{"id": "posted", keyType: commentCard}
}
