// Package jira implements store.Tracker, store.Reader and store.Writer over the REST API (version 2) of Jira Cloud.
package jira

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store"
)

// Tracker is the name the Jira tracker is chosen by.
const Tracker model.TrackerName = "jira"

// BlockName is the name of the Jira block. The other constants are its keys.
const (
	BlockName        = "jira"
	BlockSite        = "site"
	BlockProject     = "project"
	BlockEmail       = "email"
	BlockClosed      = "closed_transition"
	BlockReopen      = "reopen_transition"
	BlockJQL         = "jql"
	BlockIssueType   = "issue_type"
	defaultIssueType = "Task"
)

const (
	// apiRoot is the path that every call starts with: the REST API version 2 has plain text bodies, which version 3 replaces with a document tree.
	apiRoot     = "/rest/api/2"
	callTimeout = 30 * time.Second
	holdLabel   = "hold"
)

// projectShape is the shape of a Jira project key.
var projectShape = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

// jqlOrder finds an ORDER BY clause, which a filter cannot carry because the adapter joins it with AND and sets its own order.
var jqlOrder = regexp.MustCompile(`(?i)\border\s+by\b`)

// Block returns the schema of the Jira block. The site, the project, the email and the name of the closing transition are required.
func Block() config.Block {
	return config.Block{Name: BlockName, Args: []config.Arg{
		{Key: BlockSite}, {Key: BlockProject}, {Key: BlockEmail}, {Key: BlockClosed},
		{Key: BlockReopen, Optional: true}, {Key: BlockJQL, Optional: true}, {Key: BlockIssueType, Optional: true},
	}}
}

// Settings is the Jira block of a project, read once at the edge.
type Settings struct {
	Site             string
	Project          string
	Email            string
	ClosedTransition string
	ReopenTransition string
	JQL              string
	IssueType        string
}

// ParseBlock reads and checks the Jira block of a project. It makes no call to Jira.
func ParseBlock(block *model.Block) (Settings, error) {
	set := Settings{IssueType: defaultIssueType}

	for _, step := range []func(*model.Block, *Settings) error{parseSite, parseProject, parseEmail, parseClosed, parseReopen, parseJQL, parseIssueType} {
		if err := step(block, &set); err != nil {
			return Settings{}, err
		}
	}

	return set, nil
}

func parseSite(block *model.Block, set *Settings) error {
	site, _ := block.Text(BlockSite)

	address, err := url.Parse(site)
	if err != nil || address.Scheme != "https" || address.Host == "" || address.Path != "" || address.RawQuery != "" || address.Fragment != "" || address.User != nil {
		return store.Refuse("jira: `%s` is %q. Write an https address with a host and nothing after it, such as https://acme.atlassian.net", BlockSite, site)
	}

	set.Site = site

	return nil
}

func parseProject(block *model.Block, set *Settings) error {
	project, _ := block.Text(BlockProject)
	if !projectShape.MatchString(project) {
		return store.Refuse("jira: `%s` is %q. Write the project key in capital letters, such as PROJ", BlockProject, project)
	}

	set.Project = project

	return nil
}

func parseEmail(block *model.Block, set *Settings) error {
	email, _ := block.Text(BlockEmail)
	if !strings.Contains(email, "@") {
		return store.Refuse("jira: `%s` is %q. Write the email address of the account that owns the token", BlockEmail, email)
	}

	set.Email = email

	return nil
}

func parseClosed(block *model.Block, set *Settings) error {
	closed, _ := block.Text(BlockClosed)
	if strings.TrimSpace(closed) == "" {
		return store.Refuse("jira: `%s` is blank. Write the name of the transition that closes an issue, such as \"Done\"", BlockClosed)
	}

	set.ClosedTransition = closed

	return nil
}

func parseReopen(block *model.Block, set *Settings) error {
	reopen, given := block.Text(BlockReopen)
	if given && strings.TrimSpace(reopen) == "" {
		return store.Refuse("jira: `%s` is blank. Write the name of the transition that reopens an issue, or remove the key", BlockReopen)
	}

	set.ReopenTransition = reopen

	return nil
}

func parseJQL(block *model.Block, set *Settings) error {
	filter, _ := block.Text(BlockJQL)
	if jqlOrder.MatchString(filter) {
		return store.Refuse("jira: `%s` holds an ORDER BY clause. Remove it: the adapter joins the filter with AND and sets the order itself", BlockJQL)
	}

	set.JQL = strings.TrimSpace(filter)

	return nil
}

func parseIssueType(block *model.Block, set *Settings) error {
	issueType, given := block.Text(BlockIssueType)
	if !given {
		return nil
	}

	if strings.TrimSpace(issueType) == "" {
		return store.Refuse("jira: `%s` is blank. Write the issue type that Create files, or remove the key", BlockIssueType)
	}

	set.IssueType = issueType

	return nil
}

// Store is the issues of one Jira project, read and written through the REST API. It implements store.Tracker, store.Reader and store.Writer.
type Store struct {
	set    Settings
	token  string
	client *http.Client
	key    *regexp.Regexp

	mu      sync.Mutex
	account string
}

// New returns the store of the project. The token is the API token of the account in Settings.Email. It makes no call.
// The client follows no redirect, so the token never goes to another address.
func New(set Settings, token string) (*Store, error) {
	if err := checkSettings(set, token); err != nil {
		return nil, err
	}

	client := &http.Client{
		Timeout:       callTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	return &Store{set: set, token: token, client: client, key: regexp.MustCompile("^" + regexp.QuoteMeta(set.Project) + "-[1-9][0-9]*$")}, nil
}

// checkSettings refuses a blank site, email or token, a site with no host and a project that is not a key.
func checkSettings(set Settings, token string) error {
	for _, field := range []struct{ name, value string }{{BlockSite, set.Site}, {BlockEmail, set.Email}, {"token", token}} {
		if strings.TrimSpace(field.value) == "" {
			return store.Refuse("jira: the %s is blank", field.name)
		}
	}

	if address, err := url.Parse(set.Site); err != nil || address.Host == "" {
		return store.Refuse("jira: the site %q is not an address with a host", set.Site)
	}

	if !projectShape.MatchString(set.Project) {
		return store.Refuse("jira: the project key %q is not a key such as PROJ", set.Project)
	}

	return nil
}

// checkKey refuses an id that is not a key of the project. The refusal comes before a call, so an id never changes the address of a call.
func (s *Store) checkKey(id string) error {
	if !s.key.MatchString(id) {
		return store.Refuse("jira: %q is not an issue of the project %s; refusing", id, s.set.Project)
	}

	return nil
}
