package agenttest_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/agenttest"
)

func TestFakeCaller_RecordsEachRequestAndReturnsTheScriptedReply(t *testing.T) {
	t.Parallel()

	fake := &agenttest.FakeCaller{Result: agent.CallResult{Text: "done", Tokens: agent.Tokens{Input: 3, Output: 2}}}
	first := agent.CallRequest{Model: "m", System: "s", Prompt: "one"}
	second := agent.CallRequest{Model: "m", Prompt: "two"}

	got, err := fake.Call(context.Background(), first)
	require.NoError(t, err)
	assert.Equal(t, fake.Result, got)

	_, err = fake.Call(context.Background(), second)
	require.NoError(t, err)
	assert.Equal(t, []agent.CallRequest{first, second}, fake.Requests)
}

func TestFakeCaller_ReturnsTheScriptedError(t *testing.T) {
	t.Parallel()

	boom := errors.New("provider down")
	fake := &agenttest.FakeCaller{Err: boom}

	_, err := fake.Call(context.Background(), agent.CallRequest{Prompt: "x"})

	require.ErrorIs(t, err, boom)
}
