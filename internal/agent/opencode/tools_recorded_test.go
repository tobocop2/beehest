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

func TestRecorded_OpenCode2xOffersTheEditToolsOnlyToAStepThatMayEdit(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("testdata/tools-2x.jsonl")
	require.NoError(t, err)

	offers := map[bool]bool{}

	for line := range strings.Lines(string(raw)) {
		var run struct {
			Edits  bool     `json:"edits"`
			Config string   `json:"config"`
			Tools  []string `json:"tools"`
		}

		require.NoError(t, json.Unmarshal([]byte(line), &run))

		launch := opencode.New().Plain(agent.LaunchInput{RunDir: "/run", Edits: run.Edits})

		assert.Equal(t, run.Config, launch.Env["OPENCODE_CONFIG_CONTENT"], "the launch gives another config than the recorded run had: record again")
		assert.Equal(t, run.Edits, slices.Contains(run.Tools, "edit"))
		assert.Equal(t, run.Edits, slices.Contains(run.Tools, "write"))

		offers[run.Edits] = true
	}

	assert.Len(t, offers, 2, "the recording holds a run that may edit and one that may not")
}
