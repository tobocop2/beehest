package jiratest

import (
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Issue is one issue of the fake site.
type Issue struct {
	Key         string
	Summary     string
	Description string
	Type        string
	Creator     string
	Assignee    string
	Parent      string
	Labels      []string
	Done        bool
	Comments    []Comment

	// lagging is set on an issue that a call filed while Server.Lag was set: a search shows it only when it reconciles the id.
	lagging bool
}

// idOffset is the number that the fake adds to the number of an issue key to make the numeric id of the issue.
const idOffset = 10000

// idOf returns the numeric id of the issue with the key, which a search reconciles by.
func idOf(key string) int64 {
	return idOffset + int64(number(key[strings.LastIndex(key, "-")+1:]))
}

// Comment is one comment of an issue.
type Comment struct {
	Body   string
	Author string
}

// Add stores the issue. A missing type is Task.
func (s *Server) Add(issue Issue) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.put(issue)
}

// put stores the issue with the defaults. The caller holds the lock.
func (s *Server) put(issue Issue) {
	if issue.Type == "" {
		issue.Type = "Task"
	}

	s.issues[issue.Key] = &issue
}

// Issue returns a copy of the issue with the key, and whether the fake holds it.
func (s *Server) Issue(key string) (Issue, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	found, held := s.issues[key]
	if !held {
		return Issue{}, false
	}

	return *found, true
}

// Count returns how many issues the fake holds.
func (s *Server) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return len(s.issues)
}

// The wire shapes that the fake answers with. They are the fake's own, so a fault in the adapter's types cannot hide here.
type userOut struct {
	AccountID string `json:"accountId"`
}

type parentOut struct {
	Key string `json:"key"`
}

type categoryOut struct {
	Key string `json:"key"`
}

type statusOut struct {
	Name     string      `json:"name"`
	Category categoryOut `json:"statusCategory"`
}

type typeOut struct {
	Name string `json:"name"`
}

type fieldsOut struct {
	Summary     string     `json:"summary"`
	Description string     `json:"description"`
	Labels      []string   `json:"labels"`
	Creator     *userOut   `json:"creator,omitempty"`
	Assignee    *userOut   `json:"assignee,omitempty"`
	Parent      *parentOut `json:"parent,omitempty"`
	Status      statusOut  `json:"status"`
	IssueType   typeOut    `json:"issuetype"`
}

type issueOut struct {
	ID     string    `json:"id"`
	Key    string    `json:"key"`
	Fields fieldsOut `json:"fields"`
}

func user(id string) *userOut {
	if id == "" {
		return nil
	}

	return &userOut{AccountID: id}
}

func (i *Issue) out() issueOut {
	fields := fieldsOut{
		Summary: i.Summary, Description: i.Description, Labels: append([]string{}, i.Labels...), Creator: user(i.Creator), Assignee: user(i.Assignee),
		Status: statusOut{Name: "To Do", Category: categoryOut{Key: "new"}}, IssueType: typeOut{Name: i.Type},
	}
	if i.Done {
		fields.Status = statusOut{Name: "Closed", Category: categoryOut{Key: "done"}}
	}

	if i.Parent != "" {
		fields.Parent = &parentOut{Key: i.Parent}
	}

	return issueOut{ID: strconv.FormatInt(idOf(i.Key), 10), Key: i.Key, Fields: fields}
}

// onIssue makes the handler of a route on one issue: it finds the issue of the path, and answers 404 for an issue that the fake does not hold.
func (s *Server) onIssue(handler func(http.ResponseWriter, *http.Request, *Issue)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		found := s.issues[r.PathValue("key")]
		if found == nil {
			refuse(w, http.StatusNotFound, "Issue does not exist or you do not have permission to see it.")

			return
		}

		handler(w, r, found)
	}
}

// read decodes the JSON body of a call. The document check runs before a handler, so a body that fails here is a fault of the fake, and the call gets 400.
func read(w http.ResponseWriter, r *http.Request, into any) bool {
	if err := json.NewDecoder(r.Body).Decode(into); err != nil {
		refuse(w, http.StatusBadRequest, "the body is not JSON: "+err.Error())

		return false
	}

	return true
}

// decoded reads the JSON body of a call into a T and runs the handler on it. The document check runs before a handler, so a body that cannot be read here is a fault of the fake.
func decoded[T any](w http.ResponseWriter, r *http.Request, handler func(T)) {
	var body T

	if read(w, r, &body) {
		handler(body)
	}
}

func (s *Server) myself(w http.ResponseWriter, _ *http.Request) {
	Reply(w, http.StatusOK, userOut{AccountID: Caller})
}

func (s *Server) getIssue(w http.ResponseWriter, _ *http.Request, found *Issue) {
	Reply(w, http.StatusOK, found.out())
}

// labelsIn is the body of a label update: a list of changes, each an add or a remove.
type labelsIn struct {
	Update struct {
		Labels []struct {
			Add    string `json:"add"`
			Remove string `json:"remove"`
		} `json:"labels"`
	} `json:"update"`
}

func (s *Server) putIssue(w http.ResponseWriter, r *http.Request, found *Issue) {
	decoded(w, r, func(body labelsIn) {
		for _, change := range body.Update.Labels {
			if change.Add != "" {
				found.Labels = append(found.Labels, change.Add)
			}

			found.Labels = without(found.Labels, change.Remove)
		}

		noContent(w)
	})
}

// without returns the labels with no label of the name. An empty name removes none.
func without(labels []string, name string) []string {
	kept := []string{}

	for _, label := range labels {
		if label != name || name == "" {
			kept = append(kept, label)
		}
	}

	return kept
}

// issueIn is the body that files an issue.
type issueIn struct {
	Fields struct {
		Project     parentOut `json:"project"`
		Summary     string    `json:"summary"`
		Description string    `json:"description"`
		IssueType   typeOut   `json:"issuetype"`
		Labels      []string  `json:"labels"`
		Parent      parentOut `json:"parent"`
		Assignee    userOut   `json:"assignee"`
	} `json:"fields"`
}

// createdOut is the answer to the filing of an issue.
type createdOut struct {
	ID  string `json:"id"`
	Key string `json:"key"`
}

func (s *Server) postIssue(w http.ResponseWriter, r *http.Request) {
	decoded(w, r, func(body issueIn) {
		key := s.Project + "-" + strconv.Itoa(len(s.issues)+1)
		s.put(Issue{
			Key: key, Summary: body.Fields.Summary, Description: body.Fields.Description, Type: body.Fields.IssueType.Name, Creator: Caller,
			Assignee: body.Fields.Assignee.AccountID, Parent: body.Fields.Parent.Key, Labels: body.Fields.Labels, lagging: s.Lag,
		})
		Reply(w, http.StatusCreated, createdOut{ID: strconv.FormatInt(idOf(key), 10), Key: key})
	})
}

type commentOut struct {
	ID     string  `json:"id"`
	Body   string  `json:"body"`
	Author userOut `json:"author"`
}

type commentsOut struct {
	StartAt    int          `json:"startAt"`
	MaxResults int          `json:"maxResults"`
	Total      int          `json:"total"`
	Comments   []commentOut `json:"comments"`
}

// page returns the window of a list that the call asks for, capped by the page size of the fake.
func (s *Server) page(r *http.Request, total int) (start, end int) {
	start = number(r.URL.Query().Get("startAt"))
	size := number(r.URL.Query().Get("maxResults"))

	if size == 0 || (s.PageSize > 0 && size > s.PageSize) {
		size = s.PageSize
	}

	return min(start, total), min(start+size, total)
}

func (s *Server) getComments(w http.ResponseWriter, r *http.Request, found *Issue) {
	start, end := s.page(r, len(found.Comments))
	out := commentsOut{StartAt: start, MaxResults: end - start, Total: len(found.Comments), Comments: []commentOut{}}

	for i, one := range found.Comments[start:end] {
		out.Comments = append(out.Comments, commentOut{ID: strconv.Itoa(start + i + 1), Body: one.Body, Author: userOut{AccountID: one.Author}})
	}

	Reply(w, http.StatusOK, out)
}

type commentIn struct {
	Body string `json:"body"`
}

func (s *Server) postComment(w http.ResponseWriter, r *http.Request, found *Issue) {
	decoded(w, r, func(body commentIn) {
		found.Comments = append(found.Comments, Comment{Body: body.Body, Author: Caller})
		Reply(w, http.StatusCreated, commentOut{ID: strconv.Itoa(len(found.Comments)), Body: body.Body, Author: userOut{AccountID: Caller}})
	})
}

type transitionOut struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type transitionsOut struct {
	Transitions []transitionOut `json:"transitions"`
}

// closeID and reopenID are the ids of the closing and the reopening transition. The ids of the extra transitions follow from extraBase.
const (
	closeID   = "31"
	reopenID  = "41"
	extraBase = 50
)

// offered lists the transitions that the issue offers: reopening for a done issue, and closing and the extra ones for an open issue.
func (s *Server) offered(found *Issue) []transitionOut {
	if found.Done {
		return []transitionOut{{ID: reopenID, Name: s.Reopen}}
	}

	list := []transitionOut{{ID: closeID, Name: s.Close}}
	for i, name := range s.Also {
		list = append(list, transitionOut{ID: strconv.Itoa(extraBase + i), Name: name})
	}

	return list
}

func (s *Server) getTransitions(w http.ResponseWriter, _ *http.Request, found *Issue) {
	Reply(w, http.StatusOK, transitionsOut{Transitions: s.offered(found)})
}

type transitionIn struct {
	Transition struct {
		ID string `json:"id"`
	} `json:"transition"`
}

func (s *Server) postTransition(w http.ResponseWriter, r *http.Request, found *Issue) {
	decoded(w, r, func(body transitionIn) {
		switch body.Transition.ID {
		case closeID:
			found.Done = true
		case reopenID:
			found.Done = false
		}

		noContent(w)
	})
}

type searchIn struct {
	JQL        string  `json:"jql"`
	MaxResults int     `json:"maxResults"`
	Token      string  `json:"nextPageToken"`
	Reconcile  []int64 `json:"reconcileIssues"`
}

type searchOut struct {
	Issues []issueOut `json:"issues"`
	Next   string     `json:"nextPageToken,omitempty"`
}

var (
	labelClause = regexp.MustCompile(`labels = "((?:[^"\\]|\\.)*)"`)
	textClause  = regexp.MustCompile(`description ~ "\\"((?:[^"\\]|\\.)*)\\""`)
)

// matches evaluates the clauses that the adapter writes and no others: the open list, a label, and the marker of a key.
func (s *Server) matches(jql string, found *Issue) bool {
	if strings.Contains(jql, "statusCategory != Done") && found.Done {
		return false
	}

	if strings.Contains(jql, "issuetype != Epic") && found.Type == "Epic" {
		return false
	}

	if label := labelClause.FindStringSubmatch(jql); label != nil && !slices.Contains(found.Labels, unquote(label[1])) {
		return false
	}

	if text := textClause.FindStringSubmatch(jql); text != nil && !strings.Contains(found.Description, unquote(text[1])) {
		return false
	}

	return true
}

// unquote undoes the escapes of a JQL text.
func unquote(text string) string {
	return strings.NewReplacer(`\"`, `"`, `\\`, `\`).Replace(text)
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	decoded(w, r, func(body searchIn) {
		s.jqls = append(s.jqls, body.JQL)

		Reply(w, http.StatusOK, s.paged(s.matching(body.JQL, body.Reconcile), body))
	})
}

// paged returns the page of the rows that the token and the size of the call ask for, capped by the page size of the fake.
func (s *Server) paged(rows []issueOut, body searchIn) searchOut {
	start := number(strings.TrimPrefix(body.Token, "page-"))
	size := body.MaxResults

	if s.PageSize > 0 && size > s.PageSize {
		size = s.PageSize
	}

	end := min(start+size, len(rows))
	out := searchOut{Issues: append([]issueOut{}, rows[min(start, len(rows)):end]...)}

	if end < len(rows) {
		out.Next = "page-" + strconv.Itoa(end)
	}

	return out
}

// matching returns the issues that the query selects, in key order. An issue that lags is left out unless the call reconciles its id.
func (s *Server) matching(jql string, reconcile []int64) []issueOut {
	var rows []issueOut

	for _, key := range s.sortedKeys() {
		if s.issues[key].lagging && !slices.Contains(reconcile, idOf(key)) {
			continue
		}

		if s.matches(jql, s.issues[key]) {
			rows = append(rows, s.issues[key].out())
		}
	}

	return rows
}

// number reads a whole number. Text that is no number is 0, as a call with no paging value starts at the first row.
func number(text string) int {
	value, err := strconv.Atoi(text)
	if err != nil {
		return 0
	}

	return value
}

// noContent answers 204. The document lists a media type for the empty answer, so the answer names one.
func noContent(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNoContent)
}
