package flow

import (
	"context"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// baseReads records the base of each question about a branch.
type baseReads struct {
	*fakeTrees
	bases *[]string
}

func (b baseReads) Holds(_ context.Context, _, _, base, _ string) (bool, error) {
	*b.bases = append(*b.bases, base)

	return true, nil
}

func TestRemoteBranch_AsksWithTheBaseOfTheItemThatItReads(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.trees.heads = headsTip + "\trefs/heads/" + testItem + "\n" + headsTip + "\trefs/heads/13\n" + headsTip + "\trefs/heads/14\n" + headsTip + "\trefs/heads/15\n"
	bases := []string{}
	engine := launchedWith(t, h, func(deps *Deps) { deps.Trees = baseReads{fakeTrees: h.trees, bases: &bases} })
	client := h.client(t, testVersion)
	enqueueRun(t, client, runID("13", 1), ItemInput{Item: "13", Project: testProject, Base: "integration/s1"}, testVersion)
	enqueueRun(t, client, runID("15", 1), "not an item input", testVersion)
	require.NoError(t, dbos.CancelWorkflow(engine.ctx, runID("15", 1)))

	s := &script{e: engine, in: ItemInput{Item: testItem, Project: testProject, Base: "main"}}

	for _, item := range []string{testItem, "13", "14"} {
		require.NoError(t, s.fillBranch(t.Context(), item, &model.RemoteBranch{Branch: model.ItemBranch(item)}), item)
	}

	assert.Equal(t, []string{"main", "integration/s1", ""}, bases, "its own item, an item with a run of another base, an item with no run")

	require.Error(t, s.fillBranch(t.Context(), "15", &model.RemoteBranch{Branch: model.ItemBranch("15")}))

	whole := engine.ctx
	engine.ctx = &failingRead{Context: whole, at: 1}
	err := s.fillBranch(t.Context(), "14", &model.RemoteBranch{Branch: model.ItemBranch("14")})
	engine.ctx = whole

	require.ErrorContains(t, err, "list the runs of item 14")
}
