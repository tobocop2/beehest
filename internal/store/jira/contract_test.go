package jira_test

import (
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/store/jira"
)

// contract is the run that both the fake site and a live site must pass: it files one issue, files the same step key again and expects the same issue, reads it, comments, lists and closes it.
func contract(t *testing.T, set jira.Settings, token string) {
	t.Helper()

	site, err := jira.New(set, token)
	require.NoError(t, err)

	key := "contract:" + strconv.FormatInt(time.Now().UnixNano(), 10)

	id, created, err := site.Create(t.Context(), key, store.NewItem{Title: "beehest contract test", Body: "Filed by the contract test. Safe to close."})
	require.NoError(t, err)
	assert.True(t, created)

	again, created, err := site.Create(t.Context(), key, store.NewItem{Title: "beehest contract test", Body: "Filed by the contract test. Safe to close."})
	require.NoError(t, err)
	assert.False(t, created, "a second Create of the same step key files no second issue")
	assert.Equal(t, id, again)

	_, err = site.Item(t.Context(), id)
	require.NoError(t, err)
	require.NoError(t, site.Comment(t.Context(), id, key, "contract comment"))

	comments, err := site.Comments(t.Context(), id)
	require.NoError(t, err)
	assert.Len(t, comments, 1)

	_, err = site.ItemList(t.Context(), "")
	require.NoError(t, err)
	require.NoError(t, site.SetStatus(t.Context(), id, store.StatusClosed))
}

func TestContract_PassesOnTheFakeSite(t *testing.T) {
	t.Parallel()

	fake, _ := open(t)

	contract(t, settingsFor(fake.URL), "tok-0123456789abcdef")
}

// TestContract_AgainstALiveJiraCloudSite runs the same steps against a real site. It is off unless BEEHEST_JIRA_CONTRACT is 1.
// Set BEEHEST_JIRA_SITE, BEEHEST_JIRA_PROJECT, BEEHEST_JIRA_EMAIL and BEEHEST_JIRA_TOKEN, and BEEHEST_JIRA_CLOSED for the closing transition.
// The test files one issue in the project and closes it.
func TestContract_AgainstALiveJiraCloudSite(t *testing.T) {
	t.Parallel()

	env := config.ProcessEnv()
	if env["BEEHEST_JIRA_CONTRACT"] != "1" {
		t.Skip("set BEEHEST_JIRA_CONTRACT=1 and the BEEHEST_JIRA_* variables to run against a live site")
	}

	contract(t, jira.Settings{
		Site: env["BEEHEST_JIRA_SITE"], Project: env["BEEHEST_JIRA_PROJECT"], Email: env["BEEHEST_JIRA_EMAIL"],
		ClosedTransition: env["BEEHEST_JIRA_CLOSED"], IssueType: "Task",
	}, env["BEEHEST_JIRA_TOKEN"])
}
