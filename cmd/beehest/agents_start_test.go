package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestStartOf_TheFillRunsBeforeTheEngineReadsTheFolderAndTheNoteIsTheFillNote(t *testing.T) {
	t.Parallel()

	var calls []string

	fill := func(context.Context) string {
		calls = append(calls, "fill")

		return "the note of the fill"
	}
	prepared := func(context.Context) { calls = append(calls, "prepared") }

	note := startOf(fill, prepared)(t.Context())

	assert.Equal(t, []string{"fill", "prepared"}, calls)
	assert.Equal(t, "the note of the fill", note)
}

func TestStartOf_AStepWithNoFillStillCallsPreparedAndAStepWithNoPreparedRunsOnlyTheFill(t *testing.T) {
	t.Parallel()

	var calls []string

	prepared := func(context.Context) { calls = append(calls, "prepared") }

	assert.Empty(t, startOf(nil, prepared)(t.Context()))
	assert.Equal(t, []string{"prepared"}, calls)

	fill := func(context.Context) string { return "note" }

	assert.Equal(t, "note", startOf(fill, nil)(t.Context()))
	assert.Nil(t, startOf(nil, nil))
}
