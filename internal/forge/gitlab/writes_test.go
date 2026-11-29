package gitlab_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

const userRead = "api user --hostname"

// lastCall is the last call of the fake, as one line.
func lastCall(run *fakeGlab) string { return strings.Join(run.Calls[len(run.Calls)-1], " ") }

func TestCreatePR_OpensADraftAndReturnsItsNumber(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`{"iid":31}`, "--method POST")

	got, err := newForge(t, run).CreatePR(t.Context(), model.NewPull{Head: "feat", Base: "main", Title: "Add it", Body: "Closes #5", Label: "round"})
	require.NoError(t, err)
	assert.Equal(t, 31, got)

	line := lastCall(run)
	assert.Contains(t, line, "source_branch=feat")
	assert.Contains(t, line, "target_branch=main")
	assert.Contains(t, line, "title=Draft: Add it")
	assert.Contains(t, line, "description=Closes #5")
	assert.Contains(t, line, "labels=round")
}

func TestCreatePR_WithNoLabelSendsNone(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`{"iid":31}`, "--method POST")

	_, err := newForge(t, run).CreatePR(t.Context(), model.NewPull{Head: "feat", Base: "main", Title: "Add it"})
	require.NoError(t, err)
	assert.NotContains(t, lastCall(run), "labels=")
}

func TestCreatePR_AFailedCallOrAnAnswerWithNoNumberIsAnError(t *testing.T) {
	t.Parallel()

	failed := &fakeGlab{}
	failed.fail("glab: 409 Conflict", "--method POST")

	_, err := newForge(t, failed).CreatePR(t.Context(), model.NewPull{Head: "feat", Base: "main", Title: "x"})
	require.ErrorContains(t, err, "cannot open a pull request from feat into main")

	garbled := &fakeGlab{}
	garbled.on("not json", "--method POST")

	_, err = newForge(t, garbled).CreatePR(t.Context(), model.NewPull{Head: "feat", Base: "main", Title: "x"})
	require.ErrorContains(t, err, "cannot read the number of the new pull request")
}

func TestSetDraft_ChangesTheTitleOnlyWhenTheStateChanges(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, read string
		draft      bool
		want       string
	}{
		{"a ready one becomes a draft", `{"title":"Add it","draft":false}`, true, "title=Draft: Add it"},
		{"a draft becomes ready", `{"title":"Draft: Add it","draft":true}`, false, "title=Add it"},
		{"the bracket marker goes too", `{"title":"[Draft] Add it","draft":true}`, false, "title=Add it"},
		{"a marker twice goes twice", `{"title":"Draft: Draft: Add it","draft":true}`, false, "title=Add it"},
		{"two kinds of marker go together", `{"title":"[Draft] draft: Add it","draft":true}`, false, "title=Add it"},
		{"a word that starts like the marker stays", `{"title":"Drafting the plan","draft":false}`, true, "title=Draft: Drafting the plan"},
		{"a marker inside a word stays", `{"title":"Undraft: Add it","draft":true}`, false, "title=Undraft: Add it"},
		{"a draft that is a draft", `{"title":"Draft: Add it","draft":true}`, true, ""},
		{"a ready one that is ready", `{"title":"Add it","draft":false}`, false, ""},
		{"a read with no flag is ready", `{"title":"Add it"}`, false, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			run := &fakeGlab{}
			run.on(tc.read, mrSeven)
			run.on(`{}`, "--method PUT")

			require.NoError(t, newForge(t, run).SetDraft(t.Context(), 7, tc.draft))

			if tc.want == "" {
				assert.Len(t, run.Calls, 1, "no write")

				return
			}

			assert.Contains(t, lastCall(run), tc.want)
		})
	}
}

func TestSetDraft_AFailedReadOrWriteIsAnError(t *testing.T) {
	t.Parallel()

	read := &fakeGlab{}
	read.fail(notFound, mrSeven)
	require.ErrorContains(t, newForge(t, read).SetDraft(t.Context(), 7, true), "cannot read pull request 7")

	write := &fakeGlab{}
	write.on(`{"title":"Add it"}`, mrSeven)
	write.fail(serverError, "--method PUT")
	require.ErrorContains(t, newForge(t, write).SetDraft(t.Context(), 7, true), "cannot change the draft state of pull request 7")
}

func TestMergePR_MergesOnlyTheCommitThatItIsPinnedTo(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`{}`, "/merge --hostname")

	require.NoError(t, newForge(t, run).MergePR(t.Context(), 7, commitA))
	assert.Contains(t, lastCall(run), "--method PUT")
	assert.Contains(t, lastCall(run), "sha="+commitA)
}

func TestMergePR_RefusesAShortPinBeforeGlabRunsAndAFailedCall(t *testing.T) {
	t.Parallel()

	short := &fakeGlab{}
	require.ErrorContains(t, newForge(t, short).MergePR(t.Context(), 7, "abc"), "without the full commit id")
	assert.Empty(t, short.Calls)

	failed := &fakeGlab{}
	failed.fail("glab: 405 Method Not Allowed", "/merge")
	require.ErrorContains(t, newForge(t, failed).MergePR(t.Context(), 7, commitA), "cannot merge pull request 7")
}

func TestCreateBranch_AndSetBase_WriteTheirFields(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`{}`, "api")

	f := newForge(t, run)
	require.NoError(t, f.CreateBranch(t.Context(), "feat", commitA))
	assert.Contains(t, lastCall(run), "branch=feat")
	assert.Contains(t, lastCall(run), "ref="+commitA)

	require.NoError(t, f.SetBase(t.Context(), 7, "dev"))
	assert.Contains(t, lastCall(run), "target_branch=dev")
}

func TestCreateBranch_AndSetBase_AFailedCallIsAnError(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.fail(serverError, "api")

	f := newForge(t, run)
	require.ErrorContains(t, f.CreateBranch(t.Context(), "feat", commitA), "cannot create the branch feat")
	require.ErrorContains(t, f.SetBase(t.Context(), 7, "dev"), "cannot set the base of pull request 7 to dev")
}

func authoredBy(author string) *fakeGlab {
	run := &fakeGlab{}
	run.on(`{"iid":7,"author":{"username":"`+author+`"}}`, mrSeven)
	run.on(`{"username":"Alice"}`, userRead)
	run.on(`{}`, "--method PUT")

	return run
}

func TestSetBody_WritesTheDescriptionOfAMergeRequestThatTheTokenAccountWrote(t *testing.T) {
	t.Parallel()

	run := authoredBy("alice")

	require.NoError(t, newForge(t, run).SetBody(t.Context(), 7, "new body"))
	assert.Contains(t, lastCall(run), "description=new body")
}

func TestSetBody_RefusesWhenTheAuthorIsNotTheOwnerOrCannotBeProved(t *testing.T) {
	t.Parallel()

	other := authoredBy("mallory")

	noUser := authoredBy("alice")
	noUser.fail(serverError, userRead)

	emptyUser := authoredBy("alice")
	emptyUser.on(`{}`, userRead)

	noMR := authoredBy("alice")
	noMR.fail(notFound, mrSeven)

	cases := map[string]struct {
		run     *fakeGlab
		message string
	}{
		"another author":            {other, `its author is "mallory", not the owner`},
		"a token account unread":    {noUser, "cannot read the account of the token"},
		"a token account with none": {emptyUser, "cannot read the account of the token"},
		"a merge request unread":    {noMR, "cannot read its author"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := newForge(t, tc.run).SetBody(t.Context(), 7, "x")

			var refused *model.NotAuthorError

			require.ErrorAs(t, err, &refused)
			assert.Contains(t, err.Error(), tc.message)

			for _, call := range tc.run.Calls {
				assert.NotContains(t, strings.Join(call, " "), "--method PUT", "no write after a refusal")
			}
		})
	}
}

func TestSetBody_AFailedWriteIsAnError(t *testing.T) {
	t.Parallel()

	run := authoredBy("alice")
	run.fail(serverError, "--method PUT")

	require.ErrorContains(t, newForge(t, run).SetBody(t.Context(), 7, "x"), "cannot set the body of pull request 7")
}
