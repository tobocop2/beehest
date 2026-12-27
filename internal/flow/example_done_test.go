package flow

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// These tests run examples/remediation/workflow.star unchanged, with the real pipeline and fake agents, as every test of the round rig does.

func TestExampleDone_ARoundWithNoIntegrationPullRequestMergesOneItemInTheFirstPassAndClosesItsIssueWithNoGhCall(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1")
	rig.setRound("integration_pr", json.Number("0"))

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []string{"1"}, rig.merger.landed(), "the first pass lands the approved head of the item")
	assert.Equal(t, []string{testProject + "|1|closed"}, closedOf(rig.writer))
	require.Len(t, notesWithKey(rig.writer, "merged"), 1)

	// The comment comes before the status, and both come from the tracker builtins.
	joined := strings.Join(stepNames(t, rig.last), " ")
	assert.Less(t, strings.Index(joined, "item_comment:merged-1#"), strings.Index(joined, "item_status:closed-1#"), "the comment is on the issue before the issue closes")
	assert.Empty(t, commandsNamed(rig, "gh"), "no command of the run calls gh")

	for _, request := range rig.h.agents.seen() {
		assert.NotContains(t, request.Prompt, "gh issue", "no agent is asked to close the issue")
	}
}

func TestRound_APassCanceledAfterItsSpawnAndResumedSpawnsNothingAgain(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1")
	base := rig.roundBaseOf(t)
	pass := passID(base, 1, 1)

	var (
		once   sync.Once
		engine *Engine
	)

	// The child runs its first agent after pass 1 recorded the spawn. The kill is a cancel of pass 1 at that point.
	inner := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		once.Do(func() {
			if err := dbos.CancelWorkflow(engine.ctx, pass); err != nil {
				t.Error(err)
			}

			rig.h.tick(t)
		})

		return inner(request)
	}

	engine = rig.engine(t)
	rig.last = engine

	chain := rig.followRoundItem(t, engine)
	require.NoError(t, chain.err)
	require.Equal(t, runCancelled, stateOfRun(t, rig.h.client(t, testVersion), pass), "the cancel ends pass 1, and the chain stops there")

	handle, err := dbos.ResumeWorkflow[ItemResult](engine.ctx, pass)
	require.NoError(t, err)

	require.NoError(t, waitOn(t, passWait(engine.ctx, handle)).err)

	client := rig.h.client(t, testVersion)
	rig.awaitChain(t, client, &answering{}, base)

	_, err = rig.lastResult(engine, roundChain{passes: passRunsOf(t, client, base)})
	require.NoError(t, err)

	spawns := 0

	for _, name := range stepNames(t, engine) {
		if strings.HasPrefix(name, "spawn:") {
			spawns++
		}
	}

	assert.Equal(t, 1, spawns, "the resumed pass reads the recorded spawn and starts no second child")
	assert.Equal(t, 1, planRuns(rig), "the child of the item ran its plan once")
	assert.Equal(t, []string{"1"}, rig.merger.landed(), "the item landed once")
}

// planRuns counts the plan agents that the fake agents ran.
func planRuns(rig *roundRig) int {
	count := 0

	for _, request := range rig.h.agents.seen() {
		if request.Model == "opus" && request.Resume == "" && !strings.Contains(request.Prompt, reviewMarker) {
			count++
		}
	}

	return count
}
