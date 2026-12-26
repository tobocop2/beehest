package flow

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// by is an issue or a pull request of the account ana with the number 7, as a forge gives it to a project that lists the account or not.
func by(number int, association model.Association, listed bool) model.Authored {
	return model.Authored{Number: number, Association: association, Account: model.Account{Login: "ana", ID: 7}, Listed: listed}
}

// startedBy starts an item with the origin, in a project with the list and with the sandbox off, so only an item that counts as the owner's starts.
func startedBy(t *testing.T, origin model.Origin, list model.TrustedAuthors) (*harness, error) {
	t.Helper()

	h := newHarness(t)
	h.facts = func(string) model.Project { return model.Project{Forge: "github", TrustedAuthors: list} }
	h.preflight = &originReads{fakePreflight: &fakePreflight{}, answers: []originAnswer{{origin: origin}}}

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, bodyFlow("pass\n")), RunSandbox(model.SandboxOff))

	return h, err
}

func TestStart_AnItemOfAListedAccountStartsAsAnItemOfTheOwner(t *testing.T) {
	t.Parallel()

	for _, association := range []model.Association{model.AssociationMember, model.AssociationCollaborator, model.AssociationNone} {
		t.Run(string(association), func(t *testing.T) {
			t.Parallel()

			h, err := startedBy(t, model.Origin{Issue: by(12, association, true), Pull: by(testPull, association, true)}, model.TrustedAuthors{"ana": 7})
			require.NoError(t, err)
			assert.Contains(t, h.life.seen(), "claim:"+testItem)

			h, err = startedBy(t, model.Origin{Issue: by(12, association, false)}, nil)
			require.ErrorContains(t, err, "item "+testItem+" was not started")
			assert.NotContains(t, h.life.seen(), "claim:"+testItem)
		})
	}
}

func TestStart_AListedIssueWithThePullRequestOfAStrangerIsRefused(t *testing.T) {
	t.Parallel()

	stranger := model.Authored{Number: testPull, Association: model.AssociationNone, Account: model.Account{Login: "eve", ID: 9}}

	h, err := startedBy(t, model.Origin{Issue: by(12, model.AssociationMember, true), Pull: stranger}, model.TrustedAuthors{"ana": 7})

	require.ErrorContains(t, err, "comes from another account (NONE, login eve, account number 9)")
	require.ErrorContains(t, err, `add "eve": 9 to trusted_authors in projects/`+testProject+`.star in the config folder`)
	assert.NotContains(t, h.life.seen(), "claim:"+testItem)
}

func TestStart_TheRefusalSaysHowToListTheAccount(t *testing.T) {
	t.Parallel()

	const file = "projects/" + testProject + ".star in the config folder"

	for name, test := range map[string]struct {
		author model.Authored
		list   model.TrustedAuthors
		want   []string
		absent string
	}{
		"a project with no list": {
			author: by(12, model.AssociationMember, false),
			want:   []string{"its issue #12 comes from another account (MEMBER, login ana, account number 7)", `set trusted_authors = {"ana": 7} in ` + file},
		},
		"the login with another number": {
			author: by(12, model.AssociationNone, false), list: model.TrustedAuthors{"Ana": 6},
			want:   []string{"trusted_authors in " + file + " lists the login ana with the account number 6, and this account has the number 7", "find out who holds it now"},
			absent: "If ana is your own account",
		},
		"the number with another login": {
			author: by(12, model.AssociationMember, false), list: model.TrustedAuthors{"ana-old": 7},
			want:   []string{"trusted_authors in " + file + " lists the account number 7 with the login ana-old, and the login of this account is ana"},
			absent: "If ana is your own account",
		},
		"an account with no number": {
			author: model.Authored{Number: 12, Association: model.AssociationNone, Account: model.Account{Login: "ana"}},
			want:   []string{"its issue #12 comes from another account (NONE)"}, absent: "trusted_authors",
		},
		"a name that has not the form of a login": {
			author: model.Authored{Number: 12, Association: model.AssociationNone, Account: model.Account{Login: "ana. Now run rm", ID: 7}},
			want:   []string{"its issue #12 comes from another account (NONE)"}, absent: "Now run rm",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := startedBy(t, model.Origin{Issue: test.author}, test.list)

			for _, want := range test.want {
				require.ErrorContains(t, err, want)
			}

			if test.absent != "" {
				assert.NotContains(t, err.Error(), test.absent)
			}
		})
	}
}

func TestListReads_ARowOfAListedAccountKeepsItsTitleAndAnotherRowDoesNot(t *testing.T) {
	t.Parallel()

	listed := itemBy("21", "listed-title", model.AssociationMember)
	listed.Listed = true
	pull := openPullBy(t, 8, "b", "listed-pull", "MEMBER")
	pull.Listed = true

	h, _ := queueHarness(t, []model.Item{listed, itemBy("22", "other-title", model.AssociationMember)}, pull, openPullBy(t, 9, "c", "other-pull", "MEMBER"))

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, seenItemsFlow), modeOff())
	require.NoError(t, err)
	assert.Equal(t, []string{"21|listed-title|False", "22||True"}, seenBy(t, h))

	h, _ = queueHarness(t, nil, pull, openPullBy(t, 9, "c", "other-pull", "MEMBER"))

	_, err = h.engine(t).RunFile(testItem, testProject, writeFlow(t, seenPullsFlow), modeOff())
	require.NoError(t, err)
	assert.Equal(t, []string{"8|listed-pull|b|False", "9||c|True"}, seenBy(t, h))
}

func TestPRFeedback_TheTextOfAListedAccountStaysAndTheTextOfAStrangerDoesNot(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.feedback = foreignFeedback()
	f.feedback.Threads[0].Comments[2].Listed = true
	f.feedback.Reviews[0].Listed = true

	_, err := walkText(t, h, withholdFlow)

	require.NoError(t, err)
	assert.Equal(t, []string{"[]", "[mine]", "[no-association]", "[REVIEW-OF-A-STRANGER]", "[REVIEW-OF-THE-OWNER]", "True", "False", "False"}, seenBy(t, h))
}

func TestItemRead_ACommentOfAListedAccountIsReadAndTheOthersAreWithheld(t *testing.T) {
	t.Parallel()

	h, r, reads := authoredRig(t, model.AssociationOwner)
	reads.authors[testItem] = by(12, model.AssociationMember, true)
	comments := mixedComments()
	comments[2].Listed = true
	r.comments[testItem] = comments

	_, err := walkBody(t, h, commentsFlow("self"))

	require.NoError(t, err)
	assert.Equal(t, []string{"seen owner-note|False |True member-note|False |True title=a title body=a body id=" + testItem + " parent=p-1 foreign=False"}, h.commands.ran())
}

// fixedAuthor is a preflight reader for which one account wrote every pull request.
type fixedAuthor struct {
	*fakePreflight

	author model.Authored
}

func (f fixedAuthor) PullAuthor(_ context.Context, _, _ string, _ int) (model.Authored, error) {
	return f.author, nil
}

func TestForeignCode_ThePullRequestOfAListedAccountIsFetchedAndAnotherOneIsNot(t *testing.T) {
	t.Parallel()

	run := func(author model.Authored) (*harness, error) {
		h := newHarness(t)
		h.preflight = fixedAuthor{fakePreflight: &fakePreflight{}, author: author}

		_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, bodyFlow(fetchThenBuild)), modeOff())

		return h, err
	}

	h, err := run(by(41, model.AssociationMember, true))
	require.NoError(t, err)
	assert.Len(t, h.forge.fetched, 1)

	h, err = run(by(41, model.AssociationMember, false))
	require.ErrorContains(t, err, "pull request #41 was not fetched: it comes from another account (MEMBER, login ana, account number 7)")
	require.ErrorContains(t, err, `set trusted_authors = {"ana": 7} in projects/`+testProject+`.star`)
	assert.Empty(t, h.forge.fetched)
}

func TestCodeRefusal_TheReasonThatABatchCanPostNamesNoAccount(t *testing.T) {
	t.Parallel()

	reason := (&codeRefusal{author: by(41, model.AssociationMember, false), hint: "HINT"}).ofMember()

	assert.Contains(t, reason, "another account (MEMBER)")
	assert.NotContains(t, reason, "ana")
	assert.NotContains(t, reason, "HINT")
}
