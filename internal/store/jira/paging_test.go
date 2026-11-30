package jira_test

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/store/jira/jiratest"
)

func TestComments_AnIssueThatDoesNotExistIsARefusal(t *testing.T) {
	t.Parallel()

	_, built := open(t)

	_, err := built.Comments(t.Context(), "PROJ-9")

	require.ErrorContains(t, err, "answered 404")
}

func TestComments_MoreThanTheCapOfPagesIsARefusal(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.PageSize = 1

	var comments []jiratest.Comment

	for i := range 51 {
		comments = append(comments, jiratest.Comment{Body: "c" + strconv.Itoa(i), Author: jiratest.Caller})
	}

	fake.Add(jiratest.Issue{Key: "PROJ-1", Summary: "many", Comments: comments})

	_, err := built.Comments(t.Context(), "PROJ-1")

	require.ErrorContains(t, err, "more than 50 pages")
}
