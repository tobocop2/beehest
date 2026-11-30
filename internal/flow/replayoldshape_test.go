package flow

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// oldShapeFlow is a run of the form that existed before typed outputs: a list of output names, and a wait with no schema.
var oldShapeFlow = bodyFlow(`a = agent(model = "m", prompt = "prompts/a.md", name = "a", outputs = ["verdict"])
ask = wait("go?", name = "ask")
command(run = ["after", ask.answer, a.verdict])
`)

func TestReplay_ARunRecordedWithListOutputsAndAPlainWaitResumesAndReplaysItsSteps(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.reply(`{"verdict":"ok"}`, exited)

	file := writeFlow(t, oldShapeFlow)
	prompt := filepath.Join(filepath.Dir(file), "prompts", "a.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(prompt), 0o750))
	require.NoError(t, os.WriteFile(prompt, []byte("Write to {{ .output_file }}\n"), 0o600))

	interrupted(t, rig.h, file)
	require.NoError(t, os.Remove(prompt))

	next := rig.h.engine(t)
	client := rig.h.client(t, testVersion)
	done := make(chan runOutcome, 1)

	go func() {
		result, err := next.RunFile(testItem, testProject, file, modeOff())
		done <- runOutcome{result: result, err: err}
	}()

	waitOn(t, waiting[struct{}]{what: "the open run to take the answer", run: runOfClient(t, client), read: func() (struct{}, bool, error) {
		return struct{}{}, client.Reply(testItem, Reply{Text: "yes"}) == nil, nil
	}})

	require.NoError(t, receive(t, done).err)
	assert.Len(t, rig.h.agents.seen(), 1, "the recorded agent step replays and the agent does not run again")
	assert.Equal(t, []string{"after yes ok"}, rig.h.commands.ran(), "the replay returns the recorded text of the output")
}

func TestReplay_TheRecordsOfAListOutputAndAPlainWaitHoldNoFieldOfTheTypedForm(t *testing.T) {
	t.Parallel()

	input, err := json.Marshal(PhaseInput{Run: "r", Item: "i"})
	require.NoError(t, err)
	assert.NotContains(t, string(input), "shapes", "a phase with no typed output records what it recorded before")

	asked, err := json.Marshal(Asked{From: []string{"ana"}, Choices: []string{"yes"}})
	require.NoError(t, err)
	assert.NotContains(t, string(asked), "schema", "a wait with no schema records the event that it recorded before")

	var args agentArgs

	assert.Nil(t, args.shapes(), "a call with no typed output sends no shapes")
}
