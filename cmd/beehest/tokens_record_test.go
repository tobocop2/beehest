package main

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/model"
)

// recordedLines reads a recorded output stream of a CLI from a fixture folder. The text ends with one line break.
func recordedLines(t *testing.T, dir, name string) string {
	t.Helper()

	fixtures, err := os.OpenRoot(dir)
	require.NoError(t, err)

	t.Cleanup(func() { require.NoError(t, fixtures.Close()) })

	raw, err := fs.ReadFile(fixtures.FS(), name)
	require.NoError(t, err)

	return strings.TrimSpace(string(raw)) + "\n"
}

// recordedFrom feeds a recorded output stream of a CLI through the tap and returns the JSON of the spend that the phase record stores.
func recordedFrom(t *testing.T, adapter agent.Adapter, dir, name string) string {
	t.Helper()

	tap := newSessionTap(adapter, agent.Prices{}, nil)
	_, err := tap.Write([]byte(recordedLines(t, dir, name)))
	require.NoError(t, err)

	stored, err := json.Marshal(tap.spent("m", 0))
	require.NoError(t, err)

	return string(stored)
}

func TestSessionTap_TheOutputOfTheClaudeCLIGivesARecordWithItsTokenCounts(t *testing.T) {
	t.Parallel()

	got := recordedFrom(t, claude.New(nil), filepath.Join("..", "..", "internal", "agent", "claude", "testdata"), "result-usage.jsonl")

	assert.JSONEq(t, `{"cost_usd":0.0123,"input_tokens":170012,"cached_input_tokens":169000,"output_tokens":340,"tokens_counted":true}`, got)
}

func TestSessionTap_TheOutputOfOpenCodeGivesARecordWithItsTokenCounts(t *testing.T) {
	t.Parallel()

	got := recordedFrom(t, opencode.New(), filepath.Join("..", "..", "internal", "agent", "opencode", "testdata"), "ok.jsonl")

	assert.JSONEq(t, `{"cost_unknown":true,"input_tokens":30,"output_tokens":8,"tokens_counted":true}`, got, "the price table is empty here, so the cost of the run is unknown")
}

func TestSessionTap_AnOutputWithNoTokenCountGivesARecordWithNoCountsAtAll(t *testing.T) {
	t.Parallel()

	got := recordedFrom(t, claude.New(nil), filepath.Join("..", "..", "internal", "agent", "claude", "testdata"), "stream.jsonl")

	assert.JSONEq(t, `{}`, got)
}

func TestSessionTap_TheRecordedTurnsOfOneRunCountEachTokenOnce(t *testing.T) {
	t.Parallel()

	got := recordedFrom(t, claude.New(nil), filepath.Join("..", "..", "internal", "agent", "claude", "testdata"), "talk-turns.jsonl")

	assert.JSONEq(t, `{"cost_usd":0.00345457,"input_tokens":39672,"cached_input_tokens":24817,"output_tokens":472,"tokens_counted":true}`, got, "the counts of the modelUsage of the last line")
}

func TestSessionTap_TheRecordedTurnsOfOneRunAreEstimatedOnceAtADeclaredPrice(t *testing.T) {
	t.Parallel()

	// Without the dollars of the CLI, the declared price gives the cost.
	recorded := recordedLines(t, filepath.Join("..", "..", "internal", "agent", "claude", "testdata"), "talk-turns.jsonl")
	lines := strings.ReplaceAll(recorded, `"total_cost_usd"`, `"no_cost"`)
	prices := agent.Prices{}.With(map[string]model.Price{"paid": {Input: 3, CachedInput: 0.3, Output: 15}, "free": {}})

	for name, want := range map[string]float64{"paid": 0.0590901, "free": 0} {
		tap := newSessionTap(claude.New(nil), prices, nil)
		_, err := tap.Write([]byte(lines))
		require.NoError(t, err, name)

		spend := tap.spent(name, 0)

		assert.InDelta(t, want, spend.Cost, 1e-12, name)
		assert.True(t, spend.Estimated, name)
		assert.False(t, spend.Unknown, name)
	}
}

func TestSessionTap_TheModelTotalsOfAnOlderCLIAreNotAdded(t *testing.T) {
	t.Parallel()

	tap := newSessionTap(claude.New(nil), agent.Prices{}, nil)
	_, err := tap.Write([]byte(`{"type":"result","modelUsage":{"a":{"inputTokens":5,"outputTokens":4}}}` + "\n" + `{"type":"result","modelUsage":{"a":{"inputTokens":7,"outputTokens":9}}}` + "\n"))
	require.NoError(t, err)

	assert.Equal(t, agent.Tokens{Input: 7, Output: 9}, tap.spent("m", 0).Tokens)
}

func TestSessionTap_TwoResultLinesGiveTheSumOfTheirCountsAndTheCostOfTheLastOne(t *testing.T) {
	t.Parallel()

	first := `{"type":"result","total_cost_usd":0.00021698,"usage":{"input_tokens":2,"cache_read_input_tokens":21478,"output_tokens":4}}`
	last := `{"type":"result","total_cost_usd":0.00051805,"usage":{"input_tokens":2,"cache_read_input_tokens":21477,"cache_creation_input_tokens":183,"output_tokens":99}}`

	tap := newSessionTap(claude.New(nil), agent.Prices{}, nil)
	_, err := tap.Write([]byte(first + "\n" + last + "\n"))
	require.NoError(t, err)

	spend := tap.spent("m", 0)

	assert.InDelta(t, 0.00051805, spend.Cost, 1e-12, "the cost is the total of the last result line")
	assert.Equal(t, agent.Tokens{Input: 43142, CachedInput: 42955, Output: 103}, spend.Tokens, "each result line of Claude Code 2.1.354 counts its own turn")
	assert.True(t, spend.Counted)
}
