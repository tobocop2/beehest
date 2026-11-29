package jira_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store/jira"
)

// block builds a jira block from the keys that a test sets over a full one.
func block(change map[string]string) *model.Block {
	keys := map[string]string{
		jira.BlockSite: "https://acme.atlassian.net", jira.BlockProject: "PROJ", jira.BlockEmail: "ci@acme.example", jira.BlockClosed: "Done",
	}

	var entries []model.BlockEntry

	for key, value := range change {
		keys[key] = value
	}

	for key, value := range keys {
		if value != "<absent>" {
			entries = append(entries, model.TextEntry(key, value))
		}
	}

	return model.NewBlock("p.star:1", entries)
}

func TestParseBlock_ReadsAFullBlockAndDefaultsTheIssueType(t *testing.T) {
	t.Parallel()

	got, err := jira.ParseBlock(block(nil))

	require.NoError(t, err)
	assert.Equal(t, jira.Settings{Site: "https://acme.atlassian.net", Project: "PROJ", Email: "ci@acme.example", ClosedTransition: "Done", IssueType: "Task"}, got)

	got, err = jira.ParseBlock(block(map[string]string{
		jira.BlockReopen: "Reopen", jira.BlockJQL: " component = api ", jira.BlockIssueType: "Bug",
	}))

	require.NoError(t, err)
	assert.Equal(t, "Reopen", got.ReopenTransition)
	assert.Equal(t, "component = api", got.JQL)
	assert.Equal(t, "Bug", got.IssueType)
}

func TestParseBlock_RefusesAKeyThatIsNotValid(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		change map[string]string
		want   string
	}{
		"a site with http":         {map[string]string{jira.BlockSite: "http://acme.atlassian.net"}, "Write an https address"},
		"a site with a path":       {map[string]string{jira.BlockSite: "https://acme.atlassian.net/jira"}, "Write an https address"},
		"a site with a login":      {map[string]string{jira.BlockSite: "https://someone@acme.atlassian.net"}, "Write an https address"},
		"a site with no host":      {map[string]string{jira.BlockSite: "https://"}, "Write an https address"},
		"a site that is blank":     {map[string]string{jira.BlockSite: "<absent>"}, "Write an https address"},
		"a project in lower case":  {map[string]string{jira.BlockProject: "proj"}, "capital letters"},
		"an email without an at":   {map[string]string{jira.BlockEmail: "ci"}, "email address"},
		"a blank closed":           {map[string]string{jira.BlockClosed: "  "}, "`closed_transition` is blank"},
		"a blank reopen":           {map[string]string{jira.BlockReopen: " "}, "`reopen_transition` is blank"},
		"a filter that orders":     {map[string]string{jira.BlockJQL: "component = api order  by key"}, "holds an ORDER BY clause"},
		"a blank issue type":       {map[string]string{jira.BlockIssueType: " "}, "`issue_type` is blank"},
		"a missing closed setting": {map[string]string{jira.BlockClosed: "<absent>"}, "`closed_transition` is blank"},
	} {
		_, err := jira.ParseBlock(block(test.change))

		require.ErrorContains(t, err, test.want, name)
	}
}

func TestParseBlock_RefusesNoBlock(t *testing.T) {
	t.Parallel()

	_, err := jira.ParseBlock(nil)

	require.Error(t, err)
}

func TestBlock_DeclaresTheKeysOfTheBlock(t *testing.T) {
	t.Parallel()

	got := jira.Block()

	assert.Equal(t, jira.BlockName, got.Name)
	assert.Len(t, got.Args, 7)
}
