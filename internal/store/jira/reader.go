package jira

import (
	"context"
	"net/url"
	"slices"
	"strconv"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store"
)

var (
	_ store.Tracker = (*Store)(nil)
	_ store.Reader  = (*Store)(nil)
)

const (
	// pageSize is how many rows one call asks for.
	pageSize = 100
	// maxPages is how many pages of one list the adapter reads. A list of more pages is refused, not cut.
	maxPages = 50
)

// listFields are the fields that the list reads from each row.
var listFields = []string{"summary", "labels", "assignee", "parent", "creator"}

// ItemFields declares the fields that Item returns.
func (*Store) ItemFields() []string { return model.ItemFields() }

// Item returns the key, title, description and severity of an issue. An issue that cannot be read is a refusal.
func (s *Store) Item(ctx context.Context, id string) (map[string]string, error) {
	if err := s.checkKey(id); err != nil {
		return nil, err
	}

	got, err := fetch[issue](ctx, s, request{method: "GET", path: "/issue/" + id, query: url.Values{"fields": {"summary,description,labels"}}})
	if err != nil {
		return nil, err
	}

	title, err := store.ReadableTitle(got.Fields.Summary)
	if err != nil {
		return nil, err
	}

	return map[string]string{"id": id, "title": title, "body": model.Deref(got.Fields.Description), "severity": string(severityOf(got.Fields.Labels))}, nil
}

// severityOf gives the first label that names a severity, or P? when none does.
func severityOf(labels []string) model.Severity {
	for _, label := range labels {
		if parsed, err := model.ParseSeverity(label); err == nil {
			return parsed
		}
	}

	return model.SeverityUnknown
}

// ItemList lists the open issues of the project that are not epics, and with a label only those that carry it: the query filters them.
// The author of an issue is the creator. An issue that the account of the token created is the owner's, and any other is foreign.
func (s *Store) ItemList(ctx context.Context, label string) ([]model.Item, error) {
	jql, err := listJQL(s.set, label)
	if err != nil {
		return nil, err
	}

	caller, err := s.caller(ctx)
	if err != nil {
		return nil, err
	}

	rows, err := s.search(ctx, jql, listFields)
	if err != nil {
		return nil, err
	}

	items := make([]model.Item, len(rows))
	for i, row := range rows {
		if items[i], err = s.listed(row, caller); err != nil {
			return nil, err
		}
	}

	return items, nil
}

// listed turns a row of the list into an item. A row with a key of another shape, or with no title, is refused.
func (s *Store) listed(row issue, caller string) (model.Item, error) {
	if err := s.checkKey(row.Key); err != nil {
		return model.Item{}, err
	}

	title, err := store.ReadableTitle(row.Fields.Summary)
	if err != nil {
		return model.Item{}, err
	}

	item := model.Item{
		ID: row.Key, Severity: severityOf(row.Fields.Labels), Hold: slices.Contains(row.Fields.Labels, holdLabel),
		Title: title, Labels: row.Fields.Labels, Association: association(row.Fields.Creator, caller),
	}
	if row.Fields.Parent != nil {
		item.Parent = row.Fields.Parent.Key
	}

	if row.Fields.Assignee != nil {
		item.Assignee = row.Fields.Assignee.ID
	}

	return item, nil
}

// search reads every page of a query. A token that repeats, and more pages than the cap, are refusals: the list may be cut, and a cut list is no answer.
func (s *Store) search(ctx context.Context, jql string, fields []string) ([]issue, error) {
	var rows []issue

	token := ""

	for range maxPages {
		page, err := fetch[searchPage](ctx, s, request{method: "POST", path: "/search/jql", body: searchBody{JQL: jql, Fields: fields, MaxResults: pageSize, NextToken: token}})
		if err != nil {
			return nil, err
		}

		rows = append(rows, page.Issues...)

		switch page.NextToken {
		case "":
			return rows, nil
		case token:
			return nil, store.Refuse("jira: the search answered the page token %q twice; refusing", token)
		}

		token = page.NextToken
	}

	return nil, store.Refuse("jira: the search has more than %d pages; refusing", maxPages)
}

// caller returns the account id of the token. It reads it once and keeps it. A failed read, or an answer with no id, is a refusal: the adapter never guesses the owner.
func (s *Store) caller(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.account != "" {
		return s.account, nil
	}

	me, err := fetch[account](ctx, s, request{method: "GET", path: "/myself"})
	if err != nil {
		return "", err
	}

	if me.ID == "" {
		return "", store.Refuse("jira: the answer of GET %s/myself has no account id; refusing", apiRoot)
	}

	s.account = me.ID

	return s.account, nil
}

// Comments returns every comment of the issue, oldest first, with no marker line. A comment is the owner's when the account of the token wrote it.
func (s *Store) Comments(ctx context.Context, id string) ([]model.ItemComment, error) {
	caller, err := s.caller(ctx)
	if err != nil {
		return nil, err
	}

	rows, err := s.commentRows(ctx, id)
	if err != nil {
		return nil, err
	}

	comments := make([]model.ItemComment, len(rows))
	for i, row := range rows {
		comments[i] = model.ItemComment{Text: store.Visible(row.Body), Association: association(row.Author, caller)}
	}

	return comments, nil
}

// commentRows reads every page of the comments, oldest first. The next page starts after the rows that the server returned, because it may cap a page below the size that was asked for.
// An empty page ends the list. More pages than the cap are a refusal.
func (s *Store) commentRows(ctx context.Context, id string) ([]commentRow, error) {
	if err := s.checkKey(id); err != nil {
		return nil, err
	}

	var rows []commentRow

	for range maxPages {
		query := url.Values{"startAt": {strconv.Itoa(len(rows))}, "maxResults": {strconv.Itoa(pageSize)}, "orderBy": {"created"}}

		page, err := fetch[commentPage](ctx, s, request{method: "GET", path: "/issue/" + id + "/comment", query: query})
		if err != nil {
			return nil, err
		}

		rows = append(rows, page.Comments...)
		if len(page.Comments) == 0 || len(rows) >= page.Total {
			return rows, nil
		}
	}

	return nil, store.Refuse("jira: the comments of %s have more than %d pages; refusing", id, maxPages)
}

// Parent returns the key of the parent of the issue, or an empty text for an issue with no parent. The field parent holds the epic of an issue and the parent of a sub-task alike.
// An issue that does not exist is a refusal.
func (s *Store) Parent(ctx context.Context, id string) (string, error) {
	if err := s.checkKey(id); err != nil {
		return "", err
	}

	got, err := fetch[issue](ctx, s, request{method: "GET", path: "/issue/" + id, query: url.Values{"fields": {"parent"}}})
	if err != nil || got.Fields.Parent == nil {
		return "", err
	}

	return got.Fields.Parent.Key, nil
}
