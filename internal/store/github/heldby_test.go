package github_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// assigned is one open issue of the list with the assignees.
func assigned(number int, logins ...string) map[string]any {
	nodes := make([]map[string]string, len(logins))
	for i, login := range logins {
		nodes[i] = map[string]string{"login": login}
	}

	row := issue(number, "t")
	row["assignees"] = map[string]any{"nodes": nodes}

	return row
}

func TestGithubItemList_NamesTheOtherPersonThatHoldsAnIssue(t *testing.T) {
	t.Parallel()

	gh, run := newGithub(t)
	page := issuePages(t, []map[string]any{assigned(1), assigned(2, "bob"), assigned(3, "bob", "carol"), assigned(4, "Ann"), assigned(5, "bob", "ann")})
	run.Plan(strings.Replace(page, `"data":{`, `"data":{"viewer":{"login":"ann"},`, 1), "api", "graphql")

	items, err := gh.ItemList(context.Background(), "")
	require.NoError(t, err)

	got := map[string]string{}
	for _, item := range items {
		got[item.ID] = item.HeldBy
	}

	assert.Equal(t, map[string]string{"1": "", "2": "bob", "3": "bob,carol", "4": "", "5": "bob"}, got)
	require.Len(t, run.Calls, 1, "the account costs no second call")
	assert.Contains(t, strings.Join(run.Calls[0], " "), "viewer{login}", "the one list query also asks for the account")
}

func TestGithubItemList_RefusesAnAccountThatItCannotRead(t *testing.T) {
	t.Parallel()

	gh, run := newGithub(t)
	page := issuePages(t, []map[string]any{assigned(1, "bob")})
	run.Plan(strings.Replace(page, `"data":{`, `"data":{"viewer":7,`, 1), "api", "graphql")

	items, err := gh.ItemList(context.Background(), "")
	require.Error(t, err)
	assert.Empty(t, items)
}

// An answer that names no account makes no assignee the own account, so each one holds the issue.
func TestGithubItemList_WithNoAccountEveryAssigneeHoldsTheIssue(t *testing.T) {
	t.Parallel()

	gh, run := newGithub(t)
	run.Plan(issuePages(t, []map[string]any{assigned(1, "ann")}), "api", "graphql")

	items, err := gh.ItemList(context.Background(), "")
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "ann", items[0].HeldBy)
}
