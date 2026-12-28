package flow

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/ledger"
)

func TestEngine_UsesOfAListsTheEndedCallsOfALoginFromTheLedger(t *testing.T) {
	t.Parallel()

	engine := newAgentRig(t).h.opened(t)
	started := time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC)

	for _, call := range []ledger.Call{
		{ID: "u1", Tree: "t", Run: "r", Step: 1, Item: testItem, Name: "agent:fix#1", Login: "oc-1", At: started},
		{ID: "u2", Tree: "t", Run: "r", Step: 2, Item: testItem, Name: "agent:fix#2", Login: "oc-2", At: started},
	} {
		require.NoError(t, engine.ledger.StartCall(t.Context(), call))
		require.NoError(t, engine.ledger.EndCall(t.Context(), call.ID, "s", sql.NullFloat64{Float64: 0.25, Valid: true}))
	}

	uses, err := engine.UsesOf(t.Context(), "oc-1", started.Add(-time.Hour))

	require.NoError(t, err)
	require.Len(t, uses, 1, "only the login that is asked for")
	assert.True(t, uses[0].At.Equal(started))
	assert.InDelta(t, 0.25, uses[0].Cost, 1e-9)
}

func TestEngine_UsesOfAnAgentCallThatRanOnARunnerIsListedUnderIt(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.reply("", exited)

	engine := rig.h.engine(t)
	_, err := engine.RunFile(testItem, testProject, flowFile(t, "def main(item):\n    agent(name = \"c0\", prompt = \"prompts/a.md\", model = \"m\", runner = \"oc-go\")\n", "Do the work.\n"), RunSandbox(rig.sandbox))
	require.NoError(t, err)

	uses, err := engine.UsesOf(t.Context(), "oc-go", time.Time{})

	require.NoError(t, err)
	assert.Len(t, uses, 1)
}

func TestEngine_UsesOfAReadThatFailsReturnsTheErrorAndNoUses(t *testing.T) {
	t.Parallel()

	engine := newAgentRig(t).h.opened(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	uses, err := engine.UsesOf(ctx, "oc-1", time.Time{})

	require.ErrorContains(t, err, "list the calls of the login oc-1 in the ledger")
	assert.Empty(t, uses)
}
