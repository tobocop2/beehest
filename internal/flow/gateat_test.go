package flow

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	gatepkg "github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/model"
)

// silentTest is the refusal of a gate or a command call that uses the item folder after a fetch and does not say so.
const silentTest = "with no at tests the item folder, not the pull request. Pass at = <the result of pr_fetch>.head to test the pull request, or at = \"\" to use the item folder on purpose"

// commitGate is the gate of one commit over the fake gate of a harness: every answer names the commit, as the gate of a checkout does.
type commitGate struct {
	gate

	commit string
}

func (g commitGate) State(ctx context.Context, project, item string) (string, gatepkg.State, error) {
	dir, state, err := g.gate.State(ctx, project, item)
	state.Head = g.commit

	return dir, state, err
}

func (g commitGate) Key(ctx context.Context, project, item, host, base, pinBase string) (GateKey, error) {
	key, err := g.gate.Key(ctx, project, item, host, base, pinBase)
	if key.ID != "" {
		key.ID, key.Head = key.ID+"@"+g.commit, g.commit
	}

	return key, err
}

func (g commitGate) Submit(ctx context.Context, project, item, host, base, pinBase, baseSHA string, slot model.Slot) (GateJob, error) {
	job, err := g.gate.Submit(ctx, project, item, host, base, pinBase, baseSHA, slot)
	job.Head = g.commit

	return job, err
}

func (g commitGate) Run(ctx context.Context, project, item, host string, job GateJob) (GateResult, error) {
	result, err := g.gate.Run(ctx, project, item, host, job)
	result.Head = g.commit

	return result, err
}

// gatesAt is the GateAt of a build whose gate of a commit answers over inner.
func gatesAt(inner gate) func(string) Gate {
	return func(commit string) Gate { return commitGate{gate: inner, commit: commit} }
}

// pullHarness is a harness whose forge fetches the head c0ffee for a pull request of the owner, and whose gate passes.
func pullHarness(t *testing.T) *harness {
	t.Helper()

	h := reuseHarness(t, []GateResult{{Passed: true, Head: gatedHead, Tree: "tree-1", Steps: stepsPass}}, nil)
	h.forge.fetchHead = "c0ffee"
	h.preflight = newCodeReads(map[string]string{})

	return h
}

func TestGateAt_TheGateReportsTheFetchedHeadAndAnEmptyAtTheItemFolder(t *testing.T) {
	t.Parallel()

	h := pullHarness(t)

	_, err := walkText(t, h, bodyFlow(`f = pr_fetch(pr = 41)
a = gate(name = "pull", at = f.head)
b = gate(name = "own", at = "")
c = gate(name = "program", run = ["make"], at = f.head)
command(name = "seen", run = ["seen", a.head, b.head, c.head], at = "")
`))

	require.NoError(t, err)
	require.Len(t, h.commands.requests, 2)
	assert.Equal(t, "c0ffee", h.commands.requests[0].At, "the program of the gate runs at the fetched head")
	assert.Equal(t, []string{"seen", "c0ffee", gatedHead, "c0ffee"}, h.commands.requests[1].Run)
	assert.Empty(t, h.commands.requests[1].At)
}

func TestGateAt_ACommandRunsAtTheFetchedHead(t *testing.T) {
	t.Parallel()

	h := pullHarness(t)

	_, err := walkText(t, h, bodyFlow("f = pr_fetch(pr = 41)\ncommand(name = \"build\", run = [\"make\"], at = f.head)\n"))

	require.NoError(t, err)
	require.Len(t, h.commands.requests, 1)
	assert.Equal(t, "c0ffee", h.commands.requests[0].At)
}

func TestGateAt_ACommandOnAHostRunsAtTheHeadOfAGateAndItsRecordNamesTheCommit(t *testing.T) {
	t.Parallel()

	h := pullHarness(t)
	h.slots = func(string, string, string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 1}, nil }
	jobs := &fakeHostJobs{}
	h.commands.jobs = jobs
	engine := h.engine(t)

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow("g = gate()\ncommand(name = \"mutate\", run = [\"sh\", \"m.sh\"], host = \"build\", at = g.head)\ncommand(name = \"plain\", run = [\"x\"], host = \"build\")\n")), modeOff())

	require.NoError(t, err)
	require.Len(t, jobs.requests, 2)
	assert.Equal(t, []string{gatedHead, ""}, []string{jobs.requests[0].At, jobs.requests[1].At})
	assert.Equal(t, map[string]string{"mutate": gatedHead, "plain": ""}, commandCommits(t, engine))
}

// commandCommits returns the commit in the record of each command step of the run, by the name of the call.
func commandCommits(t *testing.T, engine *Engine) map[string]string {
	t.Helper()

	steps, err := dbos.GetWorkflowSteps(engine.ctx, testRun)
	require.NoError(t, err)

	commits := map[string]string{}

	for _, step := range steps {
		call, found := strings.CutPrefix(step.StepName, "command:")
		text, ok := step.Output.(string)

		if !found || !ok {
			continue
		}

		var recorded stepResult

		require.NoError(t, json.Unmarshal([]byte(text), &recorded))

		name, _, _ := strings.Cut(call, "#")
		commits[name] = recorded.At
	}

	return commits
}

func TestGateAt_AGreenResultOfTheItemFolderDoesNotStandForTheFetchedHead(t *testing.T) {
	t.Parallel()

	status := &fakeGateStatuses{}
	h := pullHarness(t)
	h.gate.keys = []GateKey{gateKey("k", gatedHead)}
	h.gateStatus = status

	_, err := walkText(t, h, bodyFlow(`own = gate(name = "own")
f = pr_fetch(pr = 41)
gate(name = "own-again", at = "")
gate(name = "pull", at = f.head)
gate(name = "pull-again", at = f.head)
`))

	require.NoError(t, err)
	assert.Equal(t, 2, h.gate.calls, "one gate for each commit, and each second gate reuses the pass of its own commit")
	assert.Equal(t, []string{gatedHead + " " + model.GateKeyDigest("k"), "c0ffee " + model.GateKeyDigest("k@c0ffee")}, status.posts)
}

// atRefusals are the calls that the engine refuses, each with the words of its refusal.
var atRefusals = map[string]struct{ body, refusal string }{
	"a gate with no at":                {"pr_fetch(pr = 41)\ngate()\n", "a gate call " + silentTest},
	"a program gate with no at":        {"pr_fetch(pr = 41)\ngate(run = [\"make\"])\n", "a gate call " + silentTest},
	"a command with no at":             {"pr_fetch(pr = 41)\ncommand(run = [\"make\"])\n", "a command call " + silentTest},
	"a command on a host with no at":   {"pr_fetch(pr = 41)\ncommand(run = [\"make\"], host = \"build\")\n", "a command call " + silentTest},
	"a gate at a commit of no fetch":   {"pr_fetch(pr = 41)\ngate(at = \"beef\")\n", "gate keyword at names the commit beef, which no pr_fetch of this run returned"},
	"a gate in a run with no fetch":    {"gate(at = \"c0ffee\")\n", "gate keyword at names the commit c0ffee, which no pr_fetch of this run returned"},
	"a command in a run with no fetch": {"command(run = [\"make\"], at = \"c0ffee\")\n", "command keyword at names the commit c0ffee, which no gate and no pr_fetch of this run returned"},
	"a program gate on a host":         {"f = pr_fetch(pr = 41)\ngate(run = [\"make\"], host = \"build\", at = f.head)\n", "gate keyword at cannot be used together with run and host"},
	"a command at another commit":      {"g = gate()\ncommand(run = [\"make\"], at = \"beef\")\n", "command keyword at names the commit beef, which no gate and no pr_fetch of this run returned"},
	"a gate at the head of a gate":     {"g = gate()\ngate(name = \"again\", at = g.head)\n", "which no pr_fetch of this run returned"},
	"a head of another commit":         {"f = pr_fetch(pr = 41)\ngate(head = \"beef\", at = f.head)\n", "gate keyword head names the commit beef and at names"},
}

func TestGateAt_ACallThatDoesNotSayWhatItTestsOrNamesAnotherCommitIsRefused(t *testing.T) {
	t.Parallel()

	for name, test := range atRefusals {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := pullHarness(t)

			_, err := walkText(t, h, bodyFlow(test.body))

			require.ErrorContains(t, err, test.refusal)
			assert.Empty(t, h.commands.ran(), "no program starts")
			assert.Equal(t, strings.Count(test.body, "g = gate()"), h.gate.calls, "only the gate before the refused call starts")
		})
	}
}

func TestGateAt_TheDryRunRefusesTheSameCalls(t *testing.T) {
	t.Parallel()

	for name, test := range atRefusals {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			err := DryRun(t.Context(), flowModules(), dryFileWithPrompt(t, bodyFlow(test.body)), "12", map[string]string{}, &out)

			require.ErrorContains(t, err, test.refusal)
		})
	}
}

func TestGateAt_TheDryRunTakesTheFetchedHeadAndTheItemFolder(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	body := bodyFlow("f = pr_fetch(pr = 1)\ngate(at = f.head)\ngate(name = \"head\", head = f.head, at = f.head)\ngate(name = \"own\", at = \"\")\ngate(name = \"program\", run = [\"make\"], at = f.head)\ncommand(run = [\"make\"], at = f.head)\n")

	require.NoError(t, DryRun(t.Context(), flowModules(), dryFileWithPrompt(t, body), "12", map[string]string{}, &out), out.String())
}

func TestGateAt_AResumeInTheMiddleOfTheGateWaitsOnTheJobOfTheFetchedHead(t *testing.T) {
	t.Parallel()

	h := pullHarness(t)
	gated := newHostGate()
	deps := h.deps()
	deps.Gate, deps.GateAt = gated, gatesAt(gated)

	engine, err := NewEngine(t.Context(), h.opts, deps)
	require.NoError(t, err)
	require.NoError(t, engine.Launch())
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })

	file := writeFlow(t, bodyFlow("f = pr_fetch(pr = 41)\ng = gate(name = \"check\", at = f.head)\ncommand(run = [\"seen\", g.head], at = \"\")\n"))
	ended := make(chan error, 1)

	go func() {
		_, runErr := engine.RunFile(testItem, testProject, file, modeOff())
		ended <- runErr
	}()

	receive(t, gated.started)

	client := h.client(t, testVersion)
	require.NoError(t, client.Cancel(testItem))
	h.tick(t)
	require.Error(t, receive(t, ended))

	h.forge.fetchHead = "beef" // the author pushed while the run was stopped

	_, err = resumeAndJoin(t, engine, client)

	require.NoError(t, err)
	assert.EqualValues(t, 1, gated.submits.Load(), "the resumed run submitted no second job")

	for _, job := range gated.waitedOn() {
		assert.Equal(t, "c0ffee", job.Head)
	}

	assert.Equal(t, []string{"seen c0ffee"}, h.commands.ran())
}

func TestGateAt_AGateThatReportsAnotherCommitIsAnError(t *testing.T) {
	t.Parallel()

	request := CommandRequest{Project: testProject, Item: testItem, At: "c0ffee"}
	other := &fakeGate{results: []GateResult{{Passed: true, Head: gatedHead}}, keys: []GateKey{gateKey("k", gatedHead)}}
	e := &Engine{deps: Deps{Gate: other, GateAt: func(string) Gate { return other }}}

	_, _, err := e.stateOf(t.Context(), request)
	require.ErrorIs(t, err, errOtherCommit)

	require.ErrorIs(t, request.tested(gatedHead), errOtherCommit)
	require.NoError(t, request.tested("c0ffee"))
	assert.Equal(t, GateKey{}, e.gateKey(t.Context(), request), "a key of another commit is no key, so no earlier pass stands for the gate")
}

func TestGateAt_ABuildWithNoGateOfACommitRefusesTheCall(t *testing.T) {
	t.Parallel()

	h := pullHarness(t)
	deps := h.deps()
	deps.GateAt = nil

	engine, err := NewEngine(t.Context(), h.opts, deps)
	require.NoError(t, err)
	require.NoError(t, engine.Launch())
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })

	_, err = engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow("f = pr_fetch(pr = 41)\ngate(at = f.head)\n")), modeOff())

	require.ErrorContains(t, err, "gate keyword at: this build of beehest has no gate for the head of a fetched pull request")
	assert.Empty(t, h.gate.gateHosts())
}
