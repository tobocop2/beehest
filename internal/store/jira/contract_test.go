package jira_test

import (
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/store/jira"
)

// TestContract_AgainstALiveJiraCloudSite runs the adapter against a real site. It is off unless BEEHEST_JIRA_CONTRACT is 1.
// Set BEEHEST_JIRA_SITE, BEEHEST_JIRA_PROJECT, BEEHEST_JIRA_EMAIL and BEEHEST_JIRA_TOKEN, and BEEHEST_JIRA_CLOSED for the closing transition.
// The test files one issue in the project and closes it.
func TestContract_AgainstALiveJiraCloudSite(t *testing.T) {
	t.Parallel()

	if os.Getenv("BEEHEST_JIRA_CONTRACT") != "1" {
		t.Skip("set BEEHEST_JIRA_CONTRACT=1 and the BEEHEST_JIRA_* variables to run against a live site")
	}

	set := jira.Settings{
		Site: os.Getenv("BEEHEST_JIRA_SITE"), Project: os.Getenv("BEEHEST_JIRA_PROJECT"), Email: os.Getenv("BEEHEST_JIRA_EMAIL"),
		ClosedTransition: os.Getenv("BEEHEST_JIRA_CLOSED"), IssueType: "Task",
	}

	live, err := jira.New(set, os.Getenv("BEEHEST_JIRA_TOKEN"))
	require.NoError(t, err)

	key := "contract:" + strconv.FormatInt(time.Now().UnixNano(), 10)

	id, created, err := live.Create(t.Context(), key, store.NewItem{Title: "beehest contract test", Body: "Filed by the contract test. Safe to close."})
	require.NoError(t, err)
	assert.True(t, created)

	_, err = live.Item(t.Context(), id)
	require.NoError(t, err)
	require.NoError(t, live.Comment(t.Context(), id, key, "contract comment"))

	comments, err := live.Comments(t.Context(), id)
	require.NoError(t, err)
	assert.Len(t, comments, 1)

	_, err = live.ItemList(t.Context(), "")
	require.NoError(t, err)
	require.NoError(t, live.SetStatus(t.Context(), id, store.StatusClosed))
}
