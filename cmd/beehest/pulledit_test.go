package main

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/forge/github"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

// editForge answers the reads of pulls.Edit and records each read and each write as kind|pull|text. The methods it does not define panic.
type editForge struct {
	forge.Forge

	open   map[string]int      // branch -> number of its open pull request
	merged map[string]int      // branch -> number of its merged pull request
	forks  []model.PullRequest // pull requests of other repositories, on every branch
	titles map[int]string
	bodies map[int]string
	reads  []string
	writes []string
	// fail makes the method of that name fail with errFake: BranchPulls, PRBody, Title, SetBody or SetTitle.
	fail map[string]bool
	// refuse makes SetBody and SetTitle refuse as a pull request of another author.
	refuse bool
	// author is how the author of each pull request stands to the repository. Empty is another account.
	author model.Association
}

func (f *editForge) Association(context.Context, int) (model.Authored, error) {
	if f.fail["Association"] {
		return model.Authored{}, errFake
	}

	return model.Authored{Association: f.author}, nil
}

func newEditForge() *editForge {
	return &editForge{open: map[string]int{}, merged: map[string]int{}, titles: map[int]string{}, bodies: map[int]string{}, fail: map[string]bool{}}
}

func (f *editForge) BranchPulls(_ context.Context, branch string) ([]model.PullRequest, error) {
	if f.fail["BranchPulls"] {
		return nil, errFake
	}

	rows := slices.Clone(f.forks)

	if n, ok := f.open[branch]; ok {
		rows = append(rows, pullIn(n, "OPEN", false))
	}

	if n, ok := f.merged[branch]; ok {
		rows = append(rows, pullIn(n, "MERGED", false))
	}

	return rows, nil
}

func (f *editForge) PRBody(_ context.Context, pr int) (string, error) {
	f.reads = append(f.reads, fmt.Sprintf("body|%d", pr))

	if f.fail["PRBody"] {
		return "", errFake
	}

	return f.bodies[pr], nil
}

func (f *editForge) Title(_ context.Context, pr int) (string, error) {
	f.reads = append(f.reads, fmt.Sprintf("title|%d", pr))

	if f.fail["Title"] {
		return "", errFake
	}

	return f.titles[pr], nil
}

func (f *editForge) SetBody(_ context.Context, pr int, body string) error {
	if f.refuse {
		return &model.NotAuthorError{Reason: `its author is "dev", not the owner`}
	}

	if f.fail["SetBody"] {
		return errFake
	}

	f.bodies[pr] = body
	f.writes = append(f.writes, fmt.Sprintf("body|%d|%s", pr, body))

	return nil
}

func (f *editForge) SetTitle(_ context.Context, pr int, title string) error {
	if f.refuse {
		return &model.NotAuthorError{Reason: `its author is "dev", not the owner`}
	}

	if f.fail["SetTitle"] {
		return errFake
	}

	f.titles[pr] = title
	f.writes = append(f.writes, fmt.Sprintf("title|%d|%s", pr, title))

	return nil
}

func TestPullsEdit_AnItemWithNoOpenPullRequestIsRefusedAndWritesNothing(t *testing.T) {
	t.Parallel()

	f := newEditForge()

	got, err := openOver(f).Edit(t.Context(), "p", "bb-1", flow.EditRequest{Title: "t", Body: "b"})

	require.ErrorIs(t, err, forge.ErrNoPull)
	assert.Equal(t, flow.EditResult{}, got)
	assert.Empty(t, f.reads, "no text is read when there is no pull request")
	assert.Empty(t, f.writes)
}

func TestPullsEdit_AnItemWithTwoOpenPullRequestsIsRefusedAndWritesNothing(t *testing.T) {
	t.Parallel()

	f := newEditForge()
	f.forks = []model.PullRequest{pullIn(9, "OPEN", true), pullIn(10, "OPEN", true)}

	got, err := openOver(f).Edit(t.Context(), "p", "bb-1", flow.EditRequest{Title: "t", Body: "b"})

	require.EqualError(t, err, "the item has more than one pull request: item bb-1 has 2 open pull requests")
	assert.Equal(t, flow.EditResult{}, got)
	assert.Empty(t, f.reads, "no text is read when the pull request is not known")
	assert.Empty(t, f.writes)
}

func TestPullsEdit_AMergedPullRequestIsNotWritten(t *testing.T) {
	t.Parallel()

	f := newEditForge()
	f.merged["bb-1"] = 9
	f.bodies[9], f.titles[9] = "old-body", "old-title"

	_, err := openOver(f).Edit(t.Context(), "p", "bb-1", flow.EditRequest{Title: "t", Body: "b"})

	require.ErrorIs(t, err, forge.ErrNoPull)
	assert.Empty(t, f.writes, "a pull request that merged is not edited")
	assert.Equal(t, "old-body", f.bodies[9])
}

func TestPullsEdit_APullRequestOfAnotherAuthorIsRefusedAndWritesNothing(t *testing.T) {
	t.Parallel()

	f := newEditForge()
	f.open["bb-1"] = 9
	f.refuse = true

	got, err := openOver(f).Edit(t.Context(), "p", "bb-1", flow.EditRequest{Title: "t", Body: "b"})

	var refused *model.NotAuthorError

	require.ErrorAs(t, err, &refused)
	assert.Equal(t, flow.EditResult{}, got, "no old text comes back from a write that the author check refused")
	assert.Empty(t, f.writes)
}

func TestPullsEdit_APullRequestOfAnotherAuthorOnTheGitHubAdapterWritesNothing(t *testing.T) {
	t.Parallel()

	run := &proctest.Scripted{}
	run.Plan(openNine, "api", "graphql")
	run.Plan("old-body\n", "--json", "body")
	run.Plan("old-title\n", "issue", "view", "9")
	run.Plan(`{"author":{"login":"dev"}}`, "--json", "author")
	run.Plan("me\n", "api", "user")
	run.Plan("", "pr", "edit")

	built, err := github.New("o/r", run)
	require.NoError(t, err)

	_, err = openOver(built).Edit(t.Context(), "p", "bb-1", flow.EditRequest{Title: "t", Body: "b"})

	var refused *model.NotAuthorError

	require.ErrorAs(t, err, &refused)
	assert.False(t, run.Called("pr", "edit"), "the author check of the adapter stops the write")
}

func TestPullsEdit_OnlyTheTitleLeavesTheBodyUnread(t *testing.T) {
	t.Parallel()

	f := newEditForge()
	f.open["bb-1"] = 9
	f.bodies[9], f.titles[9] = "old-body", "old-title"

	got, err := openOver(f).Edit(t.Context(), "p", "bb-1", flow.EditRequest{Title: "new-title"})

	require.NoError(t, err)
	assert.Equal(t, flow.EditResult{Number: 9, Changed: true, Title: "new-title", OldTitle: "old-title"}, got, "the body of the result is empty for a part that the call leaves alone")
	assert.Equal(t, []string{"title|9"}, f.reads, "the body is not read")
	assert.Equal(t, []string{"title|9|new-title"}, f.writes)
	assert.Equal(t, "old-body", f.bodies[9])
}

func TestPullsEdit_ATitleThatFailsAfterTheBodyWasWrittenWritesOnlyTheTitleOnTheRepeat(t *testing.T) {
	t.Parallel()

	f := newEditForge()
	f.open["bb-1"] = 9
	f.bodies[9], f.titles[9] = "old-body", "old-title"
	f.fail["SetTitle"] = true
	req := flow.EditRequest{Title: "new-title", Body: "new-body"}

	first, err := openOver(f).Edit(t.Context(), "p", "bb-1", req)

	require.ErrorIs(t, err, errFake)
	assert.Equal(t, []string{"body|9|new-body"}, f.writes, "the body went before the title failed")
	assert.Equal(t, flow.EditResult{Number: 9, Changed: true, Title: "old-title", Body: "new-body", OldBody: "old-body"}, first, "the first call shows the body write with its old text next to the error")

	f.fail["SetTitle"] = false

	got, err := openOver(f).Edit(t.Context(), "p", "bb-1", req)

	require.NoError(t, err)
	assert.Equal(t, []string{"body|9|new-body", "title|9|new-title"}, f.writes, "the repeat skips the body and writes the title")
	assert.Equal(t, flow.EditResult{Number: 9, Changed: true, Title: "new-title", Body: "new-body", OldTitle: "old-title"}, got, "the body is the same, so it has no old text")
}

func TestPullsEdit_TheTextOfTheCallIsComparedWithLineEndingsNormalised(t *testing.T) {
	t.Parallel()

	f := newEditForge()
	f.open["bb-1"] = 9
	f.bodies[9] = "one\r\ntwo"

	got, err := openOver(f).Edit(t.Context(), "p", "bb-1", flow.EditRequest{Body: "one\ntwo"})

	require.NoError(t, err)
	assert.False(t, got.Changed, "CRLF reads as LF, so the text is the same")
	assert.Equal(t, "one\r\ntwo", got.Body, "the result shows the text of the forge")
	assert.Empty(t, f.writes)

	got, err = openOver(f).Edit(t.Context(), "p", "bb-1", flow.EditRequest{Body: "three\r\nfour", ExpectBody: "one\ntwo"})

	require.NoError(t, err)
	assert.True(t, got.Changed, "the expected text with LF matches the CRLF text on the forge")
	assert.Equal(t, []string{"body|9|three\r\nfour"}, f.writes, "the text is written as given")
}

func TestPullsEdit_TheForgeWithTheItemOfTheCallIsTheOnlyPullRequestWritten(t *testing.T) {
	t.Parallel()

	f := newEditForge()
	f.open["bb-1"], f.open["bb-2"] = 9, 10
	f.bodies[9], f.bodies[10] = "first", "second"

	got, err := openOver(f).Edit(t.Context(), "p", "bb-2", flow.EditRequest{Body: "changed"})

	require.NoError(t, err)
	assert.Equal(t, 10, got.Number)
	assert.Equal(t, []string{"body|10|changed"}, f.writes, "the pull request of another item is not written")
	assert.Equal(t, "first", f.bodies[9])

	_, err = openOver(f).Edit(t.Context(), "other", "bb-2", flow.EditRequest{Body: "x"})

	require.ErrorIs(t, err, errUnknownProject, "a project that the config lacks builds no forge")
	assert.Len(t, f.writes, 1)
}

func TestPullsEdit_ATextThatMovedIsRefusedBeforeAnyWrite(t *testing.T) {
	t.Parallel()

	f := newEditForge()
	f.open["bb-1"] = 9
	f.bodies[9], f.titles[9] = "edited-by-a-person", "old-title"

	_, err := openOver(f).Edit(t.Context(), "p", "bb-1", flow.EditRequest{Title: "new-title", Body: "new-body", ExpectBody: "read-before", ExpectTitle: "old-title"})

	require.ErrorIs(t, err, errTextMoved)
	assert.Empty(t, f.writes, "the title matches, but the body moved, so neither is written")

	_, err = openOver(f).Edit(t.Context(), "p", "bb-1", flow.EditRequest{Title: "new-title", ExpectTitle: "read-before"})

	require.ErrorIs(t, err, errTextMoved, "the title moved")
	assert.Empty(t, f.writes)
}

func TestPullsEdit_ACallThatWritesNothingShowsTheTextsOfAPullRequestOfTheOwnerOnly(t *testing.T) {
	t.Parallel()

	stands := flow.EditResult{Number: 9, Title: "old-title", Body: "edited-by-a-person"}

	for name, tc := range map[string]struct {
		expect string
		fail   []string
		author model.Association
		refuse bool
		want   flow.EditResult
	}{
		"the text moved":                             {expect: "read-before", author: model.AssociationOwner, want: stands},
		"the write failed":                           {fail: []string{"SetBody"}, author: model.AssociationOwner, want: stands},
		"the text moved on a foreign pull request":   {expect: "read-before", author: model.AssociationContributor},
		"the write failed on a foreign pull request": {fail: []string{"SetBody"}, author: model.AssociationContributor},
		"the author is not known":                    {expect: "read-before", fail: []string{"Association"}, author: model.AssociationOwner},
		"the write refused the author":               {refuse: true, author: model.AssociationOwner},
		"one read failed":                            {fail: []string{"Title"}, author: model.AssociationOwner},
		"one read failed and the other text moved":   {expect: "read-before", fail: []string{"Title"}, author: model.AssociationOwner},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newEditForge()
			f.open["bb-1"] = 9
			f.bodies[9], f.titles[9] = "edited-by-a-person", "old-title"
			f.author, f.refuse = tc.author, tc.refuse

			for _, method := range tc.fail {
				f.fail[method] = true
			}

			got, err := openOver(f).Edit(t.Context(), "p", "bb-1", flow.EditRequest{Title: "new-title", Body: "new-body", ExpectBody: tc.expect})

			require.Error(t, err)
			assert.Equal(t, tc.want, got)
			assert.Empty(t, f.writes)
		})
	}
}

func TestPullsEdit_AFailedReadOrListWritesNothing(t *testing.T) {
	t.Parallel()

	for _, failing := range []string{"BranchPulls", "PRBody", "Title", "SetBody"} {
		f := newEditForge()
		f.open["bb-1"] = 9
		f.fail[failing] = true

		_, err := openOver(f).Edit(t.Context(), "p", "bb-1", flow.EditRequest{Title: "t", Body: "b"})

		require.ErrorIs(t, err, errFake, failing)
		assert.Empty(t, f.writes, failing)
	}
}

func TestPullsEdit_AProjectWithNoForgeIsAnError(t *testing.T) {
	t.Parallel()

	p := openOver(newEditForge())
	p.forge = func(model.Project) (forge.Forge, error) { return nil, errFake }

	_, err := p.Edit(t.Context(), "p", "bb-1", flow.EditRequest{Body: "b"})

	require.ErrorIs(t, err, errFake)
}

func TestPullsEdit_AnExpectedTextIsAcceptedWhenThePullRequestHasTheNewTextAlready(t *testing.T) {
	t.Parallel()

	f := newEditForge()
	f.open["bb-1"] = 9
	f.bodies[9], f.titles[9] = "new-body", "new-title"

	got, err := openOver(f).Edit(t.Context(), "p", "bb-1", flow.EditRequest{Title: "new-title", Body: "new-body", ExpectTitle: "old-title", ExpectBody: "old-body"})

	require.NoError(t, err, "the repeat of a call whose write went through is no refusal")
	assert.False(t, got.Changed)
	assert.Equal(t, flow.EditResult{Number: 9, Title: "new-title", Body: "new-body"}, got)
	assert.Empty(t, f.writes)
}
