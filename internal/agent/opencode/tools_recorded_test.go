package opencode_test

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/opencode"
)

func TestRecorded_OpenCodeOffersTheEditToolsOnlyToAStepThatMayEdit(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("testdata/tools.jsonl")
	require.NoError(t, err)

	offers := map[string]int{}

	for line := range strings.Lines(string(raw)) {
		var run struct {
			Version string   `json:"version"`
			Edits   bool     `json:"edits"`
			Config  string   `json:"config"`
			Tools   []string `json:"tools"`
		}

		require.NoError(t, json.Unmarshal([]byte(line), &run))

		launch := opencode.New().Plain(agent.LaunchInput{RunDir: "/run", Edits: run.Edits})

		assert.Equal(t, run.Config, launch.Env["OPENCODE_CONFIG_CONTENT"], "the launch gives another config than the recorded run had: record again")
		assert.Equal(t, run.Edits, slices.Contains(run.Tools, "edit"))
		assert.Equal(t, run.Edits, slices.Contains(run.Tools, "write"))
		assert.Equal(t, run.Edits, slices.Contains(run.Tools, "task") || slices.Contains(run.Tools, "subagent"), "a step with no edits has no subagent tool")

		offers[run.Version]++
	}

	assert.Equal(t, map[string]int{"1.19.5": 2, "2.2.5": 2, "2.5.1": 2, "2.6.6": 2}, offers, "each version holds a run that may edit and one that may not")
}
