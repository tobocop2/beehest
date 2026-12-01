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

func TestDepsOn_TheReaderOfTheEngineNamesEveryTrackerWithAReaderAndNoOtherWhenItRefusesARead(t *testing.T) {
	t.Parallel()

	cards := &fakeTracker{}
	table := newAdapters(nil, nil, nil)
	table.trackers["cards"] = trackerAdapter{
		registration: registration{Entry: config.Entry{NoReader: true}},
		build:        func(context.Context, model.Project) (store.Tracker, error) { return cards, nil },
	}
	cfg := config.Config{Projects: map[string]config.Project{"p": {Project: model.Project{Name: "p", Tracker: "cards"}}}}

	deps := depsOn(cfg, flow.Options{StateDir: t.TempDir()}, logins{}, table)

	_, err := deps.Reader.Comments(t.Context(), "p", "c-1")

	require.EqualError(t, err, `project p: the tracker "cards" cannot read comments or parents. Use the "beads", "github", "jira", "local" or "trello" tracker for a workflow that calls item_read`)
}

func TestDepsOn_ATrackerThatTheTableRegistersWithAReaderIsNamedByEveryRefusalOfItemRead(t *testing.T) {
	t.Parallel()

	table := newAdapters(nil, nil, nil)
	table.trackers["cards"] = trackerAdapter{
		registration: registration{Entry: config.Entry{}},
		build:        func(context.Context, model.Project) (store.Tracker, error) { return &commentsOnly{}, nil },
	}
	table.trackers["blind"] = trackerAdapter{
		registration: registration{Entry: config.Entry{NoReader: true}},
		build:        func(context.Context, model.Project) (store.Tracker, error) { return &fakeTracker{}, nil },
	}
	cfg := config.Config{Projects: map[string]config.Project{"p": {Project: model.Project{Name: "p", Tracker: "blind"}}}}

	deps := depsOn(cfg, flow.Options{StateDir: t.TempDir()}, logins{}, table)

	assert.Contains(t, table.registry().TrackersWithReaders(), "cards", "the refusal of the config offers the tracker that can read")
	assert.NotContains(t, table.registry().TrackersWithReaders(), "blind")
	assert.Contains(t, deps.ReaderTrackers, "cards", "the refusal of a build with no reader offers the tracker that can read")
	assert.NotContains(t, deps.ReaderTrackers, "blind")

	_, err := deps.Reader.Comments(t.Context(), "p", "c-1")

	require.ErrorContains(t, err, `Use the "beads", "cards", "github", "jira", "local" or "trello" tracker`)
}
