package flow

import (
	"context"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

// statedJobs records the job key of each submit of a host job.
type statedJobs struct {
	fakeHostJobs

	keys []string
}

func (k *statedJobs) Submit(ctx context.Context, request CommandRequest) (model.JobID, error) {
	k.mu.Lock()
	k.keys = append(k.keys, host.JobKey(ctx))
	k.mu.Unlock()

	return k.fakeHostJobs.Submit(ctx, request)
}

// statedHarness returns a harness in a state folder of its own whose host jobs record their keys.
func statedHarness(t *testing.T) (*harness, *statedJobs) {
	t.Helper()

	h := newHarness(t)
	h.slots = func(string, string, string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 1}, nil }
	jobs := &statedJobs{}
	h.commands.jobs = jobs

	return h, jobs
}

func (k *statedJobs) submitted() []string {
	k.mu.Lock()
	defer k.mu.Unlock()

	return k.keys
}

// jobKeys runs the test item over the body in a state folder of its own and returns the job keys of its host jobs. The engine stays up until the test ends.
func jobKeys(t *testing.T, body string) []string {
	t.Helper()

	h, jobs := statedHarness(t)
	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, bodyFlow(body)), modeOff())
	require.NoError(t, err)

	return jobs.submitted()
}

func TestJobKey_TwoStateFoldersWithTheSameItemGetTwoKeys(t *testing.T) {
	t.Parallel()

	for name, body := range map[string]string{
		"a command with a slot class": hostCommand,
		"a command with no slots":     `command(name = "mutate", run = ["x"], host = "build")` + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			first, second := jobKeys(t, body), jobKeys(t, body)

			require.Len(t, first, 1)
			require.Len(t, second, 1)
			assert.NotEqual(t, first[0], second[0])
		})
	}
}

// A run that was open during an upgrade recorded no state id. It must find the job that it submitted under its old key.
func TestJobKey_ARunThatRecordedNoStateIDKeepsItsOldKey(t *testing.T) {
	t.Parallel()

	h, jobs := statedHarness(t)
	engine := h.engine(t)

	in, err := pinnedInput(engine.checker, testItem, testProject, writeFlow(t, bodyFlow(hostCommand)), modeOff())
	require.NoError(t, err)

	handle, err := dbos.RunWorkflow(engine.ctx, engine.item, in, dbos.WithWorkflowID(runID(testItem, 1)))
	require.NoError(t, err)
	_, err = handle.GetResult()
	require.NoError(t, err)

	// The command takes a slot, so a child run at step 3 submits the job.
	assert.Equal(t, []string{runID(testItem, 1) + "-3:0"}, jobs.submitted())
}

// With an engine that holds the state folder, a client queues the run, and the run records the state id from the client.
func TestJobKey_ARunThatAClientQueuesRecordsTheStateIDOfItsFolder(t *testing.T) {
	t.Parallel()

	for name, options := range map[string][]RunOption{
		"a start at once": {modeOff()},
		"a held start":    {modeOff(), RunDebounce(debounceWindow)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, jobs := statedHarness(t)
			h.engine(t)

			_, err := h.client(t, testVersion).JoinRun(t.Context(), testItem, testProject, writeFlow(t, bodyFlow(hostCommand)), options...)
			require.NoError(t, err)

			assert.Equal(t, []string{runID(testItem, 1) + "-3:0:" + stateIDOf(h.opts.StateDir)}, jobs.submitted())
		})
	}
}

// spawnedHostCommand is a workflow whose one host job runs in a run that spawn starts.
const spawnedHostCommand = `def worker(item):
    ` + hostCommand + `
def main(item):
    gather(spawn(items = ["21"], entry = "worker", name = "fan"), name = "fan", failure = "return")
`

func TestJobKey_TheSpawnedRunsOfTwoStateFoldersGetTwoKeys(t *testing.T) {
	t.Parallel()

	spawnedKeys := func() []string {
		h, jobs := statedHarness(t)
		_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, spawnedHostCommand), modeOff())
		require.NoError(t, err)

		return jobs.submitted()
	}

	first, second := spawnedKeys(), spawnedKeys()

	require.Len(t, first, 1)
	require.Len(t, second, 1)
	assert.NotEqual(t, first[0], second[0])
}

// twoPassHostCommand is a round workflow that submits one host job in the run of the round item and one in each of two passes.
const twoPassHostCommand = `def main(item):
    p = round_pass()
    ` + hostCommand + `
    if p.number < 2:
        next_pass()
`

func TestJobKey_TheRoundPassesOfTwoStateFoldersGetTwoKeys(t *testing.T) {
	t.Parallel()

	passKeys := func() []string {
		h := roundOfNoRepository(t)
		h.slots = func(string, string, string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 1}, nil }
		jobs := &statedJobs{}
		h.commands.jobs = jobs

		_, err := h.engine(t).RunFile(testRound, testProject, writeFlow(t, twoPassHostCommand), modeOff())
		require.NoError(t, err)
		pollRunState(t, h.client(t, testVersion), passID(testRoundBase, 1, 2), runDone)

		return jobs.submitted()
	}

	first, second := passKeys(), passKeys()

	require.Len(t, first, 3)
	require.Len(t, second, 3)

	for i := range first {
		assert.NotEqual(t, first[i], second[i], "job %d of the round", i)
	}
}

// keyedGate records the job key of each run of a gate.
type keyedGate struct {
	gate

	keys chan string
}

func (g keyedGate) Run(ctx context.Context, project, item, hostName string, job GateJob) (GateResult, error) {
	g.keys <- host.JobKey(ctx)

	return g.gate.Run(ctx, project, item, hostName, job)
}

// A gate runs in a child run on the merge queue of its repository, which takes the state id from its own input.
func TestJobKey_TheGatesOfTwoStateFoldersGetTwoKeys(t *testing.T) {
	t.Parallel()

	gateKey := func() string {
		h := newHarness(t)
		keys := make(chan string, 1)
		deps := h.deps()
		deps.Gate = keyedGate{gate: deps.Gate, keys: keys}

		engine, err := NewEngine(t.Context(), h.opts, deps)
		require.NoError(t, err)
		require.NoError(t, engine.Launch())
		t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.WithoutCancel(t.Context()))) })

		_, err = engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow(`gate(name = "check")`)), modeOff())
		require.NoError(t, err)

		return <-keys
	}

	first, second := gateKey(), gateKey()

	assert.NotEqual(t, first, second)
}
