package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/agent/opencode"
)

// recordedFrom feeds a recorded output stream of a CLI through the tap and returns the JSON of the spend that the phase record stores.
func recordedFrom(t *testing.T, adapter agent.Adapter, dir, name string) string {
	t.Helper()

	fixtures, err := os.OpenRoot(dir)
	require.NoError(t, err)

	t.Cleanup(func() { require.NoError(t, fixtures.Close()) })

	raw, err := fixtures.ReadFile(name)
	require.NoError(t, err)

	tap := newSessionTap(adapter, agent.Prices{}, nil)
	_, err = tap.Write([]byte(strings.TrimSpace(string(raw)) + "\n"))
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
