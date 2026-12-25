package jira_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/store/jira/jiratest"
)

func TestItemList_NamesTheOtherAccountThatHoldsAnIssue(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Add(jiratest.Issue{Key: "PROJ-1", Summary: "free"})
	fake.Add(jiratest.Issue{Key: "PROJ-2", Summary: "other", Assignee: "acct-9"})
	fake.Add(jiratest.Issue{Key: "PROJ-3", Summary: "own", Assignee: jiratest.Caller})

	items, err := built.ItemList(t.Context(), "")
	require.NoError(t, err)

	got := map[string]string{}
	for _, item := range items {
		got[item.ID] = item.HeldBy
	}

	assert.Equal(t, map[string]string{"PROJ-1": "", "PROJ-2": "acct-9", "PROJ-3": ""}, got)
}
