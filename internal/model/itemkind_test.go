package model_test

import (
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
