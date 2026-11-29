package gitlab_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

func TestRead_AFailureThatPrintsNoStatusIsStillAnError(t *testing.T) {
	t.Parallel()

	silent := &fakeGlab{}
	silent.fail("", projectOnly)

	_, err := newForge(t, silent).DefaultBranch(t.Context())
	require.ErrorContains(t, err, "cannot read the default branch")

	blank := &fakeGlab{}
	blank.fail("\n   \nglab: 502 Bad Gateway\nmore", projectOnly)

	_, err = newForge(t, blank).DefaultBranch(t.Context())

	var refused *forge.Error

	require.ErrorAs(t, err, &refused)
	assert.Equal(t, "glab: 502 Bad Gateway", refused.Detail)
}

func TestRead_AnAnswerThatIsNotJSONIsARefusalWithTheDecodeDetail(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on("not json", projectOnly)

	_, err := newForge(t, run).DefaultBranch(t.Context())

	var refused *forge.Error

	require.ErrorAs(t, err, &refused)
	assert.NotEmpty(t, refused.Detail)
}

func TestReadAll_JoinsThePagesThatGlabPrintsOneAfterTheOther(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`[{"iid":1,"author":{"username":"alice"}}][{"iid":2,"author":{"username":"alice"}}][]`, "/merge_requests?")

	got, err := newForge(t, run).Search(t.Context(), model.SearchRequest{Kind: model.SearchPulls, Involves: "alice"})
	require.NoError(t, err)
	assert.Equal(t, []int{1, 2}, got)
}

func TestReadAll_APageThatIsNotAnArrayIsAnError(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`{"message":"no"}`, "/merge_requests?")

	_, err := newForge(t, run).Search(t.Context(), model.SearchRequest{Kind: model.SearchPulls, Involves: "alice"})
	require.ErrorContains(t, err, "cannot search")
}
