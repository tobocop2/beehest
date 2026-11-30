package flow

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

var countedSpend = agent.Spend{Cost: 1.25, InputTokens: 11, OutputTokens: 22, CacheReadTokens: 33, CacheWriteTokens: 44}

func TestSpendOutputs_AlwaysHoldTheFourTokenCountsAsTheyHoldTheCost(t *testing.T) {
	t.Parallel()

	assert.Equal(t, int64(11), spendOutputs(countedSpend)[inputTokensField])
	assert.Equal(t, int64(22), spendOutputs(countedSpend)[outputTokensField])
	assert.Equal(t, int64(33), spendOutputs(countedSpend)[cacheReadTokensField])
	assert.Equal(t, int64(44), spendOutputs(countedSpend)[cacheWriteTokensField])

	empty := spendOutputs(agent.Spend{})
	for _, key := range []string{inputTokensField, outputTokensField, cacheReadTokensField, cacheWriteTokensField} {
		assert.Equal(t, int64(0), empty[key], key+" of a run with no tokens")
	}

	all := agentOutputs("t", "s", "tr", "h", "", "", countedSpend, false, false, nil)
	assert.Equal(t, int64(44), all[cacheWriteTokensField], "the outputs of the whole call hold the counts")
}

func TestSpendOf_ReadsTheCountsOfARecordAndAnOlderRecordReadsAsNoTokens(t *testing.T) {
	t.Parallel()

	raw, err := json.Marshal(recorded[map[string]any]{Outputs: spendOutputs(countedSpend)})
	require.NoError(t, err)

	assert.Equal(t, countedSpend, recordedSpend(string(raw)), "a replayed record holds the counts as numbers of the JSON text")

	old := recordedSpend(`{"outputs":{"cost_usd":1.25,"cost_estimated":false,"cost_unknown":false},"stopped":null}`)
	assert.Equal(t, agent.Spend{Cost: 1.25}, old)
}

func TestSpendOf_ACountThatIsNoNumberOrIsNegativeReadsAsZeroAndLeavesTheCostMarksAlone(t *testing.T) {
	t.Parallel()

	for name, count := range map[string]any{
		"text":     "lots",
		"negative": float64(-3),
		"nan-like": json.Number("x"),
		"huge":     float64(1e300),
		"null":     nil,
		"a flag":   true,
	} {
		got := spendOf(map[string]any{costField: 1.25, cacheReadTokensField: count, inputTokensField: json.Number("7")})

		assert.Equal(t, agent.Spend{Cost: 1.25, InputTokens: 7}, got, name)
	}
}

func TestSpendOf_ACostThatIsNoNumberStaysUnreadableWithTokensBesideIt(t *testing.T) {
	t.Parallel()

	got := recordedSpend(`{"outputs":{"cost_usd":"lots","input_tokens":5},"stopped":null}`)

	assert.True(t, got.Unknown)
	assert.True(t, got.Unreadable)
	assert.Equal(t, int64(5), got.InputTokens)
}

func TestStatus_TheTokensOfAnAgentStepAndOfAFailedRunReachTheStepLinesAndTheSumOfTheRun(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	failed := exited
	failed.ExitCode = 1
	failed.Spend = countedSpend
	rig.reply("", failed)

	_, err := rig.run(t, twoAgentsFlow, "x")
	require.Error(t, err)

	info := onlyRun(t, rig.h.client(t, testVersion))

	assert.Equal(t, countedSpend, info.Spent, "the sum of the run holds the counts of the failed run")
	assert.NotContains(t, info.Notes(), "tokens", "the text line of the status holds no count")
}

func TestStatus_TheTokensOfASuccessfulAgentStepReachTheStepLineAndTheSumOfTheRun(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	done := exited
	done.Spend = countedSpend
	rig.reply("", done)

	_, err := rig.run(t, twoAgentsFlow, "x")
	require.NoError(t, err)

	view, err := rig.h.client(t, testVersion).Steps(testRun)
	require.NoError(t, err)

	var counted []agent.Spend

	for _, line := range view.Steps {
		if line.InputTokens > 0 {
			counted = append(counted, line.Spend)
		}
	}

	assert.NotEmpty(t, counted, "a step line holds the counts that its record holds")
	assert.Equal(t, int64(11)*int64(len(counted)), view.Spent.InputTokens)
	assert.Equal(t, int64(44)*int64(len(counted)), view.Spent.CacheWriteTokens)
}
