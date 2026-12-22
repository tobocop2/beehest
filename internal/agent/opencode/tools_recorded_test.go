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

func TestRecorded_OpenCodeOffersTheEditAndSubagentToolsOnlyToAStepThatMayUseThem(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("testdata/tools.jsonl")
	require.NoError(t, err)

	offers := map[string]int{}

	for line := range strings.Lines(string(raw)) {
		var run struct {
			Version   string   `json:"version"`
			Edits     bool     `json:"edits"`
			Subagents bool     `json:"subagents"`
			Config    string   `json:"config"`
			Tools     []string `json:"tools"`
		}

		require.NoError(t, json.Unmarshal([]byte(line), &run))

		launch := opencode.New().Plain(agent.LaunchInput{RunDir: "/run", Edits: run.Edits, Subagents: run.Subagents})

		assert.Equal(t, run.Config, launch.Env["OPENCODE_CONFIG_CONTENT"], "the launch gives another config than the recorded run had: record again")
		assert.Equal(t, run.Edits, slices.Contains(run.Tools, "edit"))
		assert.Equal(t, run.Edits, slices.Contains(run.Tools, "write"))
		assert.Equal(t, run.Subagents, slices.Contains(run.Tools, "task") || slices.Contains(run.Tools, "subagent"))

		offers[run.Version]++
	}

	assert.Equal(t, map[string]int{"1.19.5": 3, "2.2.5": 3, "2.5.1": 3, "2.6.6": 3}, offers, "each version holds a default run, one with no edits and one with subagents")
}
