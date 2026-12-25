package flow

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestStatus_TheCallAfterAnEditingAgentIsTheOneThatItNamesWhileItRuns(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		call, now string
		inGate    bool
	}{
		"gate":    {call: `gate(name = "check", run = ["probe"])`, now: kindGate, inGate: true},
		"command": {call: `command(name = "check", run = ["probe"])`, now: unrecordedStep},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := commitRig(t)
			rig.writes(map[string]string{"a.txt": "one"}, goodOutput)

			client := rig.h.client(t, testVersion)

			var (
				seen RunSteps
				err  error
			)

			rig.h.commands.reply = func(CommandRequest) (CommandOutput, error) {
				seen, err = client.Steps(testRun)

				return CommandOutput{}, nil
			}

			_, runErr := rig.run(t, bodyFlow(agentCallText("")+test.call+"\n"), "Write to {{ .output_file }}\n")
			require.NoError(t, runErr)
			require.NoError(t, err)

			require.Greater(t, len(seen.Steps), 1)
			last := len(seen.Steps) - 1
			assert.Equal(t, "agent:a#1", seen.Steps[last-1].Name)
			assert.Equal(t, stepDone, seen.Steps[last-1].State)
			assert.Equal(t, test.now, seen.Steps[last].Name)
			assert.Equal(t, stepRunning, seen.Steps[last].State)
			assert.Equal(t, test.now, seen.Now)

			if test.inGate {
				require.NotNil(t, seen.Gate, "the status shows the gate while it runs")
				assert.Equal(t, stepRunning, seen.Gate.State)
			}

			after, err := client.Steps(testRun)
			require.NoError(t, err)
			require.Greater(t, len(after.Steps), last)
			assert.False(t, after.Steps[last].Started.Before(after.Steps[last-1].Ended), "the commit is time of the agent step")
		})
	}
}

// runIDRefusals gives each command that takes an item the run id of the test item, and returns the errors.
func runIDRefusals(t *testing.T, client *Client, id string) map[string]error {
	t.Helper()

	_, sendErr := client.Send(id, Outgoing{Topic: "go", Value: text(t, "x")})

	return map[string]error{
		"resume": client.Resume(id),
		"cancel": client.Cancel(id),
		"answer": client.Reply(id, Reply{Text: "x"}),
		"send":   sendErr,
	}
}

func TestResume_ARunIDInPlaceOfTheItemNamesTheItemAndTheStateOfTheRun(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	engine := harness.engine(t)
	client := harness.client(t, testVersion)

	_, err := engine.Run(testItem, testProject)
	require.NoError(t, err)

	for name, err := range runIDRefusals(t, client, testRun) {
		require.ErrorIs(t, err, errNoRun, name)
		require.EqualError(t, err, "item-12-r1 is a run id, not an item id: that run of item 12 is done. Run beehest run 12 to start again", name)
	}

	require.ErrorContains(t, client.Resume("item-12-r9"), "start item item-12-r9 with beehest run item-12-r9", "no run has this id")

	_, err = engine.Run(testItem, testProject)
	require.NoError(t, err, "the command of the hint works")
}

func TestResume_ARunIDOfAFailedRunNamesACommandThatWorks(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.agents.err = errFake
	engine := harness.engine(t)
	client := harness.client(t, testVersion)

	_, err := engine.Run(testItem, testProject)
	require.ErrorContains(t, err, errFake.Error())

	harness.agents.mu.Lock()
	harness.agents.err = nil
	harness.agents.mu.Unlock()

	require.EqualError(t, client.Resume(testRun),
		"item-12-r1 is a run id, not an item id: that run of item 12 is failed. Run beehest resume 12 to continue it from its last finished step")

	_, err = resumeAndJoin(t, engine, client)
	require.NoError(t, err, "the command of the hint works")
}

func TestResume_ARunIDOfAnOpenRunAsksForTheItemID(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.agents.gate = make(chan struct{})
	release := sync.OnceFunc(func() { close(harness.agents.gate) })
	t.Cleanup(release)

	engine := harness.engine(t)
	client := harness.client(t, testVersion)
	done := runInBackground(engine, testItem)

	waitOn(t, waiting[struct{}]{what: "the agent to start", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) { return struct{}{}, harness.agents.running() == 1, nil }})

	require.EqualError(t, client.Resume(testRun), "item-12-r1 is a run id, not an item id: that run of item 12 is running. Give the item id 12 in place of the run id")

	release()
	require.NoError(t, receive(t, done).err)
}

func TestHints_AFailedRunIsEndedBeforeANewRun(t *testing.T) {
	t.Parallel()

	const end = "End the failed run first: beehest cancel 12. "

	harness := newHarness(t)
	harness.agents.err = errFake
	engine := harness.engine(t)
	client := harness.client(t, testVersion)

	_, err := engine.Run(testItem, testProject)
	require.ErrorContains(t, err, errFake.Error())

	harness.agents.mu.Lock()
	harness.agents.err = nil
	harness.agents.mu.Unlock()

	require.ErrorContains(t, client.Reply(testItem, Reply{Text: "x"}), "item-12-r1 is failed and waits for no answer. "+end+"Run beehest run 12 to start again")

	_, err = client.Send(testItem, Outgoing{Topic: "go", Value: text(t, "x")})
	require.ErrorContains(t, err, "item 12 has no open run. "+end+"Run beehest status to see the runs, or beehest run 12 to start one")

	for _, target := range []string{testItem, testRun} {
		_, err = client.Listening(target)
		require.ErrorContains(t, err, "item 12 has no open run. "+end, target)
	}

	require.NoError(t, client.Cancel(testItem), "the first command of the hint works")
	harness.tick(t) // the engine gives up what the closed run held

	_, err = engine.Run(testItem, testProject)
	require.NoError(t, err, "the second command of the hint works")
}

func TestHints_AParkedStepThatTheOwnerStoppedNamesCommandsThatWork(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	crash := newCrash(t, h)
	h.commands.reply = func(CommandRequest) (CommandOutput, error) {
		crash.after()

		return CommandOutput{}, nil
	}

	deps := h.deps()
	deps.Waits = &parkAnswers{answer: answerStop}
	deps.Clock.Release = time.Second // the last start waits this long for the claim of the canceled run

	engine, err := NewEngine(t.Context(), h.opts, deps)
	require.NoError(t, err)
	require.NoError(t, engine.Launch())
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })

	file := writeFlow(t, bodyFlow(parkedWrite))
	_, err = engine.RunFile(testItem, testProject, file, modeOff())
	require.Error(t, err, "the crash ends the first run")

	client := h.client(t, testVersion)
	_, err = resumeAndJoin(t, engine, client)
	require.ErrorContains(t, err, "Check the outside system, then run beehest cancel 12, then beehest run 12")

	h.commands.reply = nil

	require.NoError(t, client.Cancel(testItem), "the first command of the hint works")

	_, err = engine.RunFile(testItem, testProject, file, modeOff())
	require.NoError(t, err, "the second command of the hint works")
}

func TestHints_ARefusedForeignItemNamesCommandsThatWork(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.sandbox = model.SandboxOff
	rig.h.facts = forgeFacts
	reads := &originReads{fakePreflight: &fakePreflight{}, answers: []originAnswer{originOf("issue", "CONTRIBUTOR")}}
	rig.h.preflight = reads
	rig.reply("", exited)

	engine := rig.h.engine(t)
	file := flowFile(t, agentFlow(""), "x")

	_, err := engine.RunFile(testItem, testProject, file, RunSandbox(model.SandboxOff))
	require.ErrorContains(t, err, "then run beehest cancel 12, then beehest run 12")

	require.NoError(t, rig.h.client(t, testVersion).Cancel(testItem), "the first command of the hint works")
	rig.h.tick(t) // the engine gives up what the closed run held

	reads.mu.Lock()
	reads.answers = []originAnswer{originOf("issue", "OWNER")} // the owner fixed what the message names
	reads.mu.Unlock()

	_, err = engine.RunFile(testItem, testProject, file, RunSandbox(model.SandboxOff))
	require.NoError(t, err, "the second command of the hint works")
}

// listStore is a store whose reads of runs give the answers in order.
type listStore struct {
	dbos.Client

	answers []listAnswer
}

type listAnswer struct {
	rows []dbos.WorkflowStatus
	err  error
}

func (s *listStore) ListWorkflows(dbos.Client, ...dbos.ListWorkflowsOption) ([]dbos.WorkflowStatus, error) {
	answer := s.answers[0]
	s.answers = s.answers[1:]

	return answer.rows, answer.err
}

func TestNoRunError_AReadThatFailsIsTheErrorAndARunWithNoAttemptOfItsItemStandsForItself(t *testing.T) {
	t.Parallel()

	broken := errors.New("the store is closed")
	pass := dbos.WorkflowStatus{ID: "round-12-r1-p1", Status: dbos.WorkflowStatusSuccess, Input: `{"item":"12"}`}
	unread := dbos.WorkflowStatus{ID: pass.ID, Input: "not json"}
	of := func(answers ...listAnswer) error {
		return noRunError(viewOf(&listStore{answers: answers}, t.TempDir()), pass.ID)
	}

	require.ErrorIs(t, of(listAnswer{err: broken}), broken)
	require.ErrorContains(t, of(listAnswer{rows: []dbos.WorkflowStatus{unread}}), "read the input of run round-12-r1-p1")
	require.ErrorIs(t, of(listAnswer{rows: []dbos.WorkflowStatus{pass}}, listAnswer{err: broken}), broken)
	require.EqualError(t, of(listAnswer{rows: []dbos.WorkflowStatus{pass}}, listAnswer{}),
		"round-12-r1-p1 is a run id, not an item id: that run of item 12 is done. Run beehest run 12 to start again")
}
