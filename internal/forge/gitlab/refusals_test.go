package gitlab_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

func TestStackID_IsEmptyForAMergeRequestThatExists(t *testing.T) {
	t.Parallel()

	got, err := newForge(t, sevenRun()).StackID(t.Context(), 7)
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestStackID_ANumberThatGitLabDoesNotKnowIsAnError(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.fail(notFound, mrPath)

	_, err := newForge(t, run).StackID(t.Context(), 7)
	require.ErrorContains(t, err, "cannot read pull request 7")
}

func TestExistingReview_AndOverlap_AreRefusedAsNotServed(t *testing.T) {
	t.Parallel()

	f := newForge(t, &fakeGlab{})

	_, err := f.ExistingReview(t.Context(), 7)

	var refused *forge.Error

	require.ErrorAs(t, err, &refused)
	assert.Contains(t, err.Error(), "not available on GitLab")

	_, err = f.Overlap(t.Context(), model.OverlapRequest{})
	require.ErrorAs(t, err, &refused)
	assert.Contains(t, err.Error(), "not available on GitLab")
}

func TestItem_ReturnsTheDeclaredFieldsOfAMergeRequest(t *testing.T) {
	t.Parallel()

	got, err := newForge(t, sevenRun()).Item(t.Context(), 7)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"branch": "feat", "head_sha": commitA, "pr": "7", "author": "alice"}, got)

	failed := &fakeGlab{}
	failed.fail(notFound, mrPath)

	_, err = newForge(t, failed).Item(t.Context(), 7)
	require.Error(t, err)
}
