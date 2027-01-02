package flow

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPhase_AResumeOfALostReadOnlyStartKeepsTheStartThatTheLostStartSaved(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	commitIn(t, harness.trees.dir, "tracked.txt")
	harness.flowIs(t, bodyFlow(`a = agent(name = "work", prompt = "prompts/work.md", model = "m", edits = False)`+"\n"+`command(run = ["show", "\n".join(a.violations)])`+"\n"))
	harness.agents.gate = make(chan struct{})

	engine, err := NewEngine(t.Context(), harness.opts, harness.deps())
	require.NoError(t, err)
	require.NoError(t, engine.Launch())

	_ = runInBackground(engine, testItem)
	waitOn(t, waiting[struct{}]{what: "the agent to run", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) { return struct{}{}, harness.agents.running() == 1, nil }})
	waitOn(t, waiting[struct{}]{what: "the start of the tracked files to be saved", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) {
		phases, err := dbos.ListWorkflows(engine.ctx, dbos.WithFilterName(phaseName))
		if err != nil || len(phases) != 1 {
			return struct{}{}, false, nil
		}

		_, found, err := engine.savedStart(phases[0].ID)

		return struct{}{}, err == nil && found, nil
	}})

	// The lost agent changes a tracked file, then the engine stops.
	require.NoError(t, os.WriteFile(filepath.Join(harness.trees.dir, "tracked.txt"), []byte("changed by the lost agent"), 0o600))
	shutdownOpeningGate(t, engine, harness.agents.gate)

	// The agent of the resume changes nothing more. The file that the lost agent changed still differs from the start.
	_, err = harness.engine(t).Run(testItem, testProject)
	require.NoError(t, err)

	require.Len(t, harness.commands.ran(), 1)
	assert.Contains(t, harness.commands.ran()[0], "changed the item folder", "the resume takes the start that the lost start saved, not the folder that the lost agent changed")
}

func TestPhase_AStartThatCannotBeSavedOrReadIsLoggedAndTheReadOnlyCallGoesOn(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine := harness.engine(t)
	in := PhaseInput{Project: testProject, Item: testItem, NoEdits: true}

	// The context of the engine is a workflow context outside any workflow, so the library refuses the event.
	start, err := engine.startRecord(engine.ctx, t.Context(), in)
	require.NoError(t, err, "a save that fails does not fail the read")
	assert.Empty(t, start.Files)

	require.NoError(t, engine.Shutdown(t.Context()))

	_, found, err := engine.savedStart("no-phase")
	require.Error(t, err)
	assert.False(t, found)

	_, err = engine.startRecord(engine.ctx, t.Context(), in)
	require.ErrorContains(t, err, "read the saved start of the tracked files")
}
