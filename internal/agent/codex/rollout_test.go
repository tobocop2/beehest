package codex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

func countLine(total string) string {
	return `{"timestamp":"t","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":` + total + `,"last_token_usage":{"input_tokens":1}}}}`
}

const (
	firstTotal  = `{"input_tokens":100,"cached_input_tokens":20,"output_tokens":7,"reasoning_output_tokens":3,"cache_write_input_tokens":2,"total_tokens":110}`
	secondTotal = `{"input_tokens":150,"cached_input_tokens":30,"output_tokens":11,"reasoning_output_tokens":4,"cache_write_input_tokens":2,"total_tokens":165}`
)

func rolloutOf(t *testing.T, lines ...string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	require.NoError(t, os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600))

	return path
}

func TestSessionTotal_IsTheLastTokenCountOfTheRolloutFile(t *testing.T) {
	t.Parallel()

	path := rolloutOf(t,
		`{"type":"session_meta","payload":{"id":"x"}}`,
		countLine(firstTotal),
		`{"type":"event_msg","payload":{"type":"agent_message","message":"token_count"}}`,
		countLine(secondTotal),
		"",
	)

	assert.Equal(t, agent.Tokens{Input: 150, CachedInput: 30, Output: 11, Reasoning: 4}, SessionTotal(path), "the later total wins and the cache write field is not counted")
}

func TestSessionTotal_SkipsATokenCountWithNoTotalAndALineThatAKillCut(t *testing.T) {
	t.Parallel()

	path := rolloutOf(t,
		countLine(firstTotal),
		`{"type":"event_msg","payload":{"type":"token_count","info":null}}`,
		countLine(secondTotal)[:90],
	)

	assert.Equal(t, agent.Tokens{Input: 100, CachedInput: 20, Output: 7, Reasoning: 3}, SessionTotal(path), "a null info and a cut last line leave the total before them")
}

func TestSessionTotal_ReadsALastLineThatHasNoNewline(t *testing.T) {
	t.Parallel()

	assert.Equal(t, agent.Tokens{Input: 150, CachedInput: 30, Output: 11, Reasoning: 4}, SessionTotal(rolloutOf(t, countLine(secondTotal))))
}

func TestSessionTotal_CountsNothingForAMissingFileOrAFileWithNoTotal(t *testing.T) {
	t.Parallel()

	assert.Equal(t, agent.Tokens{}, SessionTotal(filepath.Join(t.TempDir(), "none.jsonl")))
	assert.Equal(t, agent.Tokens{}, SessionTotal(rolloutOf(t, `{"type":"session_meta"}`, "")))
}

func TestSessionTotal_ClampsANegativeCountAtZero(t *testing.T) {
	t.Parallel()

	path := rolloutOf(t, countLine(`{"input_tokens":-5,"cached_input_tokens":2,"output_tokens":-1,"reasoning_output_tokens":0}`))

	assert.Equal(t, agent.Tokens{CachedInput: 2}, SessionTotal(path))
}

func TestProfile_ReadsTheSessionTotalFromTheRolloutFile(t *testing.T) {
	t.Parallel()

	read := Adapter{}.Profile().SessionTotal
	require.NotNil(t, read)
	assert.Equal(t, agent.Tokens{Input: 150, CachedInput: 30, Output: 11, Reasoning: 4}, read(rolloutOf(t, countLine(secondTotal))))
}
