package jira

import "github.com/tobocop2/beehest/internal/model"

// The shapes of the answers and the bodies of the REST API that the adapter uses. An answer is decoded once, here, into these types.

// issue is one issue of an answer. A field that the call did not ask for is empty.
type issue struct {
	Key    string      `json:"key"`
	Fields issueFields `json:"fields"`
}

type issueFields struct {
	Summary     *string     `json:"summary"`
	Description *string     `json:"description"`
	Labels      []string    `json:"labels"`
	Assignee    *account    `json:"assignee"`
	Creator     *account    `json:"creator"`
	Parent      *keyRef     `json:"parent"`
	Status      *issueState `json:"status"`
}

type issueState struct {
	Category struct {
		Key string `json:"key"`
	} `json:"statusCategory"`
}

// account is a user of Jira, known by the account id.
type account struct {
	ID string `json:"accountId"`
}

type keyRef struct {
	Key string `json:"key"`
}

type nameRef struct {
	Name string `json:"name"`
}

// searchBody is the body of a search. The token of the next page is empty for the first page.
type searchBody struct {
	JQL        string   `json:"jql"`
	Fields     []string `json:"fields"`
	MaxResults int      `json:"maxResults"`
	NextToken  string   `json:"nextPageToken,omitempty"`
	// Reconcile holds the ids of issues that the search must show whatever the state of the index.
	Reconcile []int64 `json:"reconcileIssues,omitempty"`
}

// createdIssue is the answer to the filing of an issue: the id, which the search reconciles by, and the key.
type createdIssue struct {
	ID  int64  `json:"id,string"`
	Key string `json:"key"`
}

type searchPage struct {
	Issues    []issue `json:"issues"`
	NextToken string  `json:"nextPageToken"`
}

type commentPage struct {
	Comments []commentRow `json:"comments"`
	Total    int          `json:"total"`
}

type commentRow struct {
	Body   string   `json:"body"`
	Author *account `json:"author"`
}

type commentBody struct {
	Body string `json:"body"`
}

type transitionList struct {
	Transitions []transition `json:"transitions"`
}

type transition struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type transitionBody struct {
	Transition struct {
		ID string `json:"id"`
	} `json:"transition"`
}

// labelUpdate adds or removes one label.
type labelUpdate struct {
	Update struct {
		Labels []labelChange `json:"labels"`
	} `json:"update"`
}

type labelChange struct {
	Add    string `json:"add,omitempty"`
	Remove string `json:"remove,omitempty"`
}

// newIssue is the body that files an issue.
type newIssue struct {
	Fields newFields `json:"fields"`
}

type newFields struct {
	Project     keyRef   `json:"project"`
	Summary     string   `json:"summary"`
	Description string   `json:"description"`
	IssueType   nameRef  `json:"issuetype"`
	Labels      []string `json:"labels,omitempty"`
	Parent      *keyRef  `json:"parent,omitempty"`
	Assignee    *account `json:"assignee,omitempty"`
}

// association says how the author stands to the account of the token. An unknown author is no association, which counts as foreign.
func association(author *account, caller string) model.Association {
	switch {
	case author == nil || author.ID == "":
		return ""
	case author.ID == caller:
		return model.AssociationOwner
	}

	return model.AssociationNone
}
