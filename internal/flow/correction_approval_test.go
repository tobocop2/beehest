package flow

import (
	"encoding/json"
	"errors"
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

	var problems []error

	rig.h.agents.result = func(request AgentRequest) agent.Result {
		result := written(request)

		if reviews++; reviews == 1 {
			problems = append(problems, rig.setOpen(promptOutput(request.Prompt), []string{}))
		}

		if request.Lost != nil {
			// An agent that does what the text says, with nothing to report.
			text := ""
			if strings.Contains(request.Lost.Continue, "write [] for an empty list") {
				text = "[]"
			}

			problems = append(problems, rig.setOpen(promptOutput(request.Prompt), text))
		}

		return result
	}

	_, err := rig.h.engine(t).RunFile(testItem, testProject, file, modeOff())

	require.NoError(t, err)
	require.NoError(t, errors.Join(problems...))
	// The scoped review, its correction and the full review: no fix starts.
	assert.Equal(t, []string{"opus", "opus", "opus"}, rig.models())
}

// setOpen sets the output open of the output file at path. The fake agent calls it, so it returns the error to the test.
func (rig *agentRig) setOpen(path string, value any) error {
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return err
	}

	outputs := map[string]any{}
	if err := json.Unmarshal(raw, &outputs); err != nil {
		return err
	}

	outputs["open"] = value

	text, err := json.Marshal(outputs)
	rig.put(path, string(text))

	return err
}
