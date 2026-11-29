package gitlab

import (
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// The list flags and view fields of the callers are the gh dialect. The tables below are the closed set that this adapter translates. Any other flag or field is refused by name.
const (
	flagHead   = "--head"
	flagBase   = "--base"
	flagState  = "--state"
	flagSearch = "--search"
	flagAuthor = "--author"
	flagJSON   = "--json"
	searchTail = " in:title,body"
)

// The state words of GitLab, and the name of the author field, that more than one place uses.
const (
	stateOpened = "opened"
	stateClosed = "closed"
	stateAll    = "all"
	stateMerged = "merged"
	fieldAuthor = "author"
	fieldState  = "state"
	queryState  = fieldState
	queryScope  = "scope"
)

// user is an account in an answer of GitLab.
type user struct {
	ID       int    `json:"id"`
	Username string `json:"username"`
}

// pipelineRef is the head pipeline of a merge request.
type pipelineRef struct {
	ID int `json:"id"`
}

// mergeRequest is a merge request in an answer of GitLab. The same shape serves a list row and a single read.
type mergeRequest struct {
	IID          int          `json:"iid"`
	Title        string       `json:"title"`
	Description  string       `json:"description"`
	State        string       `json:"state"`
	Draft        *bool        `json:"draft"`
	SHA          string       `json:"sha"`
	SourceBranch string       `json:"source_branch"`
	TargetBranch string       `json:"target_branch"`
	MergedAt     *string      `json:"merged_at"`
	ClosedAt     *string      `json:"closed_at"`
	UpdatedAt    string       `json:"updated_at"`
	Author       user         `json:"author"`
	Assignees    []user       `json:"assignees"`
	Reviewers    []user       `json:"reviewers"`
	Labels       []string     `json:"labels"`
	HasConflicts bool         `json:"has_conflicts"`
	MergeStatus  string       `json:"detailed_merge_status"`
	ChangesCount string       `json:"changes_count"`
	HeadPipeline *pipelineRef `json:"head_pipeline"`
}

// login, labelView, fileView, commitView, commentView and reviewView are the parts of the gh dialect that pullView writes.
type login struct {
	Login string `json:"login"`
}

type labelView struct {
	Name string `json:"name"`
}

type fileView struct {
	Path string `json:"path"`
}

type commitView struct {
	Oid             string      `json:"oid"`
	MessageHeadline string      `json:"messageHeadline"`
	MessageBody     string      `json:"messageBody"`
	CommittedDate   string      `json:"committedDate"`
	Authors         []authorRef `json:"authors"`
}

type authorRef struct {
	Email string `json:"email"`
	Login string `json:"login"`
}

type commentView struct {
	Author    login   `json:"author"`
	Body      string  `json:"body"`
	CreatedAt *string `json:"createdAt"`
}

type reviewView struct {
	Author      login             `json:"author"`
	State       model.ReviewState `json:"state"`
	SubmittedAt *string           `json:"submittedAt"`
}

// pullView is a merge request written with the names and shapes of model.PullRequest. A field that is nil or not asked for is null, so a reader never takes it for false or empty.
type pullView struct {
	Number         int           `json:"number"`
	Title          string        `json:"title"`
	Body           string        `json:"body"`
	State          *string       `json:"state"`
	Mergeable      *string       `json:"mergeable"`
	IsDraft        *bool         `json:"isDraft"`
	Base           *string       `json:"baseRefName"`
	Head           *string       `json:"headRefName"`
	Oid            *string       `json:"headRefOid"`
	MergedAt       *string       `json:"mergedAt"`
	ClosedAt       *string       `json:"closedAt"`
	UpdatedAt      string        `json:"updatedAt"`
	Author         login         `json:"author"`
	Association    string        `json:"authorAssociation"`
	Assignees      []login       `json:"assignees"`
	Labels         []labelView   `json:"labels"`
	Files          []fileView    `json:"files"`
	Commits        []commitView  `json:"commits"`
	Comments       []commentView `json:"comments"`
	Reviews        []reviewView  `json:"reviews"`
	ReviewRequests []login       `json:"reviewRequests"`
}

func nonEmpty(text string) *string {
	if text == "" {
		return nil
	}

	return &text
}

func logins(users []user) []login {
	if users == nil {
		return nil
	}

	out := make([]login, len(users))
	for i, one := range users {
		out[i] = login{Login: one.Username}
	}

	return out
}

func labelViews(names []string) []labelView {
	if names == nil {
		return nil
	}

	out := make([]labelView, len(names))
	for i, name := range names {
		out[i] = labelView{Name: name}
	}

	return out
}

// stateOf writes the state of a merge request as the callers read it. A state that GitLab has not named is nil. A locked merge request is being merged, so it is open.
func stateOf(state string) *string {
	words := map[string]string{stateOpened: "OPEN", "locked": "OPEN", stateMerged: "MERGED", stateClosed: "CLOSED"}
	word, known := words[state]

	if !known {
		return nil
	}

	return &word
}

// mergeableOf is CONFLICTING for a merge request with conflicts and UNKNOWN while GitLab still checks. Any other state is MERGEABLE: a block by a rule is not a conflict.
func mergeableOf(m mergeRequest) *string {
	word := "MERGEABLE"

	switch {
	case m.HasConflicts:
		word = "CONFLICTING"
	case slices.Contains([]string{"", "checking", "unchecked", "preparing"}, m.MergeStatus):
		word = "UNKNOWN"
	}

	return &word
}

// view writes the fields that the merge request itself holds.
func (m mergeRequest) view() pullView {
	return pullView{
		Number: m.IID, Title: m.Title, Body: m.Description, State: stateOf(m.State), Mergeable: mergeableOf(m), IsDraft: m.Draft,
		Base: nonEmpty(m.TargetBranch), Head: nonEmpty(m.SourceBranch), Oid: nonEmpty(m.SHA), MergedAt: m.MergedAt, ClosedAt: m.ClosedAt,
		UpdatedAt: m.UpdatedAt, Author: login{Login: m.Author.Username}, Assignees: logins(m.Assignees), Labels: labelViews(m.Labels), ReviewRequests: logins(m.Reviewers),
	}
}

// pullRequest converts a view to model.PullRequest. The element types of that struct are not exported, so the conversion goes through JSON, and the two shapes agree by their tags.
func (v pullView) pullRequest() (model.PullRequest, error) {
	var out model.PullRequest

	err := convert(v, &out)

	return out, err
}

// convert writes the first value as JSON and reads it into the second. The error carries both steps, so no caller needs a branch for each.
func convert(from, into any) error {
	text, encodeErr := json.Marshal(from)

	return errors.Join(encodeErr, json.Unmarshal(text, into))
}

// fieldKind says where a field comes from: the merge request itself, or a call of its own.
type fieldKind int

const (
	kindNone fieldKind = iota
	kindInline
	kindReviews
	kindComments
	kindCommits
	kindFiles
)

func kindOf(field string) fieldKind {
	switch field {
	case "number", "title", "body", fieldState, "mergeable", "isDraft", "baseRefName", "headRefName", "headRefOid", "mergedAt", "closedAt", "updatedAt", fieldAuthor, "assignees", "labels", "reviewRequests":
		return kindInline
	case "reviews":
		return kindReviews
	case "comments":
		return kindComments
	case "commits":
		return kindCommits
	case "files":
		return kindFiles
	}

	return kindNone
}

// kindsOf returns the kinds of the fields. A field that GitLab cannot give is refused by name.
func kindsOf(fields []string) ([]fieldKind, error) {
	var kinds []fieldKind

	for _, field := range fields {
		kind := kindOf(field)
		if kind == kindNone {
			return nil, forge.Refuse("GitLab cannot give the pull request field %q.", field)
		}

		if !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}

	return kinds, nil
}

// listParams are the query and the fields of a pull request list.
type listParams struct {
	query  url.Values
	fields []string
}

// states maps the --state words of the callers to the state words of GitLab.
func states() map[string]string {
	return map[string]string{"open": stateOpened, "merged": stateMerged, stateClosed: stateClosed, stateAll: stateAll}
}

// translateList turns the flags of a list into the query of GitLab. A flag outside the closed set, a flag with no value, a state that GitLab lacks and a call with no --json are refused.
func translateList(args []string) (listParams, error) {
	params := listParams{query: url.Values{queryState: {stateOpened}}}

	for i := 0; i < len(args); i += 2 {
		if i+1 == len(args) {
			return listParams{}, forge.Refuse("The list flag %s has no value.", args[i])
		}

		if err := params.set(args[i], args[i+1]); err != nil {
			return listParams{}, err
		}
	}

	if params.fields == nil {
		return listParams{}, forge.Refuse("The pull request list must name the fields with --json.")
	}

	return params, checkListFields(params.fields)
}

// queryName is the name that GitLab gives to the filter of a list flag, or empty for a flag that is no filter.
func queryName(flag string) string {
	switch flag {
	case flagHead:
		return "source_branch"
	case flagBase:
		return "target_branch"
	case flagAuthor:
		return "author_username"
	}

	return ""
}

// set applies one flag with its value.
func (p *listParams) set(flag, value string) error {
	switch flag {
	case flagSearch:
		p.query.Set("search", strings.TrimSuffix(value, searchTail))
		p.query.Set("in", "title,description")
	case flagJSON:
		p.fields = strings.Split(value, ",")
	case flagState:
		return p.setState(value)
	default:
		name := queryName(flag)
		if name == "" {
			return forge.Refuse("GitLab cannot read the list flag %q.", flag)
		}

		p.query.Set(name, value)
	}

	return nil
}

func (p *listParams) setState(value string) error {
	word, known := states()[value]
	if !known {
		return forge.Refuse("GitLab cannot list pull requests in the state %q.", value)
	}

	p.query.Set(queryState, word)

	return nil
}

// checkListFields refuses a field that needs a call for each pull request, or that GitLab cannot give.
func checkListFields(fields []string) error {
	kinds, err := kindsOf(fields)
	if err != nil {
		return err
	}

	for _, kind := range kinds {
		if kind != kindInline {
			return forge.Refuse("A pull request list cannot hold the fields reviews, comments, commits or files: each needs one call for each pull request.")
		}
	}

	return nil
}
