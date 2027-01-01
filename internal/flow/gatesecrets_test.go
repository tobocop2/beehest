package flow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	gatepkg "github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

// gateRecords runs the flow text with the gate result of the harness and returns what the store holds after it: the view of the steps of the run,
// and the output and the steps of every workflow.
func gateRecords(t *testing.T, h *harness, text string) string {
	t.Helper()

	h.flowIs(t, text)
	engine := h.engine(t)

	_, err := engine.Run(testItem, testProject)
	require.NoError(t, err)

	view, err := h.client(t, testVersion).Steps(testRun)
	require.NoError(t, err)

	raw, err := json.Marshal(view)
	require.NoError(t, err)

	return string(raw) + storedRecords(t, engine)
}

// storedRecords returns the output and the recorded steps of every workflow of the engine as one text.
func storedRecords(t *testing.T, engine *Engine) string {
	t.Helper()

	rows, err := dbos.ListWorkflows(engine.ctx, dbos.WithFilterLoadOutput(true))
	require.NoError(t, err)

	var records []any

	for _, row := range rows {
		steps, err := dbos.GetWorkflowSteps(engine.ctx, row.ID)
		require.NoError(t, err)

		records = append(records, row.Output, steps)
	}

	raw, err := json.Marshal(records)
	require.NoError(t, err)

	return fmt.Sprintf("%v", records) + string(raw)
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
		Head: "abc1234", Report: model.CutNote + end + " report",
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

	raw := storedRecords(t, engine)

	assert.Contains(t, raw, "the link said [redacted]")
	assert.Contains(t, raw, "the host said [redacted]")
	assertNoPlanted(t, raw, "the records of the lost gate job")
}

// loggedHost is a build host whose job succeeded and left log.
type loggedHost struct {
	gatepkg.Remote

	log string
}

func (loggedHost) Wait(context.Context, model.JobID) (model.JobState, error) {
	return model.JobSucceeded, nil
}

func (h loggedHost) Log(context.Context, model.JobID) (string, error) { return h.log, nil }

func (loggedHost) LogPath(context.Context, model.JobID) (string, error) { return "/work/7.log", nil }

// greenHostResult is the result that the gate reads from the log of a succeeded job on a build host.
func greenHostResult(t *testing.T, log string) GateResult {
	t.Helper()

	clean := func(context.Context, string) (gatepkg.State, error) {
		return gatepkg.State{Head: "abc1234", Clean: true}, nil
	}
	hosts := func(model.Project) (gatepkg.Remote, error) { return loggedHost{log: log}, nil }
	project := model.Project{Name: "demo", Gate: "check", BuildHost: "box"}

	read, err := gatepkg.New(nil, clean, hosts).Run(t.Context(), gatepkg.Request{Project: project, Dir: "/repo", Resume: "7", ResumeHead: "abc1234"})
	require.NoError(t, err)
	require.True(t, read.Passed)

	result := GateResult{Passed: read.Passed, Head: read.Head, Report: read.Report}
	for _, step := range read.Steps {
		result.Steps = append(result.Steps, GateStep{Name: step.Name, Status: string(step.Status), Output: step.Output})
	}

	return result
}

func TestGateSecrets_ASecretInTheLogOfAGreenHostGateDoesNotReachTheRecord(t *testing.T) {
	t.Parallel()

	end := plantedAWS[len(plantedAWS)-18:]

	for name, test := range map[string]struct{ output, kept string }{
		"on one long line":      {output: "key " + plantedAWS + strings.Repeat(" pad", 500), kept: "key [redacted] pad"},
		"across the cut of log": {output: end + " after", kept: "[redacted] after"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			withRunSecrets(h)
			h.gate.results = []GateResult{greenHostResult(t, test.output+"\nbeehest-gate-step command rc=0\n")}

			raw := gateRecords(t, h, "def main(item):\n    gate(name = \"g\")\n")

			assert.Contains(t, raw, test.kept)
			assert.NotContains(t, raw, end)
		})
	}
}
