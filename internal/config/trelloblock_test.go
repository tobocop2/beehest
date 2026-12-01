package config_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
)

// cardRegistry returns the tests registry with the tracker "cards", which keeps its items on a board and has no parent link. Its block has four required keys.
func cardRegistry() config.Adapters {
	registered := registry()
	registered.Trackers["cards"] = &config.Entry{
		NoParents: true,
		Block: &config.Block{Name: "cardbook", Args: []config.Arg{
			{Key: "board"}, {Key: "closed_list"}, {Key: "key_file"}, {Key: "token_file"},
		}},
	}

	return registered
}

const cardBlock = `cardbook = cardbook(board = "b1", closed_list = "Done", key_file = "~/k", token_file = "~/t")`

func TestLoad_ATrelloProjectNeedsItsBlock(t *testing.T) {
	t.Parallel()

	_, problems := loadWith(t, cardRegistry(), call(`source = "/srv/repo", tracker = "cards", `+blockTail))

	require.Len(t, problems, 1)
	assert.Contains(t, problems[0].Error(), "the tracker `cards` needs the `cardbook` block. Write cardbook(board = ..., closed_list = ..., key_file = ..., token_file = ...).")

	project, problems := loadWith(t, cardRegistry(), call(`source = "/srv/repo", tracker = "cards", `+cardBlock+`, `+blockTail))

	require.Empty(t, problems)
	closed, given := project.Blocks["cardbook"].Text("closed_list")
	assert.True(t, given)
	assert.Equal(t, "Done", closed)
}

func TestLoad_ATrelloBlockWithNoClosedListIsRefused(t *testing.T) {
	t.Parallel()

	_, problems := loadWith(t, cardRegistry(), call(`source = "/srv/repo", tracker = "cards", cardbook = cardbook(board = "b1", key_file = "~/k", token_file = "~/t"), `+blockTail))

	require.Len(t, problems, 1)
	assert.Contains(t, problems[0].Error(), "closed_list")
}

func TestTrackersWithParents_ListsTheSortedNamesOfTheTrackersThatHaveParents(t *testing.T) {
	t.Parallel()

	registered := cardRegistry()
	registered.Trackers["aaa"] = &config.Entry{}
	registered.Trackers["nil"] = nil

	names := registered.TrackersWithParents()

	assert.NotContains(t, names, "cards")
	assert.NotContains(t, names, "nil")
	assert.Equal(t, "aaa", names[0])
	assert.Contains(t, names, "local")
	assert.IsIncreasing(t, names)
}

func TestTrackersWithReaders_ListsTheSortedNamesOfTheTrackersThatCanRead(t *testing.T) {
	t.Parallel()

	registered := cardRegistry()
	registered.Trackers["aaa"] = &config.Entry{}
	registered.Trackers["blind"] = &config.Entry{NoReader: true}
	registered.Trackers["nil"] = nil

	names := registered.TrackersWithReaders()

	assert.NotContains(t, names, "blind")
	assert.NotContains(t, names, "nil")
	assert.Equal(t, "aaa", names[0])
	assert.Contains(t, names, "cards")
	assert.Contains(t, names, "local")
	assert.IsIncreasing(t, names)
}

func TestTrackerHasNoParents_IsTrueOnlyForAnEntryThatSaysSo(t *testing.T) {
	t.Parallel()

	registered := cardRegistry()

	assert.True(t, registered.TrackerHasNoParents("cards"))
	assert.False(t, registered.TrackerHasNoParents("local"))
	assert.False(t, registered.TrackerHasNoParents(model.TrackerName("unregistered")))
}
