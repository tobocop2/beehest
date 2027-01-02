package flow

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/ledger"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// notStarted is an agent start that the runner refused.
var notStarted = agent.Result{Outcome: agent.OutcomeNotStarted, Note: "refused"}

// brokeAt is an agent that ended with an error after it spent dollars. It names a session, because the ledger counts a paid run with none as lost.
func brokeAt(dollars float64) agent.Result {
	return agent.Result{Outcome: agent.OutcomeExited, ExitCode: 1, Note: "broke", Session: fmt.Sprintf("broke-%g", dollars), Spend: agent.Spend{Cost: dollars}}
}

// resumedOn puts the text in the file, resumes the newest run of the test item on it and waits for its end.
func resumedOn(t *testing.T, h *harness, engine *Engine, file, text string) run {
	t.Helper()

	acc933Write(t, file, text)
	require.NoError(t, h.client(t, testVersion).ResumeOnThisFile(testItem))

	return acc933Last(t, engine, run.terminal)
}

// phaseRows returns the phases of a run with their inputs, the oldest first.
func phaseRows(t *testing.T, engine *Engine, id string) []dbos.WorkflowStatus {
	t.Helper()

	rows, err := dbos.ListWorkflows(engine.ctx, dbos.WithFilterParentWorkflowID(id), dbos.WithFilterName(phaseName), dbos.WithFilterLoadInput(true))
	require.NoError(t, err)
	slices.SortFunc(rows, func(a, b dbos.WorkflowStatus) int { return a.CreatedAt.Compare(b.CreatedAt) })

	return rows
}

// phaseStates returns the status of each phase of the test run, the oldest first.
func phaseStates(t *testing.T, engine *Engine) []dbos.WorkflowStatusType {
	t.Helper()

	var states []dbos.WorkflowStatusType
	for _, row := range phaseRows(t, engine, testRun) {
		states = append(states, row.Status)
	}

	return states
}

// budgetsSeen returns the cap that each agent start got.
func budgetsSeen(h *harness) []float64 {
	var budgets []float64
	for _, request := range h.agents.seen() {
		budgets = append(budgets, request.MaxBudget)
	}

	return budgets
}

// phaseData reads the data file of an agent start with no white space.
func phaseData(request AgentRequest) any {
	text, err := os.ReadFile(request.DataFile)
	if err != nil {
		return err.Error()
	}

	return strings.Join(strings.Fields(string(text)), "")
}

func TestNewPhase_AnEditOfAFailedCallReachesTheAgentAfterTheResume(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		before, after string
		read          func(AgentRequest) any
		was, want     any
	}{
		"max_budget_usd removed": {"max_budget_usd = 2, ", "", func(r AgentRequest) any { return r.MaxBudget }, 2.0, 0.0},
		"max_budget_usd added":   {"", "max_budget_usd = 2, ", func(r AgentRequest) any { return r.MaxBudget }, 0.0, 2.0},
		"max_budget_usd lowered": {"max_budget_usd = 3, ", "max_budget_usd = 2, ", func(r AgentRequest) any { return r.MaxBudget }, 3.0, 2.0},
		"model":                  {"model = \"m\", ", "model = \"m2\", ", func(r AgentRequest) any { return r.Model }, "m", "m2"},
		"timeout":                {"timeout = \"1h\", ", "timeout = \"2h\", ", func(r AgentRequest) any { return r.Timeout }, time.Hour, 2 * time.Hour},
		"idle_timeout":           {"idle_timeout = \"5m\", ", "idle_timeout = \"6m\", ", func(r AgentRequest) any { return r.IdleTimeout }, 5 * time.Minute, 6 * time.Minute},
		"max_context_percent":    {"max_context_percent = 50, ", "max_context_percent = 60, ", func(r AgentRequest) any { return r.MaxContextPercent }, 50, 60},
		"resume":                 {"", "resume = \"sess-9\", ", func(r AgentRequest) any { return r.Resume }, "", "sess-9"},
		"subagents":              {"", "subagents = True, ", func(r AgentRequest) any { return r.Subagents }, false, true},
		"outputs":                {"", "outputs = [\"verdict\"], ", func(r AgentRequest) any { return slices.Contains(r.Outputs, "verdict") }, false, true},
		"runner":                 {"runner = \"one\", ", "runner = \"two\", ", func(r AgentRequest) any { return r.Login }, "one", "two"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assertEditGives(t, c.before, c.after, "Write to {{ .output_file }}\n", c.read, []any{c.was, c.want})
		})
	}
}

func TestNewPhase_AnEditOfWhatTheRenderRecordedDoesNotReachTheAgent(t *testing.T) {
	t.Parallel()

	t.Run("data", func(t *testing.T) {
		t.Parallel()

		assertEditGives(t, "data = {\"k\": 1}, ", "data = {\"k\": 2}, ", "Read {{ .data_file }}\n", phaseData, []any{`{"k":1}`, `{"k":1}`})
	})

	t.Run("inputs", func(t *testing.T) {
		t.Parallel()

		prompt := func(r AgentRequest) any { return strings.Contains(r.Prompt, "old") }
		assertEditGives(t, "inputs = {\"w\": \"old\"}, ", "inputs = {\"w\": \"new\"}, ", "{{ .w }}\n", prompt, []any{true, true})
	})

	for name, c := range map[string]struct{ before, after, want string }{
		"skill changed": {`skill = "old", `, `skill = "new", `, "/fake-skills:old"},
		"skill added":   {"", `skill = "new", `, ""},
		"skill removed": {`skill = "old", `, "", "/fake-skills:old"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assertEditGives(t, c.before, c.after, "Do the work.\n", loadLines, []any{c.want, c.want})
		})
	}
}

// loadLines returns the lines of the prompt of an agent start that load a skill.
func loadLines(request AgentRequest) any {
	lines := strings.Split(request.Prompt, "\n")

	return strings.Join(slices.DeleteFunc(lines, func(line string) bool { return !strings.HasPrefix(line, "/fake-skills:") }), "\n")
}

// assertEditGives runs a call that the runner refuses, edits the call, resumes the run, and checks what read finds in the two agent starts.
func assertEditGives(t *testing.T, before, after, prompt string, read func(AgentRequest) any, want []any) {
	t.Helper()

	rig := newAgentRig(t)

	var got []any

	rig.h.agents.result = func(request AgentRequest) agent.Result {
		if got = append(got, read(request)); len(got) == 1 {
			return notStarted
		}

		if len(request.Outputs) > 0 {
			rig.put(request.OutputFile, `{"verdict": "ok"}`)
		}

		return exited
	}

	text := func(extra string) string { return bodyFlow("command(run = [\"build\"])\n" + agentCallText(extra)) }
	file := flowFile(t, text(before), prompt)
	engine := rig.h.engine(t)

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.ErrorContains(t, err, "refused")

	last := resumedOn(t, rig.h, engine, file, text(after))
	require.Equal(t, runDone, stateOf(last.Status.Status), "error: %v", last.Status.Error)

	rig.h.agents.mu.Lock()
	defer rig.h.agents.mu.Unlock()

	assert.Equal(t, want, got)
	assert.Equal(t, []string{"build"}, rig.h.commands.ran(), "the finished step does not run again")
}

func TestNewPhase_AnEditOfEditsIsRefusedWithTheWayOn(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	inTurn(rig.h, notStarted, exited)

	file := capFile(t, bodyFlow(agentCallText("")))
	engine := rig.h.engine(t)

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.ErrorContains(t, err, "refused")

	last := resumedOn(t, rig.h, engine, file, bodyFlow(agentCallText("edits = False, ")))
	require.ErrorContains(t, last.Status.Error, "does not fit the finished steps")
	assert.Len(t, rig.h.agents.seen(), 1)
}

func TestNewPhase_TheFailedPhaseStaysAsItEndedAndTheCallGetsANewOne(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, assertTheFailedPhaseStays)
}

func assertTheFailedPhaseStays(t *testing.T, database config.Database) {
	t.Helper()

	rig := newAgentRig(t)
	rig.h.opts.Database = database
	rig.h.fresh(t)
	inTurn(rig.h, brokeAt(1), brokeAt(2), costing(4))

	call := func(limit string) string {
		return bodyFlow("command(run = [\"build\"])\n" + agentCallText("max_budget_usd = "+limit+", ") + "command(run = [\"after\"])\n")
	}

	file := capFile(t, call("30"))
	engine := rig.h.engine(t)

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.Error(t, err)

	first := phaseRows(t, engine, testRun)
	require.Len(t, first, 1)

	second := resumedOn(t, rig.h, engine, file, call("20"))
	require.Equal(t, runFailed, stateOf(second.Status.Status))

	last := resumedOn(t, rig.h, engine, file, call("10"))
	require.Equal(t, runDone, stateOf(last.Status.Status), "error: %v", last.Status.Error)
	assert.Equal(t, []float64{30, 20, 10}, budgetsSeen(rig.h))
	assert.Equal(t, []string{"build", "after"}, rig.h.commands.ran())

	rows := phaseRows(t, engine, testRun)
	require.Len(t, rows, 3)
	assert.Equal(t, []string{first[0].ID, first[0].ID + "-again2", first[0].ID + "-again3"}, []string{rows[0].ID, rows[1].ID, rows[2].ID})
	assert.Equal(t, []dbos.WorkflowStatusType{dbos.WorkflowStatusError, dbos.WorkflowStatusError, dbos.WorkflowStatusSuccess}, phaseStates(t, engine))
	assert.Equal(t, first[0].UpdatedAt, rows[0].UpdatedAt, "no resume writes to the failed phase")

	assertCapsRead(t, engine, 7)

	week, _, err := engine.weekSpend("")
	require.NoError(t, err)
	assert.InDelta(t, 7, week.Cost, 1e-9, "the week cap")

	view, err := rig.h.client(t, testVersion).Steps(testRun)
	require.NoError(t, err)
	assert.InDelta(t, 7, view.Spent.Cost, 1e-9, "the status")
}

func TestNewPhase_TheIdOfANewPhaseIsNotTakenForARunId(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	inTurn(rig.h, brokeAt(1), brokeAt(2))

	call := bodyFlow(agentCallText(""))
	file := capFile(t, call)
	engine := rig.h.engine(t)

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.Error(t, err)
	resumedOn(t, rig.h, engine, file, call)

	phases := phaseRows(t, engine, testRun)
	require.Len(t, phases, 2)

	client := rig.h.client(t, testVersion)

	for _, phase := range phases {
		require.ErrorIs(t, client.CancelRun(phase.ID), errBadRunID, phase.ID)

		item, ok := itemOfRun(phase.ID)
		assert.False(t, ok, "the phase %s reads as a run of the item %s", phase.ID, item)
	}
}

// budgetRound is a round of one item whose agent call has a cap.
func budgetRound(limit string) string {
	return "def worker(item):\n    " + agentCallText("max_budget_usd = "+limit+", ") + `
def main(item):
    gather(spawn(items = ["21"], entry = "worker", name = "fan").runs, failure = "raise", name = "fan")
    command(run = ["after"])
`
}

func TestNewPhase_EachAgentOfAnItemCountsOnceInTheCostOfTheRoundAfterTwoResumes(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	inTurn(rig.h, brokeAt(1), brokeAt(2), costing(4))

	file := capFile(t, budgetRound("30"))
	engine := rig.h.engine(t)

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.Error(t, err)
	require.Equal(t, runFailed, stateOf(resumedOn(t, rig.h, engine, file, budgetRound("20")).Status.Status))

	last := resumedOn(t, rig.h, engine, file, budgetRound("10"))
	require.Equal(t, runDone, stateOf(last.Status.Status), "error: %v", last.Status.Error)
	assert.Equal(t, []float64{30, 20, 10}, budgetsSeen(rig.h))

	round, _, err := engine.treeSpend(testRun)
	require.NoError(t, err)
	assert.InDelta(t, 7, round.Cost, 1e-9)

	child, _, err := engine.ownSpend(runID("21", 1))
	require.NoError(t, err)
	assert.InDelta(t, 7, child.Cost, 1e-9)
}

func TestNewPhase_ACallThatTheEditRemovedStartsNoAgent(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	inTurn(rig.h, notStarted, exited)

	file := capFile(t, bodyFlow("command(run = [\"build\"])\n"+agentCallText("")))
	engine := rig.h.engine(t)

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.ErrorContains(t, err, "refused")

	resumedOn(t, rig.h, engine, file, bodyFlow("command(run = [\"build\"])\n"))

	assert.Equal(t, []dbos.WorkflowStatusType{dbos.WorkflowStatusError}, phaseStates(t, engine), "no phase is on the queue for a call that is not in the file")
	assert.Len(t, rig.h.agents.seen(), 1)
}

func TestNewPhase_AFinishedPhaseIsNotRunAgain(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.reply("", exited)

	var once sync.Once

	rig.h.commands.before = func(context.Context, CommandRequest) (err error) {
		once.Do(func() { err = errFake })

		return err
	}

	text := bodyFlow(agentCallText("") + "command(run = [\"after\"])\n")
	file := capFile(t, text)
	engine := rig.h.engine(t)

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.ErrorContains(t, err, errFake.Error())

	last := resumedOn(t, rig.h, engine, file, text)
	require.Equal(t, runDone, stateOf(last.Status.Status), "error: %v", last.Status.Error)
	assert.Len(t, rig.h.agents.seen(), 1)
	assert.Equal(t, []dbos.WorkflowStatusType{dbos.WorkflowStatusSuccess}, phaseStates(t, engine))
}

func TestNewPhase_AStopWhileItRunsGoesOnWithThatPhase(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.h.agents.hangAt = 2
	inTurn(rig.h, notStarted, exited)

	text := func(limit string) string { return bodyFlow(agentCallText("max_budget_usd = " + limit + ", ")) }
	file := capFile(t, text("3"))
	engine := rig.h.engine(t)

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.ErrorContains(t, err, "refused")

	acc933Write(t, file, text("2"))
	require.NoError(t, rig.h.client(t, testVersion).ResumeOnThisFile(testItem))
	waitOn(t, condition(func() bool { return rig.h.agents.running() == 1 }))
	require.NoError(t, engine.Shutdown(t.Context()))

	next := rig.h.engine(t)
	last := acc933Last(t, next, run.terminal)

	require.Equal(t, runDone, stateOf(last.Status.Status), "error: %v", last.Status.Error)
	assert.Equal(t, []dbos.WorkflowStatusType{dbos.WorkflowStatusError, dbos.WorkflowStatusSuccess}, phaseStates(t, next), "the restart makes no third phase")
	assert.Equal(t, []float64{3, 2, 2}, budgetsSeen(rig.h))
}

// A first phase keeps the id that DBOS gives to a child, so a run of an older build goes on. The gate of the run gets its id from DBOS.
func TestNewPhase_TheFirstPhaseOfACallHasTheIdThatDBOSGivesToAChild(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.reply("", exited)
	engine := rig.h.engine(t)

	text := bodyFlow("gate(run = [\"check\"], name = \"check\")\n" + agentCallText(""))
	_, err := engine.RunFile(testItem, testProject, capFile(t, text), modeOff())
	require.NoError(t, err)

	steps, err := dbos.GetWorkflowSteps(engine.ctx, testRun)
	require.NoError(t, err)

	children := map[string]string{}

	for _, step := range steps {
		if step.StepName == exclusiveName || step.StepName == phaseName {
			children[step.StepName] = strings.TrimSuffix(step.ChildWorkflowID, fmt.Sprintf("-%d", step.StepID))
		}
	}

	assert.Equal(t, map[string]string{exclusiveName: testRun, phaseName: testRun}, children, "each id is the run and the step number")
}

func TestNewPhase_ANewAgentStepBetweenTwoFailedCallsDoesNotHangTheRun(t *testing.T) {
	t.Parallel()

	call := func(name string) string { return "agent(model = \"m\", prompt = \"prompts/a.md\"" + name + ")\n" }
	a, b, n, plain := call(", name = \"a\""), call(", name = \"b\""), call(", name = \"n\""), call("")

	for name, c := range map[string]struct {
		before, after string
		ends          RunState
		agents        int
	}{
		"named calls do not fit": {a + b, a + n + b, runFailed, 3},
		"unnamed calls":          {plain + plain, plain + plain + plain, runDone, 5},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newAgentRig(t)
			rig.h.opts.MaxConcurrent = 1
			inTurn(rig.h, notStarted, exited, notStarted, exited)

			file := capFile(t, bodyFlow(c.before))
			engine := rig.h.engine(t)

			_, err := engine.RunFile(testItem, testProject, file, modeOff())
			require.ErrorContains(t, err, "refused")
			require.Equal(t, runFailed, stateOf(resumedOn(t, rig.h, engine, file, bodyFlow(c.before)).Status.Status), "the second call fails")

			last := resumedOn(t, rig.h, engine, file, bodyFlow(c.after))
			assert.Equal(t, c.ends, stateOf(last.Status.Status), "error: %v", last.Status.Error)
			assert.Len(t, rig.h.agents.seen(), c.agents)

			if c.ends == runFailed {
				require.ErrorContains(t, last.Status.Error, "does not fit the finished steps")
			}
		})
	}
}

// crowdedRounds are the rounds whose first items fail in a command and whose last item is in its agent step. After a resume the first items can take every
// place for item runs, and all items need the one login.
var crowdedRounds = map[string]struct {
	places int
	early  []string
	last   string
}{
	"one place":                    {1, []string{"21"}, "22"},
	"two places and one per login": {2, []string{"21", "23"}, "22"},
}

// crowdedFlow is the text of a crowded round. between runs in the round after its spawn.
func crowdedFlow(items []string, between, gather string) string {
	return `def worker(item):
    command(name = "build", run = ["build"])
    agent(model = "m", prompt = "prompts/a.md", name = "x")

def main(item):
    fan = spawn(items = ["` + strings.Join(items, `", "`) + `"], entry = "worker", name = "fan")
` + between + `    gather(fan` + gather + `, name = "fan")
    command(name = "after", run = ["after"])
`
}

// brokenOnce returns a command that fails the first time that it runs for each of the items.
func brokenOnce(items []string) func(CommandRequest) error {
	var broken sync.Map

	return func(request CommandRequest) error {
		if !slices.Contains(items, request.Item) {
			return nil
		}

		if _, before := broken.LoadOrStore(request.Item, true); before {
			return nil
		}

		return errFake
	}
}

func TestNewPhase_ARoundWithAFailedAgentStepEndsAfterAResume(t *testing.T) {
	t.Parallel()

	for name, c := range crowdedRounds {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newAgentRig(t)
			rig.h.opts.MaxConcurrent = c.places

			// The gather returns the failed items, so the round itself fails in its last command.
			breaks := brokenOnce(append(slices.Clone(c.early), testItem))
			rig.h.commands.before = func(_ context.Context, request CommandRequest) error { return breaks(request) }
			inTurn(rig.h, notStarted, exited)

			file := capFile(t, crowdedFlow(append(slices.Clone(c.early), c.last), "", `, failure = "return"`))
			engine := rig.h.engine(t)

			_, err := engine.RunFile(testItem, testProject, file, modeOff())
			require.ErrorContains(t, err, errFake.Error())
			require.Len(t, rig.h.agents.seen(), 1, "only the last item reached its agent")
			require.NoError(t, rig.h.client(t, testVersion).Resume(testItem))

			last := acc933Last(t, engine, run.terminal)
			assert.Equal(t, runDone, stateOf(last.Status.Status), "error: %v", last.Status.Error)
			assert.Len(t, rig.h.agents.seen(), 2+len(c.early), "each item ran its agent after the resume")
		})
	}
}

// heldForAnAgent returns a command that ends when an agent runs, so the round reaches its gather while the last item is in its agent step and the raise cancels that item.
// A resume runs the command again, and it waits for nothing then.
func heldForAnAgent(h *harness) func(context.Context) error {
	var held atomic.Bool

	return func(ctx context.Context) error {
		if held.Swap(true) {
			return nil
		}

		for h.agents.running() == 0 && ctx.Err() == nil {
			_ = pause(ctx, 5*time.Millisecond) //nolint:errcheck // the loop reads the end of the context
		}

		return ctx.Err()
	}
}

func TestNewPhase_ARoundWithACanceledAgentStepEndsAfterAResume(t *testing.T) {
	t.Parallel()

	for name, c := range crowdedRounds {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newAgentRig(t)
			rig.h.opts.MaxConcurrent = c.places
			rig.h.agents.hangAt = 1
			rig.reply("", exited)

			breaks, hold := brokenOnce(c.early), heldForAnAgent(rig.h)
			rig.h.commands.before = func(ctx context.Context, request CommandRequest) error {
				if slices.Contains(request.Run, "hold") {
					return hold(ctx)
				}

				return breaks(request)
			}

			between := "    command(name = \"hold\", run = [\"hold\"])\n"
			file := capFile(t, crowdedFlow(append(slices.Clone(c.early), c.last), between, ".runs, failure = \"raise\""))
			engine := rig.h.engine(t)

			_, err := engine.RunFile(testItem, testProject, file, modeOff())
			require.ErrorContains(t, err, "did not finish")
			require.Equal(t, dbos.WorkflowStatusCancelled, childStatus(t, engine, c.last))
			waitOn(t, condition(func() bool { rig.h.tick(t); return rig.h.agents.running() == 0 }))
			require.NoError(t, rig.h.client(t, testVersion).Resume(testItem))

			last := acc933Last(t, engine, run.terminal)
			assert.Equal(t, runDone, stateOf(last.Status.Status), "error: %v", last.Status.Error)
			assert.Len(t, rig.h.agents.seen(), 2+len(c.early), "each item ran its agent after the resume")
		})
	}
}

// canceledAtTheAgent runs the file until its first agent runs, cancels the run and gives its claim back.
func canceledAtTheAgent(t *testing.T, rig *agentRig, file string) *Engine {
	t.Helper()

	rig.h.agents.hangAt = 1
	engine := rig.h.engine(t)
	done := runInBackground2(engine, file)

	waitOn(t, condition(func() bool { return rig.h.agents.running() == 1 }))
	require.NoError(t, rig.h.client(t, testVersion).Cancel(testItem))

	for range 3 {
		rig.h.tick(t)
	}

	require.Error(t, receive(t, done).err)

	return engine
}

func TestNewPhase_ACanceledCallGoesOnFromItsLastFinishedStepAsANewPhase(t *testing.T) {
	t.Parallel()

	text := func(limit string) string {
		return bodyFlow("command(run = [\"build\"])\n" + agentCallText("max_budget_usd = "+limit+", ") + "command(run = [\"after\"])\n")
	}

	for name, c := range map[string]struct {
		resume func(*Client) error
		cap    float64
	}{
		"resume":                 {func(c *Client) error { return c.Resume(testItem) }, 3},
		"resume on an edit":      {func(c *Client) error { return c.ResumeOnThisFile(testItem) }, 2},
		"resume on a same build": {func(c *Client) error { return c.ResumeOnThisBuild(testItem) }, 3},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newAgentRig(t)
			rig.reply("", exited)

			file := capFile(t, text("3"))
			engine := canceledAtTheAgent(t, rig, file)

			if c.cap != 3 {
				acc933Write(t, file, text("2"))
			}

			client := rig.h.client(t, testVersion)
			require.NoError(t, c.resume(client))

			last := acc933Last(t, engine, run.terminal)
			require.Equal(t, runDone, stateOf(last.Status.Status), "error: %v", last.Status.Error)
			assert.Equal(t, []string{"build", "after"}, rig.h.commands.ran(), "no finished step runs again")
			assert.Equal(t, []float64{3, c.cap}, budgetsSeen(rig.h))
			assert.Equal(t, []dbos.WorkflowStatusType{dbos.WorkflowStatusCancelled, dbos.WorkflowStatusSuccess}, phaseStates(t, engine))
			assert.Empty(t, lostSteps(t, client), "a cancel is no loss")
		})
	}
}

func TestNewPhase_AResumeOfACanceledRunLeavesItsFailedChildFailed(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.reply("", exited)
	rig.h.commands.before = func(_ context.Context, request CommandRequest) error {
		if request.Item == "21" {
			return errFake
		}

		return nil
	}

	file := capFile(t, `def worker(item):
    command(name = "w", run = ["w"])

def main(item):
    gather(spawn(items = ["21"], entry = "worker", name = "fan").runs, failure = "return", name = "fan")
    agent(model = "m", prompt = "prompts/a.md", name = "a")
`)
	engine := canceledAtTheAgent(t, rig, file)
	require.Equal(t, dbos.WorkflowStatusError, childStatus(t, engine, "21"))

	require.NoError(t, rig.h.client(t, testVersion).Resume(testItem))

	last := acc933Last(t, engine, run.terminal)
	require.Equal(t, runDone, stateOf(last.Status.Status), "error: %v", last.Status.Error)
	assert.Equal(t, dbos.WorkflowStatusError, childStatus(t, engine, "21"), "the resume starts at the agent step, after the gather")
	assert.Len(t, rig.h.agents.seen(), 2)
}

// unknownThenFailed is a failed agent run that reported no cost.
func unknownThenFailed() agent.Result {
	failed := unpriced()
	failed.ExitCode, failed.Note = 1, "broke"

	return failed
}

func TestNewPhase_AFreeModelThatAnEditMadePaidIsNotCountedAsFree(t *testing.T) {
	t.Parallel()

	for name, set := range map[string]func(*Options){
		"run":  func(o *Options) { o.MaxRunBudget = 100 },
		"tree": func(o *Options) { o.MaxTreeBudget = 100 },
		"week": func(o *Options) { o.MaxWeekBudget = 100 },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newAgentRig(t)
			set(&rig.h.opts)
			rig.h.opts.FreeModels = map[string]bool{freeModel: true}
			inTurn(rig.h, unknownThenFailed(), unpriced())

			file := capFile(t, modelsFlow(freeModel, freeModel))
			engine := rig.h.engine(t)

			_, err := engine.RunFile(testItem, testProject, file, modeOff())
			require.ErrorContains(t, err, "broke")

			last := resumedOn(t, rig.h, engine, file, modelsFlow(unpricedModel, freeModel))

			require.ErrorContains(t, last.Status.Error, "the cost is unknown", "the second step does not start after a paid call with no cost")

			seen := rig.h.agents.seen()
			require.Len(t, seen, 2)
			assert.Equal(t, []string{freeModel, unpricedModel}, []string{seen[0].Model, seen[1].Model})
		})
	}
}

func TestNewPhase_EachExecutionOfACallProvesTheModelOfItsOwnPhase(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.h.opts.FreeModels = map[string]bool{freeModel: true}
	inTurn(rig.h, unknownThenFailed(), unpriced())

	file := capFile(t, modelsFlow(unpricedModel))
	engine := rig.h.engine(t)

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.ErrorContains(t, err, "broke")

	last := resumedOn(t, rig.h, engine, file, modelsFlow(freeModel))
	require.Equal(t, runDone, stateOf(last.Status.Status), "error: %v", last.Status.Error)

	rows, err := engine.ledger.UnpricedOfRun(t.Context(), testRun)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	slices.SortFunc(rows, func(a, b ledger.Unpriced) int { return a.At.Compare(b.At) })

	for i, want := range []bool{false, true} {
		free, err := engine.allFree(rows[i : i+1])
		require.NoError(t, err)
		assert.Equal(t, want, free, "execution %d", i+1)
	}
}

func TestNewPhase_ATimedOutCallCountsAtTheCapAndTheModelOfTheEdit(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.h.opts.FreeModels = map[string]bool{freeModel: true}
	inTurn(rig.h, notStarted, agent.Result{Outcome: agent.OutcomeTimedOut, Note: "timed out"})

	call := func(model, limit string) string {
		return bodyFlow(agentCallText("model = \"" + model + "\", max_budget_usd = " + limit + ", "))
	}

	file := capFile(t, call(freeModel, "5"))
	engine := rig.h.engine(t)

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.ErrorContains(t, err, "refused")

	resumedOn(t, rig.h, engine, file, call(unpricedModel, "3"))
	assertCapsRead(t, engine, 3)
}

func TestNewPhase_AChangedRunnerIsHeldCountedAndShown(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.h.agents.hangAt = 2
	inTurn(rig.h, notStarted, exited)

	call := func(runner, model string) string {
		return bodyFlow(agentCallText("runner = \"" + runner + "\", model = \"" + model + "\", "))
	}

	file := capFile(t, call("one", "m"))
	engine := rig.h.engine(t)
	engine.perLogin = 1

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.ErrorContains(t, err, "refused")

	acc933Write(t, file, call("two", "m2"))

	client := rig.h.client(t, testVersion)
	require.NoError(t, client.ResumeOnThisFile(testItem))
	waitOn(t, condition(func() bool { return rig.h.agents.running() == 1 }))

	busy, err := engine.busyLogins(t.Context(), nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"two"}, busy, "the new phase counts on the runner of the edit")

	rows := phaseRows(t, engine, testRun)
	require.Len(t, rows, 2)
	assert.Equal(t, []string{"one", "two"}, []string{rows[0].QueuePartitionKey, rows[1].QueuePartitionKey})

	view, err := client.Steps(testRun)
	require.NoError(t, err)

	at := slices.IndexFunc(view.Steps, func(line StepLine) bool { return line.Name == "agent:a#1" })
	require.GreaterOrEqual(t, at, 0)
	assert.Equal(t, "two", view.Steps[at].Login)
	assert.Equal(t, "m2", view.Steps[at].Model)
	assert.Equal(t, string(runRunning), view.Steps[at].State, "the error of the old phase is not the state of the call")
	assert.Empty(t, view.Steps[at].Error)
}

func TestNewPhase_TheLogsGiveTheOldPhaseAndThenTheNewOne(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.h.agents.startSaid = [][]agent.Said{{{Text: "old words"}}, {{Text: "new words"}}}
	inTurn(rig.h, notStarted, exited)

	text := bodyFlow(agentCallText(""))
	file := capFile(t, text)
	engine := rig.h.engine(t)

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.ErrorContains(t, err, "refused")
	require.Equal(t, runDone, stateOf(resumedOn(t, rig.h, engine, file, text).Status.Status))

	rows := phaseRows(t, engine, testRun)
	require.Len(t, rows, 2)

	var got []string
	for _, entry := range followedAll(t, rig.h.client(t, testVersion)) {
		got = append(got, entry.Phase+" "+entry.Text)
	}

	assert.Equal(t, []string{rows[0].ID + " old words", rows[1].ID + " new words"}, got)
}

func TestNewPhase_AMessageThatTheOldPhaseGotReachesTheFreshSessionOnce(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	inTurn(rig.h, notStarted, exited)

	var texts []string

	rig.h.agents.talk = hears(1, func(request AgentRequest, message agent.Message) {
		texts = append(texts, message.Text)
		request.Talk.Told(message.ID)
	})

	text := bodyFlow(agentCallText(""))
	file := capFile(t, text)
	engine := rig.h.engine(t)
	client := rig.h.client(t, testVersion)
	done := runInBackground2(engine, file)

	waitOn(t, condition(func() bool { return rig.h.agents.running() == 1 }))

	_, err := client.Say(testItem, TalkMessage{Key: "k1", Sender: "cli:ann", Text: "use the short name"})
	require.NoError(t, err)
	require.ErrorContains(t, receive(t, done).err, "refused")
	require.Equal(t, runDone, stateOf(resumedOn(t, rig.h, engine, file, text).Status.Status))

	require.Len(t, texts, 2, "each session got the message once")
	assert.Contains(t, texts[1], "use the short name")
}

func TestNewPhase_TheRetentionDeletesTheOldPhaseAndTheNewOneWithTheirRun(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	inTurn(rig.h, notStarted, exited)

	text := bodyFlow(agentCallText(""))
	file := capFile(t, text)
	engine := rig.h.engine(t)

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.ErrorContains(t, err, "refused")
	require.Equal(t, runDone, stateOf(resumedOn(t, rig.h, engine, file, text).Status.Status))
	require.Equal(t, 2, phaseCount(t, engine))
	require.NoError(t, engine.Shutdown(t.Context()))

	rig.h.opts.Retention = time.Nanosecond
	later := rig.h.deps()
	later.Clock.Wall = func() time.Time { return time.Now().Add(time.Hour) }
	launchOn(t, rig.h, later)

	rows, err := dbos.ListWorkflows(rig.h.client(t, testVersion).flow)
	require.NoError(t, err)
	assert.Empty(t, rows)
}

func TestNewPhase_AWriteThatACrashCutOffAfterItStillAsksTheOwner(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	inTurn(rig.h, notStarted, exited)

	crash := newCrash(t, rig.h)
	rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if request.Run[0] == "push" {
			crash.after()
		}

		return CommandOutput{}, nil
	}

	waits := &parkAnswers{answer: answerDone}
	deps := rig.h.deps()
	deps.Waits = waits

	engine, err := NewEngine(t.Context(), rig.h.opts, deps)
	require.NoError(t, err)
	require.NoError(t, engine.Launch())
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })

	text := bodyFlow(agentCallText("") + parkedWrite)
	file := capFile(t, text)

	_, err = engine.RunFile(testItem, testProject, file, modeOff())
	require.ErrorContains(t, err, "refused")
	require.Equal(t, runCancelled, stateOf(resumedOn(t, rig.h, engine, file, text).Status.Status), "the crash cuts the write off")
	require.Equal(t, runDone, stateOf(resumedOn(t, rig.h, engine, file, text).Status.Status))

	assert.Equal(t, 1, timesRun(rig.h, "push"), "the write does not run again on its own")
	assert.Len(t, waits.heard, 1, "the resume asks the owner")
	assert.Len(t, rig.h.agents.seen(), 2, "the finished agent does not run again")
}
