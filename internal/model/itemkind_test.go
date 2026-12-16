package model_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/model"
)

func TestValidItemID_TheShapeOfANumberAndOfAPrefixedId(t *testing.T) {
	t.Parallel()

	for _, item := range []string{"2021", "0", "proj-a1b.2", "a-b", "A_1-x_y.z-9"} {
		assert.True(t, model.ValidItemID(item), item)
	}

	for _, item := range []string{"", "abc", "-x", "a-", "12a", "a b-c", "a-b c", "a/b-c", "٣", "_a-b", "a.b-c", "é-b"} {
		assert.False(t, model.ValidItemID(item), item)
	}
}

func TestIsRoundItem_ARoundIdHoldsTheSlashesOfItsBase(t *testing.T) {
	t.Parallel()

	for _, item := range []string{"round/main", "round/integration/s1", "round/integration/r1.2_x-y"} {
		assert.True(t, model.IsRoundItem(item), item)
		assert.True(t, model.ValidItemID(item), item)
	}
}

func TestIsRoundItem_AMalformedRoundIdIsNoItem(t *testing.T) {
	t.Parallel()

	for _, item := range []string{"round/", "round//s1", "round/s1/", "round/../x", "round/./x", "round/a b", "round/a:b", "round", "Round/x", "round/-x", "round/a!", "round/a/b b", "round/ab!", "round/é", "12", "bb-1"} {
		assert.False(t, model.IsRoundItem(item), item)
	}

	for _, item := range []string{"round/", "round/a b", "round"} {
		assert.False(t, model.ValidItemID(item), item)
	}
}

func TestRoundBase_ReturnsTheBaseOfARoundIdAndNothingForAnyOtherItem(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		base  string
		round bool
	}{
		"round/main": {"main", true}, "round/integration/s1": {"integration/s1", true},
		"12": {"", false}, "bb-1": {"", false}, "round/": {"", false}, "round/a b": {"", false},
		"round/stream/a/b": {"stream/a/b", true}, "xstream/a/b": {"", false}, "stream/a/stream/b/x": {"stream/b/x", true},
	}
	for item, want := range tests {
		base, round := model.RoundBase(item)

		assert.Equal(t, want.base, base, item)
		assert.Equal(t, want.round, round, item)
	}
}

func TestRoundItem_IsTheRoundIdWhoseBaseRoundBaseReadsBack(t *testing.T) {
	t.Parallel()

	item := model.RoundItem("integration/s1")
	assert.Equal(t, "round/integration/s1", item)

	base, round := model.RoundBase(item)
	assert.True(t, round)
	assert.Equal(t, "integration/s1", base)
}

func TestItemID_TheShapeTheEngineAcceptsIsTheShapeOfEveryTrackerId(t *testing.T) {
	t.Parallel()

	good := map[string]string{
		"a github number": "412", "a beads id": "bd-x7", "a jira key": "PROJ-123", "a trello card": "tr-5f3a",
		"a local slug": "fix-login", "a round item": "round/integration/r3",
	}
	for name, id := range good {
		assert.True(t, model.ValidItemID(id), name)
	}

	bad := map[string]string{
		"a space": "a b", "a parent folder": "../x", "an empty text": "", "a leading dash": "-x", "a slash": "x/y", "a bare word": "abc",
		"a dash and a space after it": "a-b c", "a dash and a slash after it": "a-b/c", "a dash and a non-ASCII letter": "a-é", "a dash and nothing after it": "a-",
		"a dash and a colon after it": "a-b:c", "a dot in the prefix": "a.b-c", "a leading underscore": "_a-b",
	}
	for name, id := range bad {
		assert.False(t, model.ValidItemID(id), name)
		assert.Equal(t, `"`+id+`": use an item id such as 12 or fix-login`, model.BadItemSentence(id), name)
	}
}

func TestStreamParts_ReadsTheStreamAndTheBaseOfAStreamItem(t *testing.T) {
	t.Parallel()

	name, base, ok := model.StreamParts("stream/land/integration/r1")
	assert.True(t, ok)
	assert.Equal(t, "land", name)
	assert.Equal(t, "integration/r1", base)
	assert.Equal(t, "stream/land/integration/r1", model.StreamItem(name, base), "StreamItem is the inverse of StreamParts")

	for _, item := range []string{"", "round/integration/r1", "stream", "stream/", "stream/land", "stream/land/", "stream//x", "stream/-a/x", "stream/a b/x", "stream/a:b/x", "stream/land/../x", "stream/land/a b", "stream/" + strings.Repeat("a", 33) + "/x"} {
		_, _, parsed := model.StreamParts(item)
		assert.False(t, parsed, item)
	}

	_, _, ok = model.StreamParts("stream/" + strings.Repeat("a", 32) + "/x")
	assert.True(t, ok, "a name of 32 characters is the longest")
}

func TestStreamParts_TheMarkerMustStartTheIdAndAMarkerInsideTheBaseStaysPartOfTheBase(t *testing.T) {
	t.Parallel()

	for _, item := range []string{"xstream/a/b", "round/stream/a/b", "stream-x/a/b", "streams/a/b", "STREAM/a/b", " stream/a/b"} {
		_, _, parsed := model.StreamParts(item)
		assert.False(t, parsed, item)
	}

	name, base, ok := model.StreamParts("stream/a/stream/b/x")
	assert.True(t, ok)
	assert.Equal(t, "a", name)
	assert.Equal(t, "stream/b/x", base, "the first marker is the marker and the second is part of the base")
}

func TestValidStreamName_LettersDigitsDashAndUnderscoreStartingWithALetterOrADigit(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"land", "a", "9x", "a-b_c", "A1"} {
		assert.True(t, model.ValidStreamName(name), name)
	}

	for _, name := range []string{"", "-a", "_a", "a/b", "a:b", "a b", "é", strings.Repeat("a", 33)} {
		assert.False(t, model.ValidStreamName(name), name)
	}
}

func TestRoundBase_ReadsTheBaseOfAStreamItemAndTheIdIsAnItemId(t *testing.T) {
	t.Parallel()

	base, ok := model.RoundBase("stream/land/integration/r1")
	assert.True(t, ok)
	assert.Equal(t, "integration/r1", base)
	assert.True(t, model.IsRoundItem("stream/land/integration/r1"))
	assert.True(t, model.ValidItemID("stream/land/integration/r1"))
	assert.False(t, model.ValidItemID("stream/land"), "a stream item with no base is no item")
	assert.False(t, model.IsRoundItem("stream/land"))
}

func TestRoundKey_IsTheBaseOfARoundAndTheStreamAndBaseOfAStreamRound(t *testing.T) {
	t.Parallel()

	key, ok := model.RoundKey("round/integration/r1")
	assert.True(t, ok)
	assert.Equal(t, "integration/r1", key)

	key, ok = model.RoundKey("stream/land/integration/r1")
	assert.True(t, ok)
	assert.Equal(t, "land:integration/r1", key)
	assert.Equal(t, key, model.StreamKey("land", "integration/r1"))

	_, ok = model.RoundKey("12")
	assert.False(t, ok)

	key, ok = model.RoundKey("round/stream/a/b")
	assert.True(t, ok)
	assert.Equal(t, "stream/a/b", key, "a round on a base named stream/a/b has no stream")

	other, _ := model.RoundKey("stream/build/integration/r1")
	assert.NotEqual(t, key, other, "two streams on one base have two keys")
}

func TestKeyItem_NamesTheItemOfAKeyAndKeyArgsTheCommandArguments(t *testing.T) {
	t.Parallel()

	for item, args := range map[string]string{"round/integration/r1": "integration/r1", "stream/land/integration/r1": "integration/r1 --stream land"} {
		key, _ := model.RoundKey(item)

		assert.Equal(t, item, model.KeyItem(key))
		assert.Equal(t, args, model.KeyArgs(key))
	}

	stream, base := model.SplitKey("land:integration/r1")
	assert.Equal(t, "land", stream)
	assert.Equal(t, "integration/r1", base)

	stream, base = model.SplitKey("integration/r1")
	assert.Empty(t, stream)
	assert.Equal(t, "integration/r1", base)
}
