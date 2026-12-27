package model_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestTrustedAuthors_ListsAnAccountOnlyWhenItsLoginAndItsNumberAgree(t *testing.T) {
	t.Parallel()

	list := model.TrustedAuthors{"Ana-Dev": 7, "helper[bot]": 9}

	for name, test := range map[string]struct {
		account model.Account
		listed  bool
	}{
		"the listed account":                       {model.Account{Login: "Ana-Dev", ID: 7}, true},
		"another case of the letters":              {model.Account{Login: "ana-dev", ID: 7}, true},
		"a bot as GraphQL writes it":               {model.Account{Login: "helper", ID: 9}, true},
		"a bot as REST writes it":                  {model.Account{Login: "helper[bot]", ID: 9}, true},
		"a person with the name of the bot":        {model.Account{Login: "helper", ID: 10}, false},
		"the login in the hands of another person": {model.Account{Login: "ana-dev", ID: 8}, false},
		"the account with a new login":             {model.Account{Login: "ana-new", ID: 7}, false},
		"the login with the number of another":     {model.Account{Login: "ana-dev", ID: 9}, false},
		"a login with no number":                   {model.Account{Login: "ana-dev"}, false},
		"a number with no login":                   {model.Account{ID: 7}, false},
		"no account":                               {model.Account{}, false},
		"a stranger":                               {model.Account{Login: "eve", ID: 11}, false},
		"a part of the name":                       {model.Account{Login: "ana", ID: 7}, false},
		"a longer name that starts with it":        {model.Account{Login: "ana-dev-two", ID: 7}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.listed, list.Lists(test.account))
			assert.False(t, model.TrustedAuthors(nil).Lists(test.account), "a project with no list lists nobody")
		})
	}

	assert.False(t, model.TrustedAuthors{"ana": 0, "ben": -1}.Lists(model.Account{Login: "ana"}), "a number of no account is never listed")
	assert.False(t, model.TrustedAuthors{"ben": -1}.Lists(model.Account{Login: "ben", ID: -1}), "the number of a deleted account is never listed")
}

func TestTrustedAuthors_NamesTheOtherHalfOfAnEntry(t *testing.T) {
	t.Parallel()

	list := model.TrustedAuthors{"Ana": 7}

	number, found := list.NumberOf("ana")
	assert.True(t, found)
	assert.Equal(t, int64(7), number)

	_, found = list.NumberOf("eve")
	assert.False(t, found)

	assert.Equal(t, "Ana", list.LoginOf(7))
	assert.Empty(t, list.LoginOf(8))
}

func TestValidLogin_RefusesTextThatNoLoginHas(t *testing.T) {
	t.Parallel()

	for _, login := range []string{"ana", "Ana-Dev", "a.b_c", "helper[bot]", "_x", "7"} {
		assert.True(t, model.ValidLogin(login), login)
	}

	for _, login := range []string{"", " ", "*", "ana*", "@ana", "ana dev", " ana", "ana\n", "ana[bot]x", "app/helper", "org/team", "änä", `ana"`} {
		assert.False(t, model.ValidLogin(login), login)
	}
}

func TestAccount_IsKnownOnlyWithALoginAndANumber(t *testing.T) {
	t.Parallel()

	assert.True(t, model.Account{Login: "ana", ID: 7}.Known())

	for _, account := range []model.Account{{}, {ID: 7}, {Login: "ana"}, {Login: "ana", ID: -1}, {Login: "ana dev", ID: 7}, {Login: "@ana", ID: 7}} {
		assert.False(t, account.Known(), account)
		assert.False(t, model.TrustedAuthors{account.Login: account.ID}.Lists(account), account)
	}
}

// rowsBy is one row of each kind that carries an author, with the association and the mark.
func rowsBy(association model.Association, listed bool) map[string]interface{ Foreign() bool } {
	return map[string]interface{ Foreign() bool }{
		"an issue or a pull request": model.Authored{Number: 7, Association: association, Listed: listed},
		"an item of a list":          model.Item{Association: association, Listed: listed},
		"a comment of an item":       model.ItemComment{Association: association, Listed: listed},
		"an open pull request":       model.OpenPull{Association: association, Listed: listed},
		"an earlier pull request":    model.PullRequest{AuthorAssociation: association, Listed: listed},
		"a review":                   model.Review{AuthorAssociation: association, Listed: listed},
		"a conversation comment":     model.Comment{AuthorAssociation: association, Listed: listed},
		"a comment of a thread":      model.ThreadNote{Association: association, Listed: listed},
	}
}

func TestForeign_EveryRowHasTheSameRule(t *testing.T) {
	t.Parallel()

	for _, association := range []model.Association{
		model.AssociationOwner, model.AssociationMember, model.AssociationCollaborator, model.AssociationContributor,
		model.AssociationFirstTimeContributor, model.AssociationFirstTimer, model.AssociationMannequin, model.AssociationNone, "",
	} {
		for kind, row := range rowsBy(association, false) {
			assert.Equal(t, association != model.AssociationOwner, row.Foreign(), "%s by %q", kind, association)
		}

		for kind, row := range rowsBy(association, true) {
			assert.False(t, row.Foreign(), "%s by the listed %q", kind, association)
		}
	}
}

func TestListed_AnAnswerOfAForgeCannotSetIt(t *testing.T) {
	t.Parallel()

	const answer = `{"Listed": true, "listed": true, "author_association": "NONE", "authorAssociation": "NONE"}`

	var (
		review  model.Review
		comment model.Comment
		pull    model.PullRequest
	)

	for _, into := range []any{&review, &comment, &pull} {
		require.NoError(t, json.Unmarshal([]byte(answer), into))
	}

	assert.True(t, review.Foreign())
	assert.True(t, comment.Foreign())
	assert.True(t, pull.Foreign())
}

func TestTrusted_AListedReviewerIsNoApprover(t *testing.T) {
	t.Parallel()

	review := model.Review{AuthorAssociation: model.AssociationNone, Listed: true}

	assert.False(t, review.Foreign())
	assert.False(t, review.AuthorAssociation.Trusted(), "the approval rule reads the association, and the list does not change it")
}
