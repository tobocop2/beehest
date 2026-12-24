package flow

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWaitOn_AMessageOnATopicTheRunNeverReceivesIsNotAPendingMessage(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.agents.gate = make(chan struct{})
	release := sync.OnceFunc(func() { close(harness.agents.gate) })
	t.Cleanup(release)
	harness.flowIs(t, "def main(item):\n    wait(name = \"ask\", question = \"What now?\", timeout = \"1h\")\n    agent(name = \"work\", prompt = \"prompts/work.md\", model = \"m\")\n")
	engine := harness.engine(t)
	client := harness.client(t, testVersion)

	done := runInBackground(engine, testItem)
	waitOn(t, ownerAsksWithADeadline(t, client))

	run := runOfClient(t, client)

	pending, err := run.messagePending()
	require.NoError(t, err)
	assert.False(t, pending, "no message was sent")

	require.NoError(t, sendEnvelope(t.Context(), client.inbox, testRun, envelope{Topic: "other", ID: "x"}))

	pending, err = run.messagePending()
	require.NoError(t, err)
	assert.False(t, pending, "the wait does not take a message on another topic")
	assert.Contains(t, run.parked(time.Now()), "waits in step", "so the run is parked")

	require.NoError(t, client.Reply(testItem, Reply{Text: "go on"}))
	release()
	require.NoError(t, receive(t, done).err)
}
