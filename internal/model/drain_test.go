package model_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/model"
)

var drainedAt = time.Date(2026, time.December, 27, 9, 10, 0, 0, time.UTC)

func TestDrainNote_ALineReadsBackAsTheNote(t *testing.T) {
	t.Parallel()

	for want, note := range map[string]model.DrainNote{
		"2026-12-27T09:10:00Z ana@desk kernel update": {Since: drainedAt, By: "ana@desk", Reason: "kernel update"},
		"2026-12-27T09:10:00Z ana@desk":               {Since: drainedAt, By: "ana@desk"},
	} {
		assert.Equal(t, want, note.Line())
		assert.Equal(t, note, model.ParseDrainNote(note.Line()+"\n"))
	}
}

func TestDrainNote_ALineHoldsNoLineBreakNoControlCharacterAndNoSpaceInTheName(t *testing.T) {
	t.Parallel()

	note := model.DrainNote{Since: drainedAt, By: "Ana Lee\n@desk", Reason: "a\nb\x1b[31m\tc\xff"}

	assert.Equal(t, "2026-12-27T09:10:00Z Ana-Lee-@desk a b[31m c", note.Line())
	assert.Equal(t, "2026-12-27T09:10:00Z unknown", model.DrainNote{Since: drainedAt}.Line())
}

func TestParseDrainNote_ATextOfAPersonIsAReasonWithNoName(t *testing.T) {
	t.Parallel()

	for text, want := range map[string]model.DrainNote{
		"":                               {},
		"\n":                             {},
		"back on Monday\nask ana\n":      {Reason: "back on Monday ask ana"},
		"2026-12-27T09:10:00Z":           {Reason: "2026-12-27T09:10:00Z"},
		"2026-12-27T11:10:00+02:00 ana ": {Since: drainedAt, By: "ana"},
	} {
		assert.Equal(t, want, model.ParseDrainNote(text), text)
	}
}

func TestParseDrainNote_ALongTextIsCutBetweenTwoCharacters(t *testing.T) {
	t.Parallel()

	assert.Equal(t, strings.Repeat("a", 200), model.ParseDrainNote(strings.Repeat("a", 10000)).Reason)
	assert.Equal(t, "a"+strings.Repeat("é", 99), model.ParseDrainNote("a"+strings.Repeat("é", 500)).Reason)
	assert.Len(t, model.ParseDrainNote("2026-12-27T09:10:00Z "+strings.Repeat("b", 500)+" x").By, 100)
}

func TestDrainNote_StringSaysWhoSinceWhenAndWhy(t *testing.T) {
	t.Parallel()

	for want, note := range map[string]model.DrainNote{
		`drained by ana@desk since 2026-12-27 09:10 UTC: "say \"hi\""`: {Since: drainedAt, By: "ana@desk", Reason: `say "hi"`},
		"drained by ana@desk since 2026-12-27 09:10 UTC":               {Since: drainedAt, By: "ana@desk"},
		"drained, with no name on record":                              {},
		`drained, with no name on record: "disk"`:                      {Reason: "disk"},
	} {
		assert.Equal(t, want, note.String())
	}
}
