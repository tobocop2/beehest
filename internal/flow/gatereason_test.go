package flow

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// unionGate is the program of the gate of joined items in these tests.
const unionGate = "union-gate"

// redProgram makes the program unionGate of the rig fail with output, and every git command run in the repository of the rig.
func (r *batchRig) redProgram(output string) {
	r.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		switch request.Run[0] {
		case gitWord:
			res := r.repo.Run(context.Background(), request.Run[1:])

			return CommandOutput{Stdout: res.Stdout, Stderr: res.Stderr, RC: res.ExitCode}, nil
		case unionGate:
			return CommandOutput{Stdout: output, RC: 1}, nil
		}

		return CommandOutput{}, nil
	}
}

func TestGateReason_ARejectedMemberNamesTheCommandTheCommitAndTheEndOfTheOutput(t *testing.T) {
	t.Parallel()

	rig := libRig(t)
	withRunSecrets(rig.h)
	rig.redProgram("the first line\n" + strings.Repeat("filler ", 1000) + "\nkey " + plantedAWS + "\na ``` fence\nFORBIDME here\nFAIL: boom\n")

	text := `load("@beehest//batch.star", "batch_merge")

def main(item):
    out = batch_merge(name = "b", prs = [struct(item = "1", head = "` + rig.heads["1"] + `", closes = [])], base = "main", repo = "o/r", gate_run = ["` + unionGate + `", "--token=` + plantedAWS + `"], forbid_text = ["FORBIDME"])
    command(name = "report", run = ["report"] + [r.item + ":" + r.reason for r in out.rejected])
`

	require.NoError(t, rig.libWalk(t, text))

	report := rig.libReport(t)
	assert.Contains(t, report, "1:red\n\n", "the reason still starts with the word that a workflow reads")
	assert.Contains(t, report, "The item passed its own gate and review.")
	assert.Regexp(t, `\nCommit: [0-9a-f]{40}\nCommand: union-gate --token=\[redacted\]\n`, report)
	assert.Contains(t, report, "\nFAIL: boom\n````", "the fence is longer than the one that the output holds")
	assert.Contains(t, report, model.KeptNote(1000))
	assert.NotContains(t, report, "the first line")
	assert.Contains(t, report, "[redacted]")
	assert.NotContains(t, report, plantedAWS)
	assert.NotContains(t, report, "FORBIDME")
	assert.Contains(t, report, "Lines left out because they match a rule for public text: 1.")
}

func TestGateReason_StatusShowsTheReasonOfAFailedGate(t *testing.T) {
	t.Parallel()

	failed := false
	progress := progressOf([]StepLine{{Name: "gate:g#1", Passed: &failed, Head: "abc", Failure: "Commit: abc\nCommand: make check"}}, 0, false)

	assert.Contains(t, progress.Notes(), "gate fail at abc; Commit: abc Command: make check")
}

func TestGateReason_TheRecordOfAProjectGateNamesItsStepsAndAGreenOneHasNoFailure(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		result GateResult
		want   string
	}{
		"red": {
			result: GateResult{Head: "abc1234", Report: "the report\n", Steps: []GateStep{{Name: "lint", Status: failStatus}, {Name: "vet", Status: passStatus}, {Name: "unit", Status: failStatus}}},
			want:   `"Commit: abc1234\nCommand: make check\nFailed steps: lint, unit\nThe end of its output:\nthe report"`,
		},
		"red with no head and no output":  {result: GateResult{Steps: []GateStep{{Name: "command", Status: failStatus}}}, want: `"Command: make check"`},
		"red with a secret in the output": {result: GateResult{Report: "key " + plantedAWS}, want: `"Command: make check\nThe end of its output:\nkey [redacted]"`},
		"green":                           {result: GateResult{Passed: true, Head: "abc1234", Report: "the report"}, want: `""`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			withRunSecrets(h)
			h.facts = func(string) model.Project { return model.Project{Gate: "make check"} }
			h.gate.results = []GateResult{tc.result}

			raw := gateRecords(t, h, "def main(item):\n    gate(name = \"g\")\n")

			assert.Contains(t, raw, `"failure":`+tc.want)
		})
	}
}

func TestGateReason_TheLineOfAGateReadsTheFailureOfItsRecord(t *testing.T) {
	t.Parallel()

	outputs := gateOutputs(false, "h1", "t1", "r", []GateStep{{Name: "lint", Status: failStatus}}, nil)
	outputs[failureField] = "Command: make check"

	data, err := json.Marshal(stepResult{Outputs: outputs})
	require.NoError(t, err)

	line := callLine([]dbos.StepInfo{{StepName: "gate:g#1", Output: string(data)}}, "gate:g#1")

	assert.Equal(t, "Command: make check", line.Failure)
}
