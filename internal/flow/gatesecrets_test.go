package flow

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

// gateRecords runs the flow text with the gate result of the harness and returns the recorded steps of the run as one JSON text.
func gateRecords(t *testing.T, h *harness, text string) string {
	t.Helper()

	h.flowIs(t, text)

	_, err := h.engine(t).Run(testItem, testProject)
	require.NoError(t, err)

	records, err := h.client(t, testVersion).Steps(testRun)
	require.NoError(t, err)

	raw, err := json.Marshal(records)
	require.NoError(t, err)

	return string(raw)
}

func TestGateSecrets_TheRecordOfAGreenOrARedGateHoldsNoSecret(t *testing.T) {
	t.Parallel()

	for name, status := range map[string]string{"green": passStatus, "red": failStatus} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			withRunSecrets(h)
			h.gate.results = []GateResult{{
				Passed: status == passStatus, Head: "abc1234", Report: "report " + plantedForge,
				Steps: []GateStep{{Name: "unit", Status: status, Output: "output " + plantedAWS}},
			}}

			raw := gateRecords(t, h, "def main(item):\n    gate(name = \"g\")\n")

			assert.Contains(t, raw, "output [redacted]")
			assert.Contains(t, raw, "report [redacted]")
			assertNoPlanted(t, raw, "the view of the steps")
		})
	}
}

// A size limit can cut the start of a secret away. The rest has no known shape, so the record keeps no end of a secret of the run.
func TestGateSecrets_TheRecordOfAGateHoldsNoEndOfACutSecret(t *testing.T) {
	t.Parallel()

	end := plantedAWS[len(plantedAWS)-18:]

	h := newHarness(t)
	withRunSecrets(h)
	h.gate.results = []GateResult{{
		Head: "abc1234", Report: "cut\n" + end + " report",
		Steps: []GateStep{{Name: "unit", Status: failStatus, Output: end + " output"}},
	}}

	raw := gateRecords(t, h, "def main(item):\n    gate(name = \"g\")\n")

	assert.Contains(t, raw, "[redacted] output")
	assert.Contains(t, raw, "[redacted] report")
	assert.NotContains(t, raw, end)
}

func TestGateSecrets_TheRecordOfAGateProgramHoldsNoEndOfACutSecret(t *testing.T) {
	t.Parallel()

	end := plantedAWS[len(plantedAWS)-18:]

	h := newHarness(t)
	withRunSecrets(h)
	h.commands.reply = func(CommandRequest) (CommandOutput, error) { return CommandOutput{RC: 1, Stdout: end + " said"}, nil }

	raw := gateRecords(t, h, "def main(item):\n    gate(run = [\"check\"], name = \"g\")\n")

	assert.Contains(t, raw, "[redacted] said")
	assert.NotContains(t, raw, end)
}

func TestGateSecrets_TheRecordOfALostGateJobHoldsNoSecret(t *testing.T) {
	t.Parallel()

	h, hosts, _ := lostHarness(t, time.Hour)
	withRunSecrets(h)
	h.gate.err = fmt.Errorf("job job-1: %w: the host said %s", host.ErrLost, plantedForge)
	hosts.proofs = []model.LostProof{{Note: "the link said " + plantedAWS}, {Kind: model.LostStopped}}
	engine := h.engine(t)

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow(lostGateBody)), modeOff())
	require.ErrorContains(t, err, "proof=stopped")

	rows, err := dbos.ListWorkflows(engine.ctx, dbos.WithFilterLoadOutput(true))
	require.NoError(t, err)

	var records []any

	for _, row := range rows {
		steps, err := dbos.GetWorkflowSteps(engine.ctx, row.ID)
		require.NoError(t, err)

		records = append(records, row.Output, steps)
	}

	raw := fmt.Sprintf("%v", records)
	marshaled, err := json.Marshal(records)
	require.NoError(t, err)

	raw += string(marshaled)

	assert.Contains(t, raw, "the link said [redacted]")
	assert.Contains(t, raw, "the host said [redacted]")
	assertNoPlanted(t, raw, "the records of the lost gate job")
}
