package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

func TestSpend_AnAgentStepWhoseStartWriteDoesNotReturnEndsWithAnErrorAndStartsNoAgent(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
		t.Helper()

		rig := newAgentRig(t)
		rig.h.opts.Database = database
		started := false
		rig.h.agents.result = func(AgentRequest) agent.Result {
			started = true

			return agent.Result{}
		}
		engine := rig.h.engine(t)

		block := `UPDATE spend SET cost = cost`
		if database.Postgres() {
			block = `LOCK TABLE spend IN EXCLUSIVE MODE`
		}

		tx, err := engine.ledger.DB().BeginTx(t.Context(), nil)
		require.NoError(t, err)

		defer func() { assert.NoError(t, tx.Rollback()) }()

		_, err = tx.ExecContext(t.Context(), block)
		require.NoError(t, err)

		_, err = engine.RunFile(testItem, testProject, flowFile(t, costFlow, "x"), RunSandbox(rig.sandbox))

		require.ErrorContains(t, err, "record the agent call")
		assert.False(t, started)
	})
}
