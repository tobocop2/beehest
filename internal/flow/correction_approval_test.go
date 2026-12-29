package flow

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// The review of the library writes `"open": []` for nothing open, is refused, and follows the refusal word for word. The approval stays an approval.
func TestCorrection_AnApprovalStaysAnApprovalWhenTheAgentFollowsTheRefusal(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	require.NoError(t, os.WriteFile(file, []byte(libraryLoop(rig.head, `, follow_ups = "forbid"`)), 0o600))

	written := rig.h.agents.result
	reviews := 0

	rig.h.agents.result = func(request AgentRequest) agent.Result {
		result := written(request)

		if reviews++; reviews == 1 {
			rig.setOpen(t, promptOutput(request.Prompt), []string{})
		}

		if request.Lost != nil {
			// An agent that does what the text says, with nothing to report.
			text := ""
			if strings.Contains(request.Lost.Continue, "write [] for an empty list") {
				text = "[]"
			}

			rig.setOpen(t, promptOutput(request.Prompt), text)
		}

		return result
	}

	_, err := rig.h.engine(t).RunFile(testItem, testProject, file, modeOff())

	require.NoError(t, err)
	// The scoped review, its correction and the full review: no fix starts.
	assert.Equal(t, []string{"opus", "opus", "opus"}, rig.models())
}

// setOpen sets the output open of the output file at path.
func (rig *agentRig) setOpen(t *testing.T, path string, value any) {
	raw, err := os.ReadFile(filepath.Clean(path))
	if !assert.NoError(t, err) {
		return
	}

	outputs := map[string]any{}
	assert.NoError(t, json.Unmarshal(raw, &outputs))

	outputs["open"] = value
	text, err := json.Marshal(outputs)
	assert.NoError(t, err)

	rig.put(path, string(text))
}
