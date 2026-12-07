package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/codex"
	"github.com/tobocop2/beehest/internal/flow"
)

func codexLostRequest(session string) flow.AgentRequest {
	return flow.AgentRequest{
		Prompt: "brief",
		Lost:   &flow.LostRun{Session: session, Note: "the note", Continue: "continue"},
	}
}

func TestReplayOf_ACodexStartAfterALostRunResumesTheSessionWhoseRolloutFileExistsInADatedFolder(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	folder := filepath.Join(home, "sessions", "2026", "12", "02")
	require.NoError(t, os.MkdirAll(folder, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(folder, "rollout-2026-12-02T21-54-15-sid1.jsonl"), []byte("{}\n"), 0o600))

	adapter := newAdapters(nil, nil, nil).agent(codex.Name)

	request, resumed := replayOf(context.Background(), nil, codexLostRequest("sid1"), home, "/work", adapter, agent.PlainAsker)
	assert.True(t, resumed)
	assert.Equal(t, "sid1", request.Resume)
	assert.Equal(t, "continue", request.Prompt)

	request, resumed = replayOf(context.Background(), nil, codexLostRequest("gone"), home, "/work", adapter, agent.PlainAsker)
	assert.False(t, resumed)
	assert.Empty(t, request.Resume)
	assert.Equal(t, "brief\n\nthe note", request.Prompt)
}

func TestWithSession_TheTranscriptOfACodexStepIsTheRolloutFileOfItsThread(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	folder := filepath.Join(home, "sessions", "2026", "12", "02")
	require.NoError(t, os.MkdirAll(folder, 0o750))

	rollout := filepath.Join(folder, "rollout-2026-12-02T21-54-15-sid2.jsonl")
	require.NoError(t, os.WriteFile(rollout, []byte("{}\n"), 0o600))

	adapter := newAdapters(nil, nil, nil).agent(codex.Name)
	tap := newSessionTap(adapter, agent.DefaultPrices(), nil)
	_, err := tap.Write([]byte(`{"type":"thread.started","thread_id":"sid2"}`))
	require.NoError(t, err)

	result, err := withSession(adapter, home, "/work", tap, agent.Result{})
	require.NoError(t, err)
	assert.Equal(t, rollout, result.Transcript)
}
