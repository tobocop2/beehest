package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/store/trello"
)

func TestDepsOn_TheReaderOfTheEngineNamesTheTrackersWithParentsWhenItRefusesAParentRead(t *testing.T) {
	t.Parallel()

	cards := &commentsOnly{}
	table := newAdapters(nil, nil, nil)
	table.trackers[trello.Tracker] = trackerAdapter{
		registration: trelloTracker(nil).registration,
		build:        func(context.Context, model.Project) (store.Tracker, error) { return cards, nil },
	}
	cfg := config.Config{Projects: map[string]config.Project{"p": {Project: model.Project{Name: "p", Tracker: trello.Tracker}}}}

	deps := depsOn(cfg, flow.Options{StateDir: t.TempDir()}, logins{}, table)

	parent, err := deps.Reader.Parent(t.Context(), "p", "c-1")

	require.ErrorIs(t, err, model.ErrNoParentRead)
	require.ErrorContains(t, err, `Remove the call, or use the "beads", "github", "jira" or "local" tracker`)
	assert.Empty(t, parent)
	assert.Equal(t, 1, cards.closed, "the tracker is closed after the refused read")
}
