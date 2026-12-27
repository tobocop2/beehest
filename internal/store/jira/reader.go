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
	_ store.Tracker      = (*Store)(nil)
	_ store.Reader       = (*Store)(nil)
	_ store.ParentReader = (*Store)(nil)
)

const (
	// pageSize is how many rows one call asks for.
	pageSize = 100
	// maxPages is how many pages of one list the adapter reads. A list of more pages is refused, not cut.
	maxPages = 50
)

// listFields returns the fields that the list reads from each row.
func listFields() []string {
	return []string{"summary", "labels", "assignee", "parent", "creator"}
}

// fieldsOf is the query that asks for the given fields of an issue, as a comma list.
func fieldsOf(list string) url.Values { return url.Values{"fields": {list}} }

// ItemFields declares the fields that Item returns.
func (*Store) ItemFields() []string { return model.ItemFields() }

// Item returns the key, title, description and severity of an issue. An issue that cannot be read is a refusal.
func (s *Store) Item(ctx context.Context, id string) (map[string]string, error) {
	if err := s.checkKey(id); err != nil {
		return nil, err
	}

	got, err := fetch[issue](ctx, s, get("/issue/"+id, fieldsOf("summary,description,labels")))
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

	rows, err := s.search(ctx, jql, listFields(), nil)
	if err != nil {
		return nil, err
	}

	return s.listAll(rows, caller)
}

// listAll turns the rows of the list into items.
func (s *Store) listAll(rows []issue, caller string) ([]model.Item, error) {
	items := make([]model.Item, len(rows))

	for i, row := range rows {
		var err error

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

	parent, assignee := relations(row.Fields)

	return model.Item{
		ID: row.Key, Severity: severityOf(row.Fields.Labels), Hold: slices.Contains(row.Fields.Labels, holdLabel), Parent: parent, Assignee: assignee,
		HeldBy: otherThan(assignee, caller), Title: title, Labels: row.Fields.Labels, Association: association(row.Fields.Creator, caller),
	}, nil
}

// otherThan returns the account id, or empty when it is the account of the caller.
func otherThan(id, caller string) string {
	if id == caller {
		return ""
	}

	return id
}

// relations returns the key of the parent and the account id of the assignee, each empty when the row has none.
func relations(fields issueFields) (string, string) {
	var parent, assignee string

	if fields.Parent != nil {
		parent = fields.Parent.Key
	}

	if fields.Assignee != nil {
		assignee = fields.Assignee.ID
	}

	return parent, assignee
}

// search reads every page of a query. A token that repeats, and more pages than the cap, are refusals: the list may be cut, and a cut list is no answer.
// The reconcile ids go with every page, as the API requires, and the search shows those issues whatever the state of the index.
func (s *Store) search(ctx context.Context, jql string, fields []string, reconcile []int64) ([]issue, error) {
	var rows []issue

	token := ""

	for range maxPages {
		page, err := s.nextPage(ctx, searchBody{JQL: jql, Fields: fields, MaxResults: pageSize, NextToken: token, Reconcile: reconcile})
		if err != nil {
			return nil, err
		}

		rows = append(rows, page.Issues...)
		if page.NextToken == "" {
			return rows, nil
		}

		token = page.NextToken
	}

	return nil, store.Refuse("jira: the search has more than %d pages; refusing", maxPages)
}

// nextPage reads the page of a query that follows the token. A page that answers the token it was asked for is a refusal.
func (s *Store) nextPage(ctx context.Context, body searchBody) (*searchPage, error) {
	page, err := fetch[searchPage](ctx, s, post("/search/jql", body))
	if err != nil {
		return nil, err
	}

	if page.NextToken != "" && page.NextToken == body.NextToken {
		return nil, store.Refuse("jira: the search answered the page token %q twice; refusing", body.NextToken)
	}

	return page, nil
}

// caller returns the account id of the token. It reads it once and keeps it. A failed read, or an answer with no id, is a refusal: the adapter never guesses the owner.
func (s *Store) caller(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.account != "" {
		return s.account, nil
	}

	me, err := fetch[account](ctx, s, get("/myself", nil))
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
		comments[i] = store.CommentOf(row.Body, association(row.Author, caller), false)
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
		page, err := s.commentPage(ctx, id, len(rows))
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

// commentPage reads the page of the comments of the issue that starts after the given number of rows.
func (s *Store) commentPage(ctx context.Context, id string, start int) (*commentPage, error) {
	query := url.Values{"startAt": {strconv.Itoa(start)}, "maxResults": {strconv.Itoa(pageSize)}, "orderBy": {"created"}}

	return fetch[commentPage](ctx, s, get("/issue/"+id+"/comment", query))
}

// Author says how the creator of the issue stands to the account of the token. An issue with no creator has no association, which counts as foreign.
func (s *Store) Author(ctx context.Context, id string) (model.Association, error) {
	if err := s.checkKey(id); err != nil {
		return "", err
	}

	caller, err := s.caller(ctx)
	if err != nil {
		return "", err
	}

	got, err := fetch[issue](ctx, s, get("/issue/"+id, fieldsOf("creator")))
	if err != nil {
		return "", err
	}

	return association(got.Fields.Creator, caller), nil
}

// Parent returns the key of the parent of the issue, or an empty text for an issue with no parent. The field parent holds the epic of an issue and the parent of a sub-task alike.
// An issue that does not exist is a refusal.
func (s *Store) Parent(ctx context.Context, id string) (string, error) {
	if err := s.checkKey(id); err != nil {
		return "", err
	}

	got, err := fetch[issue](ctx, s, get("/issue/"+id, fieldsOf("parent")))
	if err != nil || got.Fields.Parent == nil {
		return "", err
	}

	return got.Fields.Parent.Key, nil
}
