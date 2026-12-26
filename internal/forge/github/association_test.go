package github_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// issueOrPull is the answer of the association query for one issue or pull request.
func issueOrPull(t *testing.T, node any) string {
	t.Helper()

	return toJSON(t, fields{"data": fields{"repository": fields{"issueOrPullRequest": node}}})
}

func TestAssociation_ReadsTheAuthorOfAnIssueOrAPullRequestInOneQuery(t *testing.T) {
	t.Parallel()

	f, run := fixed(t, issueOrPull(t, fields{"author": fields{"login": "ana", "databaseId": 7}, "authorAssociation": "CONTRIBUTOR"}))

	got, err := f.Association(context.Background(), 77)

	require.NoError(t, err)
	assert.Equal(t, model.Authored{Number: 77, Association: model.AssociationContributor, Account: model.Account{Login: "ana", ID: 7}}, got)
	require.Len(t, run.Calls, 1)
	assert.Equal(t, []string{"-f", "o=owner", "-f", "n=name", "-F", "p=77"}, run.Calls[0][2:8])
	assert.Contains(t, run.Calls[0][9], "issueOrPullRequest(number:$p){... on Issue{author{"+model.AccountFields+"} authorAssociation} ... on PullRequest{author{"+model.AccountFields+"} authorAssociation}}")
}

func TestAssociation_OnlyAListedAccountWithItsNumberIsNotForeign(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		author  any
		foreign bool
	}{
		"the listed account":        {author: fields{"login": "Ana", "databaseId": 7}},
		"the login of another now":  {author: fields{"login": "ana", "databaseId": 8}, foreign: true},
		"a new login":               {author: fields{"login": "ana-new", "databaseId": 7}, foreign: true},
		"an account with no number": {author: fields{"login": "ana"}, foreign: true},
		"an account that is gone":   {author: nil, foreign: true},
		"a stranger":                {author: fields{"login": "eve", "databaseId": 9}, foreign: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, _ := fixed(t, issueOrPull(t, fields{"author": test.author, "authorAssociation": "MEMBER"}))

			got, err := f.Trusting(model.TrustedAuthors{"ana": 7}).Association(t.Context(), 77)

			require.NoError(t, err)
			assert.Equal(t, test.foreign, got.Foreign())
			assert.Equal(t, model.AssociationMember, got.Association, "the list changes no association")
		})
	}
}

func TestAssociation_RefusesAnAnswerThatNamesNoKnownAuthor(t *testing.T) {
	t.Parallel()

	const base = "cannot read who wrote issue or pull request #77"

	for name, test := range map[string]struct {
		stdout string
		want   string
	}{
		"no such number":     {issueOrPull(t, nil), base + ": no such issue or pull request"},
		"no repository":      {`{"data":{"repository":null}}`, base + ": no such issue or pull request"},
		"no data":            {`{"data":null}`, base + ": no such issue or pull request"},
		"not json":           {"not json", base + ": cannot read the answer"},
		"an unknown value":   {issueOrPull(t, fields{"authorAssociation": "OWNER_ISH"}), base + ": unknown author association \"OWNER_ISH\""},
		"an empty value":     {issueOrPull(t, fields{}), base + ": unknown author association \"\""},
		"a value not a text": {issueOrPull(t, fields{"authorAssociation": 3}), base + ": cannot read the answer"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, _ := fixed(t, test.stdout)

			_, err := f.Association(context.Background(), 77)

			require.Error(t, err)
			assert.True(t, strings.HasPrefix(err.Error(), test.want), err.Error())
		})
	}

	f, _ := failing(t, "")

	_, err := f.Association(context.Background(), 77)
	require.EqualError(t, err, base)
}

func TestAssociation_IsTheOptionalReadOfTheForge(t *testing.T) {
	t.Parallel()

	f, _ := fixed(t, "")

	var built any = f

	_, ok := built.(forge.AssociationReads)
	assert.True(t, ok)
}
