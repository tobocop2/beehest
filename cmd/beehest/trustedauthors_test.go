package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/forge/forgejo"
	forgegithub "github.com/tobocop2/beehest/internal/forge/github"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store/beads/beadstest"
	storegithub "github.com/tobocop2/beehest/internal/store/github"
)

// ghAnswers makes a stand-in for gh that prints the answer to every call, and returns a PATH that finds it first.
func ghAnswers(t *testing.T, answer string) string {
	t.Helper()

	bin := t.TempDir()
	text := filepath.Join(bin, "answer.json")
	require.NoError(t, os.WriteFile(text, []byte(answer), 0o600))
	require.NoError(t, exectest.Write(filepath.Join(bin, "gh"), "#!/bin/sh\ncat "+text+"\n"))

	return bin + ":" + testPath
}

// githubProject is a project of the GitHub tracker and the GitHub forge that lists the accounts.
func githubProject(list model.TrustedAuthors) model.Project {
	return model.Project{Name: "p", Repo: "o/r", Tracker: storegithub.Tracker, Forge: forgegithub.Name, TrustedAuthors: list}
}

func TestTrustedAuthors_TheBuildGivesTheListToTheIssueReadAndThePullRequestReadOfGitHub(t *testing.T) {
	t.Setenv("PATH", ghAnswers(t, `{"data":{"repository":{"issueOrPullRequest":{"author":{"login":"ana","databaseId":7},"authorAssociation":"MEMBER"}}}}`))

	table := newAdapters(beadstest.NewBd(t), nil, nil)

	for name, test := range map[string]struct {
		list    model.TrustedAuthors
		foreign bool
	}{
		"no list":               {foreign: true},
		"the account is listed": {list: model.TrustedAuthors{"ana": 7}},
		"others are listed":     {list: model.TrustedAuthors{"ben": 8}, foreign: true},
		"another number":        {list: model.TrustedAuthors{"ana": 8}, foreign: true},
	} {
		project := githubProject(test.list)
		reads := pulls{
			projects: map[string]config.Project{"p": {Project: project}}, claims: claimsOf(storegithub.Tracker), forge: table.forge, issues: table.issueReads,
		}

		issue, err := reads.IssueAuthor(t.Context(), "p", "12")
		require.NoError(t, err, name)
		assert.Equal(t, test.foreign, issue.Foreign(), "the issue: %s", name)
		assert.Equal(t, 12, issue.Number, name)

		pull, err := reads.PullAuthor(t.Context(), "p", "12", 40)
		require.NoError(t, err, name)
		assert.Equal(t, test.foreign, pull.Foreign(), "the pull request: %s", name)
		assert.Equal(t, 40, pull.Number, name)
	}
}

func TestTrustedAuthors_TheBuildGivesTheListToTheGitHubTracker(t *testing.T) {
	t.Setenv("PATH", ghAnswers(t, `[{"data":{"repository":{"list":{"totalCount":1,"pageInfo":{"hasNextPage":false},"nodes":[{"number":5,"title":"t","labels":{"nodes":[]},"assignees":{"nodes":[]},"author":{"login":"ana","databaseId":7},"authorAssociation":"MEMBER"}]}}}}]`))

	table := newAdapters(beadstest.NewBd(t), nil, nil)

	for _, list := range []model.TrustedAuthors{nil, {"ana": 7}} {
		tracker, err := table.tracker(t.Context(), githubProject(list))
		require.NoError(t, err)

		items, err := tracker.ItemList(t.Context(), "")
		require.NoError(t, err)
		require.Len(t, items, 1)
		assert.Equal(t, list == nil, items[0].Foreign())
	}
}

// The forge of the table uses the default transport, so the test makes it trust the server through SSL_CERT_FILE, and cannot run in parallel.
func TestTrustedAuthors_TheBuildGivesTheListToTheForgejoForge(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/repos/o/n/issues/12" {
			http.NotFound(w, r)

			return
		}

		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write([]byte(`{"user":{"login":"ana","id":7}}`)); err != nil {
			return
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("SSL_CERT_FILE", certificateFile(t, server))
	t.Setenv("SSL_CERT_DIR", t.TempDir())

	table := newAdapters(beadstest.NewBd(t), nil, nil)
	table.writers.byProject = map[string]writerRole{"p": {token: "secret"}}

	for _, list := range []model.TrustedAuthors{nil, {"ana": 7}} {
		project := forgejoProject(forgejo.Name, server.URL)
		project.TrustedAuthors = list

		built, err := table.forge(project)
		require.NoError(t, err)

		reads, ok := built.(forge.AssociationReads)
		require.True(t, ok)

		author, err := reads.Association(t.Context(), 12)
		require.NoError(t, err)
		assert.Equal(t, list == nil, author.Foreign())
	}
}

func TestReadPull_TheFactsCarryTheAccountAndTheMarkOfTheAuthor(t *testing.T) {
	t.Parallel()

	f := &oneAuthorForge{author: model.Authored{Association: model.AssociationMember, Account: model.Account{Login: "ana", ID: 7}, Listed: true}}
	reads := pulls{projects: map[string]config.Project{"p": {}}, forge: func(model.Project) (forge.Forge, error) { return f, nil }}

	facts, err := reads.ReadPull(t.Context(), "p", "7", true)
	require.NoError(t, err)

	want := f.author
	want.Number = 31
	assert.Equal(t, want, facts.Authored())
	assert.False(t, facts.Authored().Foreign())
}

// oneAuthorForge is a turningForge whose one pull request, 31, has the author.
type oneAuthorForge struct {
	turningForge

	author model.Authored
}

func (f *oneAuthorForge) PRList(context.Context, int, ...string) ([]model.PullRequest, error) {
	return []model.PullRequest{{Number: 31}}, nil
}

func (f *oneAuthorForge) Association(context.Context, int) (model.Authored, error) {
	return f.author, nil
}
