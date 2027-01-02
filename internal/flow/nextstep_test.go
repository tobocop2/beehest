package flow

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
	"github.com/tobocop2/beehest/internal/review"
)

// testPass is the first pass of the round of testRound, and endThePass is the sentence that ends it and starts the round again.
const (
	testPass   = "round-integration/s1-r1-p1"
	endThePass = "Run beehest cancel --run " + testPass + " to end it, then run beehest run " + testRound + " " + testProject + " to start again from the first step"
)

// inPass puts the body of a flow behind the first run of a round item, so the body runs in a pass.
func inPass(body string) string {
	return "    if round_pass().number == 0:\n        next_pass()\n        return None\n" + body
}

// follow runs the commands that the error of a failed run names, in the order of the text, and requires that they end the work.
func follow(t *testing.T, engine *Engine, client *Client, item, file string, commands []string) {
	t.Helper()

	for _, named := range commands {
		command, id, _ := strings.Cut(strings.Replace(named, "cancel --run", "cancel-run", 1), " ")

		switch command {
		case "cancel-run":
			require.NoError(t, client.CancelRun(id), named)
		case "cancel":
			require.NoError(t, client.Cancel(id), named)
		case "resume":
			require.NoError(t, client.Resume(id), named)
		case "resume-on-this-file":
			require.NoError(t, client.ResumeOnThisFile(id), named)
		case "run":
			_, err := engine.RunFile(id, testProject, file, modeOff())
			require.NoError(t, err, named)
		}
	}

	waitOn(t, condition(func() bool {
		last, err := meantRun(client.store(), item)
		if err != nil || last.Status.ID == testPass {
			return false
		}

		require.NotEqual(t, runFailed, stateOf(last.Status.Status), "the new run failed: %v", last.Status.Error)

		return stateOf(last.Status.Status) == runDone
	}))
}

// brokenWork is a flow body that fails while broken is true, with the commands that its error names in an item run, and the ones that come before the end of the pass in a pass.
type brokenWork struct {
	head, body string
	set        func(h *harness, broken *atomic.Bool)
	item, pass []string
}

// brokenAgent makes each agent end with result while broken is true.
func brokenAgent(result agent.Result) func(h *harness, broken *atomic.Bool) {
	return func(h *harness, broken *atomic.Bool) {
		h.agents.result = func(AgentRequest) agent.Result {
			if broken.Load() {
				return result
			}

			return exited
		}
	}
}

// brokenCommand makes each command fail with the error of failure for its item while broken is true.
func brokenCommand(failure func(item string) error) func(h *harness, broken *atomic.Bool) {
	return func(h *harness, broken *atomic.Bool) {
		h.commands.before = func(_ context.Context, request CommandRequest) error {
			if broken.Load() {
				return failure(request.Item)
			}

			return nil
		}
	}
}

func brokenWorks() map[string]brokenWork {
	const agentCall = "    agent(model = \"m\", prompt = \"prompts/a.md\", name = \"a\", edits = False)\n"

	missing := brokenCommand(func(item string) error { return &worktree.MissingCommitError{Item: item, At: "c0ffee", Err: errFake} })
	refusedCap := agent.Result{Outcome: agent.OutcomeNotStarted, Note: "the run does not start. " + agent.StepCapAdvice}
	startOver := []string{"cancel " + testItem, "run " + testItem}
	resume := []string{"resume " + testItem}

	return map[string]brokenWork{
		"a command that cannot read its commit": {body: "    command(name = \"c\", run = [\"probe\"])\n", set: missing, item: startOver},
		"a gate that cannot read its commit":    {body: "    gate(name = \"g\", run = [\"probe\"])\n", set: missing, item: startOver},
		"an agent that does not start":          {body: agentCall, set: brokenAgent(notStarted), item: resume},
		"a refused cost cap":                    {body: agentCall, set: brokenAgent(refusedCap), item: []string{"resume-on-this-file " + testItem}},
		"a limit with no reset time":            {body: agentCall, set: brokenAgent(limited(time.Time{}, 0)), item: resume},
		"a child that fails": {
			head: "def worker(item):\n    command(name = \"c\", run = [\"probe\"])\n\n",
			body: "    gather(spawn(items = [\"21\"], entry = \"worker\"), failure = \"raise\")\n",
			set:  brokenCommand(func(string) error { return errFake }),
			item: resume,
			pass: []string{"cancel 21"},
		},
	}
}

func TestHints_EachCommandOfAFailedStepWorksForAnItemAndForAPass(t *testing.T) {
	t.Parallel()

	for name, work := range brokenWorks() {
		t.Run(name+", item", func(t *testing.T) {
			t.Parallel()
			followsTheError(t, work, testItem, testRun, work.item)
		})
		t.Run(name+", pass", func(t *testing.T) {
			t.Parallel()
			followsTheError(t, work, testRound, testPass, append(work.pass, "cancel --run "+testPass, "run "+testRound))
		})
	}
}

// followsTheError runs the broken work until the run id fails, repairs the cause and runs the commands that the error names.
func followsTheError(t *testing.T, work brokenWork, item, id string, want []string) {
	t.Helper()

	h, body := newHarness(t), work.body
	if item == testRound {
		h, body = roundOfNoRepository(t), inPass(work.body)
	}

	var broken atomic.Bool

	broken.Store(true)
	work.set(h, &broken)

	engine := h.engine(t)
	client := h.client(t, testVersion)
	file := flowFile(t, work.head+"def main(item):\n"+body, "x")

	_, err := engine.RunFile(item, testProject, file, modeOff())
	t.Logf("the first run: %v", err)

	failed := passError(t, client, id)
	named := namedCommands(failed)
	if strings.Contains(failed.Error(), "beehest resume "+item+" --on-this-file") {
		named = []string{"resume-on-this-file " + item}
	}

	require.Equal(t, want, named, "%v", failed)
	broken.Store(false)
	h.tick(t)
	follow(t, engine, client, item, file, named)
}

// stuckRun is an item whose gate runs on a build host with a program that does not stop when its job is canceled.
type stuckRun struct {
	holdRig

	item, id, file string
	proceed        chan struct{}
	start          func() *Engine
}

func newStuckRun(t *testing.T, item, id string) *stuckRun {
	t.Helper()

	h, body := newHarness(t), "    gate(name = \"check\")\n"
	if item == testRound {
		body = inPass(body)
	}

	h.jobStop = 300 * time.Millisecond
	h.forge.state = review.Standing{Number: testPull, Head: "A"}
	h.slots = gateCounts(map[string]*atomic.Int32{"box": slotCount(1)})
	h.facts = func(string) model.Project { return model.Project{Name: testProject, BuildHost: "box"} }

	r := &stuckRun{holdRig: holdRig{h: h, gated: newStopGate(item)}, item: item, id: id, proceed: make(chan struct{}), file: writeFlow(t, "def main(item):\n"+body)}
	r.start = func() *Engine {
		deps := h.deps()
		deps.Gate = slowStopGate{stopGate: r.gated, proceed: r.proceed}

		engine, err := NewEngine(t.Context(), h.opts, deps)
		require.NoError(t, err)
		require.NoError(t, engine.Launch())

		return engine
	}
	r.engine = r.start()
	r.client = h.client(t, testVersion)
	t.Cleanup(func() { require.NoError(t, r.engine.Shutdown(t.Context())) })

	return r
}

// fails runs the item until the gate starts, holds and releases the gate, and returns the error of the run whose job did not stop.
func (r *stuckRun) fails(t *testing.T) error {
	t.Helper()

	ended := make(chan error, 1)

	go func() {
		_, err := r.engine.RunFile(r.item, testProject, r.file, modeOff())
		ended <- err
	}()

	r.expect(t, "start "+r.item)
	require.NoError(t, r.client.HoldGate(r.item))
	require.NoError(t, r.client.ReleaseGate(r.item))
	r.expect(t, "canceled "+r.item)
	t.Logf("the first run: %v", receive(t, ended))

	return passError(t, r.client, r.id)
}

func TestHints_AGateWhoseJobDidNotStopNamesCommandsThatStartTheGateAgain(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		item, id string
		restart  bool
		want     []string
	}{
		"item, same process": {testItem, testRun, false, []string{"resume " + testItem}},
		"item, new process":  {testItem, testRun, true, []string{"resume " + testItem}},
		"pass, same process": {testRound, testPass, false, []string{"cancel --run " + testPass, "run " + testRound}},
		"pass, new process":  {testRound, testPass, true, []string{"cancel --run " + testPass, "run " + testRound}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newStuckRun(t, c.item, c.id)

			failed := r.fails(t)
			require.ErrorContains(t, failed, "did not stop within 300ms, so it does not start again. Stop the program of the job. Run ")
			require.Equal(t, c.want, namedCommands(failed), "%v", failed)

			if c.item == testItem {
				require.NoError(t, r.client.Resume(testItem))
				_, err := r.engine.RunFile(testItem, testProject, r.file, modeOff())
				require.ErrorContains(t, err, "did not stop within 300ms", "a resume while the program still runs is refused again")
			}

			assert.Empty(t, r.gated.events, "no second job starts beside the first")

			close(r.proceed)
			r.expect(t, "stopped "+c.item)
			close(r.gated.release[c.item])

			if c.restart {
				require.NoError(t, r.engine.Shutdown(t.Context()))
				r.engine = r.start()
			}

			follow(t, r.engine, r.client, c.item, r.file, c.want)
			r.expect(t, "start "+c.item)
			r.expect(t, "end "+c.item)
		})
	}
}

// waitedJob runs an item whose command takes a slot on a build host, and returns the id of its host job.
func waitedJob(t *testing.T, h *harness) (*Engine, string) {
	t.Helper()

	h.slots = func(string, string, string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 1}, nil }
	engine := h.engine(t)

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, "def main(item):\n    command(name = \"job\", run = [\"job\"], host = \"build\", slots = \"mutation\")\n"), modeOff())
	require.NoError(t, err)

	jobs, err := engine.store().List(dbos.WithFilterName(hostJobName))
	require.NoError(t, err)
	require.Len(t, jobs, 1)

	return engine, jobs[0].ID
}

func TestStuckJobStep_ACommandJobResumesAndAJobUnderNoItemRunNamesNoCommand(t *testing.T) {
	t.Parallel()

	engine, job := waitedJob(t, newHarness(t))
	next, err := engine.stuckJobStep(job)
	require.NoError(t, err)
	assert.Equal(t, "Run beehest resume 12 to continue it from its last finished step", next)

	next, err = engine.stuckJobStep("no-such-job")
	require.NoError(t, err)
	assert.Empty(t, next, "a job under no item run names no command")

	require.NoError(t, engine.Shutdown(t.Context()))

	_, err = engine.stuckJobStep(job)
	require.ErrorContains(t, err, "read the workflow "+job)

	missing := &worktree.MissingCommitError{Item: testItem, At: "c0ffee", Err: errFake}
	engine.adviseMissingCommit(missing, testRun)
	assert.Empty(t, missing.Next, "a store that cannot be read leaves the commands of an item")
}

func TestAdvice_APassNeverNamesACommandThatAPassRefuses(t *testing.T) {
	t.Parallel()

	parent := parentRun{testPass, testRound, testProject}

	for name, tc := range map[string]struct{ got, want string }{
		"the usage read":     {resumeStep(testPass, testRound, testProject, "when the usage read works"), endThePass + " when the usage read works"},
		"a lost claim":       {claimStep(testPass, testRound, testProject), endThePass},
		"a changed file":     {newFileStep(testPass, testRound, testProject), endThePass + " with the changed file"},
		"a child":            {childStep(parent, "21", false), "Run beehest cancel 21, so that item 21 starts again too. " + endThePass},
		"a canceled child":   {childStep(parent, "21", true), "It was canceled by hand. " + endThePass},
		"a cap":              {capStep(testPass), "restart beehest, run beehest cancel --run " + testPass + " and start the item of the round again. The new run starts from the first step"},
		"a cap of an item":   {capStep(testRun), "restart beehest and run beehest resume for the item"},
		"an open run":        {endOpenStep(run{Status: dbos.WorkflowStatus{ID: testPass}}, testRound, ""), "Run beehest cancel --run " + testPass + " to end it"},
		"an open item":       {endOpenStep(run{Status: dbos.WorkflowStatus{ID: testRun}}, testItem, ""), "Run beehest cancel " + testItem + " to end it"},
		"a failed last run":  {startStep(run{Status: dbos.WorkflowStatus{ID: testPass, Status: dbos.WorkflowStatusError}}, testRound), "End the failed run first: beehest cancel --run " + testPass + ". Run beehest run " + testRound + " to start again"},
		"a run of a build":   {startHere(run{Status: dbos.WorkflowStatus{ID: testPass, Status: dbos.WorkflowStatusPending}}, testRound), "end it there with beehest cancel --run " + testPass + " and start the item again on this one: beehest run " + testRound},
		"a project conflict": {conflictError(run{Status: dbos.WorkflowStatus{ID: testPass}}, testRound, "a", "b", "").Error(), errProjectConflict.Error() + ": item " + testRound + " has an open run under project a and you asked for b. Run beehest cancel --run " + testPass + " to end it, then run beehest run " + testRound + " b"},
	} {
		assert.Equal(t, tc.want, tc.got, name)
	}

	unknown := unknownCost("a#1", []capLimit{{}}, unreported{why: "The engine stopped it"}, capStep(testPass), "")
	require.Equal(t, []string{"cancel --run " + testPass}, namedCommands(unknown), "%v", unknown)
}

func TestHints_ARunThatLosesItsClaimNamesTheResumeThatClaimsItAgain(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	clk := &leaseClock{now: time.Unix(1_000_000, 0)}
	engine := launchedWith(t, h, func(deps *Deps) {
		clk.install(&deps.Clock)
		deps.Clock.After = (&timerSet{}).after
	})

	var calls atomic.Int32

	h.commands.reply = func(CommandRequest) (CommandOutput, error) {
		if calls.Add(1) == 1 {
			clk.advance(trustLimit)
			engine.beatClaims()
		}

		return CommandOutput{}, nil
	}
	client := h.client(t, testVersion)
	file := writeFlow(t, "def main(item):\n    command(name = \"one\", run = [\"probe\"])\n    command(name = \"two\", run = [\"probe\"])\n")

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.ErrorIs(t, err, errClaimLost)

	failed := passError(t, client, testRun)
	require.Equal(t, []string{"resume " + testItem}, namedCommands(failed), "%v", failed)
	h.tick(t)
	follow(t, engine, client, testItem, file, namedCommands(failed))
}
