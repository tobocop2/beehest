package flow

import (
	"bytes"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSweepOne_AnUnreadableStoreIsLoggedAndTheMarkStays(t *testing.T) {
	t.Parallel()

	var logged bytes.Buffer

	harness := newHarness(t)
	cancelAndStop(t, harness, testItem)

	engine, err := NewEngine(t.Context(), harness.opts, harness.deps())
	require.NoError(t, err)
	require.NoError(t, engine.Shutdown(t.Context()))

	engine.logger = newLogger(&logged, runRedactor(nil))
	engine.sweepOne(t.Context(), &attempt{id: testRun, in: ItemInput{Item: testItem, Project: testProject}}, true)

	assert.Contains(t, logged.String(), "cannot read a canceled run")
	assert.True(t, markedOn(t, harness.client(t, testVersion).flow, testRun), "the mark stays for the next start")
}

func TestStartOf_IsTheCreationTimeOfTheRunWithThatID(t *testing.T) {
	t.Parallel()

	created := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	rows := []dbos.WorkflowStatus{{ID: "item-12-r1", CreatedAt: created.Add(-time.Hour)}, {ID: "item-12-r2", CreatedAt: created}}

	assert.Equal(t, created, startOf(rows, "item-12-r2"), "a row has the id")
	assert.True(t, startOf(rows, "item-12-r3").IsZero(), "no row has the id")
}
