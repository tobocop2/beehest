package beads_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBeadsItemList_NamesThePersonThatHoldsATask(t *testing.T) {
	t.Parallel()

	bd, run := newBeads(t)
	run.Plan(toJSON(t, []any{
		task("p-1", "free", 2, nil),
		task("p-2", "held", 0, map[string]any{"assignee": "bob"}),
	}), "ready")

	items, err := bd.ItemList(context.Background(), "")
	require.NoError(t, err)
	require.Len(t, items, 2)

	got := map[string]string{}
	for _, item := range items {
		got[item.ID] = item.HeldBy
	}

	assert.Equal(t, map[string]string{"p-1": "", "p-2": "bob"}, got, "bd names no account, so each assignee is another person until own logins say otherwise")
}
