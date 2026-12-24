package flow

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tobocop2/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/takeover"
)

// heldHold is the first pull request number of a hold: a take of a number from here on stays inside the fake writer until the test lets it go.
const heldHold = 1000

// heldRefused is the pull request number whose take the fake forge answers with a guard code.
const heldRefused = 77

// heldWait is how long a fake waits before the test is called broken.
const heldWait = 40 * time.Second

// heldRacePair is the first of the two pull requests that the two runs of the race apply to wait for each other.
const heldRacePair = 101

var errHeldTimeout = errors.New("the fake waited too long")

// heldCall is one take that reached the fake forge.
type heldCall struct {
	pr   int
	mode takeover.Mode
}

// heldGate lets a call go on only when need calls have reached it.
type heldGate struct {
	mu   sync.Mutex
	seen int
	need int
	open chan struct{}
}

func newHeldGate(need int) *heldGate { return &heldGate{need: need, open: make(chan struct{})} }

func (g *heldGate) arrive() {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.seen++
	if g.seen == g.need {
		close(g.open)
	}
}

// heldRounds is the round writer of these tests. It records each take that reaches it and holds a take of a number from heldHold on.
type heldRounds struct {
	*spyRounds

	mu      sync.Mutex
	log     []heldCall
	entered chan int
	release chan struct{}
	gates   map[string]*heldGate
	broken  bool
}

func newHeldRounds() *heldRounds {
	return &heldRounds{spyRounds: &spyRounds{}, entered: make(chan int, 8), release: make(chan struct{}), gates: map[string]*heldGate{}}
}

// heldKey names the gate of a take. The two pull requests that the runs of the race use for their wait share one gate.
func heldKey(pr int, mode takeover.Mode) string {
	if pr == heldRacePair || pr == heldRacePair+1 {
		return "pair"
	}

	return fmt.Sprintf("%d:%s", pr, mode)
}

func (r *heldRounds) Take(_ context.Context, _ string, req TakeRequest) (takeover.Result, error) {
	pr, mode := req.Request.PR, req.Request.Mode

	r.mu.Lock()
	r.log = append(r.log, heldCall{pr: pr, mode: mode})
	gate := r.gates[heldKey(pr, mode)]
	r.mu.Unlock()

	if pr >= heldHold {
		select {
		case r.entered <- pr:
		default:
		}

		if err := r.waitFor(r.release); err != nil {
			return takeover.Result{}, err
		}
	}

	if gate != nil {
		gate.arrive()

		if err := r.waitFor(gate.open); err != nil {
			return takeover.Result{}, err
		}
	}

	if pr == heldRefused {
		return takeover.Result{Code: takeover.CodeGuard, Lines: []string{"the forge refused"}}, nil
	}

	return takeover.Result{Lines: []string{"ok"}}, nil
}

func (r *heldRounds) waitFor(ch <-chan struct{}) error {
	select {
	case <-ch:
		return nil
	case <-time.After(heldWait):
		r.mu.Lock()
		r.broken = true
		r.mu.Unlock()

		return errHeldTimeout
	}
}

func (r *heldRounds) count(pr int, mode takeover.Mode) int {
	r.mu.Lock()
	defer r.mu.Unlock()

	n := 0

	for _, got := range r.log {
		if got.pr == pr && got.mode == mode {
			n++
		}
	}

	return n
}

// heldTake is the text of one pr_take call.
func heldTake(label string, pr int, me, mode string) string {
	return fmt.Sprintf("pr_take(name = %q, pr = %d, me = %q, idle = \"1\", grace = \"1\", step = %q)\n", label, pr, me, mode)
}

const heldItemA, heldItemB = "held-a", "held-b"

// heldScene is one second take. The run A takes first. When aHolds, A stays open in a hold take while B makes its take. Otherwise A has ended when B starts.
type heldScene struct {
	name, aBody, aTail, bBody string
	aErr, aProject            string
	pr, aCalls                int
	aHolds                    bool
	bMode                     takeover.Mode
	want                      string
}

// takeRun is a run of the item of a scene that goes on in its own goroutine. err is read only after done is closed.
type takeRun struct {
	done chan struct{}
	err  error
}

// takeFile writes the flow of a body in the goroutine of the test, and returns the file.
func takeFile(t *testing.T, body string) string {
	t.Helper()

	return writeFlow(t, bodyFlow(body))
}

// wantRunError checks that a run ended with no error when wantErr is empty, else with an error that holds that text.
func wantRunError(t *testing.T, wantErr string, err error) {
	t.Helper()

	if wantErr == "" {
		require.NoError(t, err)

		return
	}

	require.ErrorContains(t, err, wantErr)
}

// startTakeItem runs the item of the project with the file in a goroutine.
func startTakeItem(engine *Engine, item, project, file string) *takeRun {
	started := &takeRun{done: make(chan struct{})}

	go func() {
		defer close(started.done)

		_, started.err = engine.RunFile(item, project, file, modeOff())
	}()

	return started
}

// startHeldA starts the run A of a scene and waits until the scene can go on: A is in its hold, or A has ended. It returns the run.
func startHeldA(t *testing.T, engine *Engine, rounds *heldRounds, sc heldScene) *takeRun {
	t.Helper()

	if sc.aBody == "" {
		none := &takeRun{done: make(chan struct{})}
		close(none.done)

		return none
	}

	body := sc.aBody
	if sc.aHolds {
		body += heldTake("hold", heldHold+sc.pr, "owner", "apply")
	}

	project := cmp.Or(sc.aProject, testProject)
	started := startTakeItem(engine, heldItemA, project, takeFile(t, body+sc.aTail))

	var ended <-chan struct{} = started.done
	if sc.aHolds {
		ended = nil
	}

	select {
	case <-rounds.entered:
		require.True(t, sc.aHolds, "run A reached a hold it has not asked for")
	case <-ended:
	case <-time.After(heldWait):
		require.FailNow(t, "run A did not reach the state the scene needs")
	}

	return started
}

// playHeld runs a scene on a new engine and returns what B's take did at the forge, the result of B and the writer.
func playHeld(t *testing.T, sc heldScene) (string, ItemResult, *heldRounds) {
	t.Helper()

	h := newHarness(t)
	rounds := newHeldRounds()
	h.rounds = rounds
	engine := h.engine(t)
	runA := startHeldA(t, engine, rounds, sc)
	result, err := engine.RunFile(heldItemB, testProject, takeFile(t, sc.bBody), modeOff())

	require.NoError(t, err)
	close(rounds.release)

	select {
	case <-runA.done:
	case <-time.After(heldWait):
		require.FailNow(t, "run A did not end after the release")
	}

	wantRunError(t, sc.aErr, runA.err)

	require.False(t, rounds.broken, "a fake waited past its bound")

	switch got := rounds.count(sc.pr, sc.bMode); got {
	case sc.aCalls + 1:
		return "TAKEN", result, rounds
	case sc.aCalls:
		return "REFUSED", result, rounds
	default:
		return fmt.Sprintf("ODD(%d)", got), result, rounds
	}
}

func heldScenes() []heldScene {
	return []heldScene{
		{name: "an_apply_is_refused_while_another_run_that_applied_is_open", pr: 11, aBody: heldTake("a", 11, "owner", "apply"), aHolds: true, bBody: heldTake("b", 11, "owner", "apply"), bMode: takeover.ModeApply, aCalls: 1, want: "REFUSED"},
		{name: "a_take_is_refused_while_another_run_that_applied_is_open", pr: 12, aBody: heldTake("a", 12, "owner", "apply"), aHolds: true, bBody: heldTake("b", 12, "owner", "take"), bMode: takeover.ModeTake, aCalls: 0, want: "REFUSED"},
		{name: "an_apply_is_refused_while_another_run_that_took_is_open", pr: 13, aBody: heldTake("a", 13, "owner", "take"), aHolds: true, bBody: heldTake("b", 13, "owner", "apply"), bMode: takeover.ModeApply, aCalls: 0, want: "REFUSED"},
		{name: "another_me_argument_does_not_get_past_the_refusal", pr: 14, aBody: heldTake("a", 14, "owner", "apply"), aHolds: true, bBody: heldTake("b", 14, "someone", "apply"), bMode: takeover.ModeApply, aCalls: 1, want: "REFUSED"},
		{name: "another_pull_request_is_taken", pr: 16, aBody: heldTake("a", 15, "owner", "apply"), aHolds: true, bBody: heldTake("b", 16, "owner", "apply"), bMode: takeover.ModeApply, aCalls: 0, want: "TAKEN"},
		{name: "a_run_that_ended_after_its_take_does_not_hold", pr: 17, aBody: heldTake("a", 17, "owner", "apply"), bBody: heldTake("b", 17, "owner", "apply"), bMode: takeover.ModeApply, aCalls: 1, want: "TAKEN"},
		{name: "a_run_that_failed_after_its_take_does_not_hold", pr: 18, aBody: heldTake("a", 18, "owner", "apply"), aTail: "fail(\"the run fails after its take\")\n", aErr: "the run fails after its take", bBody: heldTake("b", 18, "owner", "apply"), bMode: takeover.ModeApply, aCalls: 1, want: "TAKEN"},
		{name: "an_open_run_of_another_project_that_holds_the_same_number_does_not_block", pr: 20, aProject: "other", aBody: heldTake("a", 20, "owner", "apply"), aHolds: true, bBody: heldTake("b", 20, "owner", "apply"), bMode: takeover.ModeApply, aCalls: 1, want: "TAKEN"},
		{name: "one_run_that_applies_then_takes_is_not_held_by_itself", pr: 19, bBody: heldTake("x", 19, "owner", "apply") + heldTake("y", 19, "owner", "take"), bMode: takeover.ModeTake, aCalls: 0, want: "TAKEN"},
	}
}

func TestTakeHeld_ATakeReachesTheForgeOnlyWhenNoOtherOpenRunHoldsThePullRequest(t *testing.T) {
	t.Parallel()

	for _, sc := range heldScenes() {
		t.Run(sc.name, func(t *testing.T) {
			t.Parallel()

			got, _, _ := playHeld(t, sc)

			assert.Equal(t, sc.want, got)
		})
	}
}

func TestTakeHeld_TheRefusalEndsTheItemAsAStopAndNamesThePullRequestAndTheHolder(t *testing.T) {
	t.Parallel()

	sc := heldScenes()[0]
	_, result, _ := playHeld(t, sc)

	require.NotNil(t, result.Stopped, "the refusal ends the item")
	assert.Equal(t, refusedRC, result.Stopped.RC)
	assert.Equal(t, "REFUSE: #11 is held by the run of item "+heldItemA+", which is still open. Nothing posted.", result.Stopped.Output)
}

func TestTakeHeld_ARefusedTakeSaysNothingWasAssigned(t *testing.T) {
	t.Parallel()

	_, result, _ := playHeld(t, heldScenes()[1])

	require.NotNil(t, result.Stopped)
	assert.Equal(t, "REFUSE: #12 is held by the run of item "+heldItemA+", which is still open. Nothing assigned.", result.Stopped.Output)
}

// The exclusion holds while the first run is open: a run that ended holds nothing. So each run stays open in a hold after its take, and the takes are counted while the winner holds.
func TestTakeHeld_OfTwoRunsThatApplyTogetherExactlyOneGoesOnToTheTake(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	rounds := newHeldRounds()
	rounds.gates[heldKey(20, takeover.ModeApply)] = newHeldGate(2)
	rounds.gates[heldKey(heldRacePair, takeover.ModeApply)] = newHeldGate(2)
	h.rounds = rounds
	engine := h.engine(t)

	var runs []*takeRun

	// Each run applies pull request 20 at once, then makes an apply of a pull request of its own that both wait on, so that both applies are recorded before either asks for the take.
	// The run that goes on to the take then stays in a hold; the other run is refused and ends.
	for n, item := range []string{heldItemA, heldItemB} {
		body := heldTake("x", 20, "owner", "apply") + heldTake("sync", heldRacePair+n, "owner", "apply") + heldTake("y", 20, "owner", "take") + heldTake("hold", heldHold+n, "owner", "apply")

		runs = append(runs, startTakeItem(engine, item, testProject, takeFile(t, body)))
	}

	select {
	case <-rounds.entered:
	case <-time.After(heldWait):
		require.FailNow(t, "no run reached its hold after the take")
	}

	select {
	case <-runs[0].done:
	case <-runs[1].done:
	case <-time.After(heldWait):
		require.FailNow(t, "the refused run did not end")
	}

	require.False(t, rounds.broken, "a fake waited past its bound")
	require.Equal(t, 2, rounds.count(20, takeover.ModeApply), "both applies reached the forge: the record of the first one did not exist yet")
	assert.Equal(t, 1, rounds.count(20, takeover.ModeTake), "the run in its hold keeps the number while the takes are counted")

	close(rounds.release)

	for _, started := range runs {
		<-started.done

		require.NoError(t, started.err)
	}
}

func TestTakeHeld_ADryRunOfAnApplyAndATakeOfOnePullRequestIsNotRefused(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	body := "def main(item):\n    " + strings.ReplaceAll(strings.TrimRight(heldTake("a", 7, "owner", "apply")+heldTake("b", 7, "owner", "take"), "\n"), "\n", "\n    ") + "\n"

	require.NoError(t, DryRun(t.Context(), flowModules(), dryFile(t, body), "12", map[string]string{}, &out))
	assert.NotContains(t, out.String(), "REFUSE")
}

func TestTakeHeld_ThePrOfTheTakeIsRecordedInTheStepAndReadByTheFile(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.rounds = newHeldRounds()

	result, err := walkBody(t, h, "a = "+heldTake("a", 31, "owner", "apply")+"if a.pr != 31:\n    fail(\"the result carries no pr\")\n")

	require.NoError(t, err)
	assert.Nil(t, result.Stopped)
}

func TestTakeHeld_AFailedReadOfTheOpenRunsRefusesTheTakeAndNothingReachesTheForge(t *testing.T) {
	t.Parallel()

	engine, err := NewEngine(t.Context(), newHarness(t).opts, Deps{})
	require.NoError(t, err)
	require.NoError(t, engine.Shutdown(t.Context()))

	got, refused := runWrites{e: engine, run: "r"}.takeHeld(t.Context(), testProject, TakeRequest{Request: takeover.Request{PR: 5, Mode: takeover.ModeTake}})

	require.True(t, refused)
	assert.Equal(t, takeover.CodeGuard, got.Code)
	require.Len(t, got.Lines, 1)
	assert.Contains(t, got.Lines[0], "REFUSE: cannot read the open runs: list the open runs")
	assert.Contains(t, got.Lines[0], "Nothing assigned.")
}

func TestTakeHeld_ARunWhoseStepsCannotBeReadFailsTheCheck(t *testing.T) {
	t.Parallel()

	engine := newHarness(t).engine(t)
	view := viewOf(&failingRead{Context: engine.ctx, at: 1}, engine.dir)
	row := dbos.WorkflowStatus{ID: "item-1-r1", Input: `{"item":"1","project":"p"}`}

	_, err := takesOfRuns(view, []dbos.WorkflowStatus{row}, "p", 5)

	require.ErrorContains(t, err, "read the steps of item-1-r1")
}

func TestTakeHeld_ARunWithAnInputThatCannotBeReadFailsTheCheck(t *testing.T) {
	t.Parallel()

	_, err := takesOfRuns(storeView{}, []dbos.WorkflowStatus{{ID: "item-1-r1", Input: "not json"}}, "p", 5)

	require.ErrorContains(t, err, "read the input of run item-1-r1")
}

func TestTakeHeld_ARunOfAnotherProjectIsNotReadForSteps(t *testing.T) {
	t.Parallel()

	got, err := takesOfRuns(storeView{}, []dbos.WorkflowStatus{{ID: "item-1-r1", Input: `{"item":"1","project":"other"}`}}, "p", 5)

	require.NoError(t, err, "a run of another project reads no steps: the empty view would fail")
	assert.Empty(t, got)
}

func TestTakeHeld_ARecordOfAnOlderBuildWithNoPrFieldHoldsNothing(t *testing.T) {
	t.Parallel()

	old := dbos.StepInfo{StepName: "pr_take:a#1", Output: `{"outputs":{"code":0,"lines":[]}}`}

	got, ok := takeOfStep(old)

	require.True(t, ok, "the record reads")
	assert.Zero(t, got.PR, "the missing field reads as 0, which no take asks for")
}

// A take that the forge refused with a code other than 0 ends its item, so its record sits on an open run only until the run ends.
func TestTakeHeld_OnlyATakeThatTheForgeAcceptedWithTheCode0HoldsTheNumber(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		taken recordedTake
		holds bool
	}{
		{"the_code_0_and_the_same_number", recordedTake{Code: 0, PR: 5}, true},
		{"a_refused_take_of_the_same_number", recordedTake{Code: takeover.CodeGuard, PR: 5}, false},
		{"the_code_0_and_another_number", recordedTake{Code: 0, PR: 6}, false},
		{"a_record_of_an_older_build_with_no_number", recordedTake{Code: 0}, false},
	}

	for _, tc := range cases {
		assert.Equal(t, tc.holds, tc.taken.holds(5), tc.name)
	}
}

func TestTakeHeld_TheRunOfATakeThatTheForgeRefusedGivesNoRecordOfTheNumber(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.rounds = newHeldRounds()
	engine := h.engine(t)

	for pr, item := range map[int]string{heldRefused: "held-refused", heldRefused + 1: "held-accepted"} {
		result, err := engine.RunFile(item, testProject, takeFile(t, heldTake("a", pr, "owner", "apply")), modeOff())
		require.NoError(t, err)
		assert.Equal(t, pr != heldRefused, result.Stopped == nil, "only the refused take ends the item")
	}

	rows, err := dbos.ListWorkflows(engine.store().flow, dbos.WithFilterName(itemName), dbos.WithFilterLoadInput(true))
	require.NoError(t, err)
	require.Len(t, rows, 2)

	for _, row := range rows {
		steps, stepsErr := dbos.GetWorkflowSteps(engine.store().flow, row.ID, dbos.WithStepsLoadOutput(true))
		require.NoError(t, stepsErr)

		index := slices.IndexFunc(steps, func(step dbos.StepInfo) bool { return strings.HasPrefix(step.StepName, "pr_take:") })
		require.GreaterOrEqual(t, index, 0, "the run recorded its take step")

		taken, ok := takeOfStep(steps[index])
		require.True(t, ok, "the take step reads")
		assert.Equal(t, taken.Code != 0, strings.HasPrefix(row.ID, "item-held-refused-"), "the code of the record follows the answer of the forge")

		got, readErr := takesOfRuns(engine.store(), []dbos.WorkflowStatus{row}, testProject, taken.PR)
		require.NoError(t, readErr)
		assert.Equal(t, taken.Code == 0, len(got) == 1, "a run that took holds a record of the number, and a run the forge refused holds none")
	}
}

func TestTakeHeld_OnlyAFinishedTakeStepOfThePrTakeKindIsRead(t *testing.T) {
	t.Parallel()

	const record = `{"outputs":{"code":0,"lines":[],"pr":5}}`

	steps := []struct {
		name  string
		step  dbos.StepInfo
		reads bool
	}{
		{"a_take_with_no_label", dbos.StepInfo{StepName: "pr_take#1", Output: record}, true},
		{"a_take_with_a_label", dbos.StepInfo{StepName: "pr_take:claim#12", Output: record}, true},
		{"a_label_with_a_hash", dbos.StepInfo{StepName: "pr_take:a#b#2", Output: record}, true},
		{"a_step_of_another_kind", dbos.StepInfo{StepName: "pr_comment:a#1", Output: record}, false},
		{"a_name_with_no_hash", dbos.StepInfo{StepName: "pr_take", Output: record}, false},
		{"a_sub_step", dbos.StepInfo{StepName: "pr_take:a#1/read", Output: record}, false},
		{"a_failed_step", dbos.StepInfo{StepName: "pr_take:a#1", Output: record, Error: errors.New("failed")}, false},
		{"an_output_that_is_no_text", dbos.StepInfo{StepName: "pr_take:a#1", Output: 7}, false},
		{"an_output_that_is_no_json", dbos.StepInfo{StepName: "pr_take:a#1", Output: "{"}, false},
	}

	for _, tc := range steps {
		got, ok := takeOfStep(tc.step)

		assert.Equal(t, tc.reads, ok, tc.name)

		if tc.reads {
			assert.Equal(t, 5, got.PR, tc.name)
		}
	}
}

func TestTakeHeld_TheOldestRecordHoldsThePullRequestAndTheRunIdBreaksATie(t *testing.T) {
	t.Parallel()

	now := time.Now()
	older := takeRecord{run: "z", item: "late-id", at: now}
	newer := takeRecord{run: "a", item: "newer", at: now.Add(time.Second)}

	tie := []takeRecord{{run: "b", at: now}, {run: "a", at: now}}

	cases := []struct {
		name    string
		self    string
		records []takeRecord
		holder  string
		held    bool
	}{
		{name: "no_record_holds_nothing", self: "a"},
		{name: "a_lone_own_record_is_no_hold", self: "a", records: []takeRecord{newer}},
		{name: "an_own_record_that_is_the_oldest_goes_on", self: "z", records: []takeRecord{newer, older}},
		{name: "another_run_with_an_older_record_holds", self: "a", records: []takeRecord{newer, older}, holder: "z", held: true},
		{name: "a_run_with_no_record_of_its_own_is_held", self: "c", records: []takeRecord{newer}, holder: "a", held: true},
		{name: "the_run_id_breaks_a_tie_for_the_lower_id", self: "a", records: tie},
		{name: "the_run_id_breaks_a_tie_against_the_higher_id", self: "b", records: tie, holder: "a", held: true},
	}

	for _, tc := range cases {
		got, held := holderOf(tc.self, tc.records)

		assert.Equal(t, tc.held, held, tc.name)

		if tc.held {
			assert.Equal(t, tc.holder, got.run, tc.name)
		}
	}
}

// forkTakeFlow takes pull request 41 and runs one command. With the var mode set to wait it then asks the owner a question, so the run stays open.
const forkTakeFlow = `def main(item):
    f = facts()
    pr_take(name = "a", pr = 41, me = "owner", idle = "1", grace = "1", step = "apply")
    command(name = "two", run = ["two", f.vars["mode"]])
    if f.vars["mode"] == "wait":
        wait(name = "ask", question = "What now?")
`

// takeForkSeed runs the item once with the take flow, with the fake forge of these tests, and returns the world to fork it in.
func takeForkSeed(t *testing.T) (*forkWorld, *heldRounds) {
	t.Helper()

	rounds := newHeldRounds()
	w := &forkWorld{h: newHarness(t), mode: &atomic.Value{}}
	w.h.rounds = rounds
	w.h.facts = func(project string) model.Project {
		return model.Project{Name: project, Repo: "o/n", BaseBranch: "main", Vars: map[string]any{"mode": "a"}}
	}
	w.engine = w.h.engine(t)
	w.client = w.h.client(t, testVersion)
	w.file = writeFlow(t, forkTakeFlow)

	_, err := w.engine.RunFile(testItem, testProject, w.file, modeOff())
	require.NoError(t, err)

	return w, rounds
}

// forkOpen forks the seed run from the step with the var mode set to wait, and returns when the run is open and waits.
func forkOpen(t *testing.T, w *forkWorld, step string) {
	t.Helper()

	id, err := w.client.Fork(ForkRequest{Run: testRun, Step: step, Vars: map[string]any{"mode": "wait"}})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		last, found, err := latestRun(w.client.store(), testItem)

		return err == nil && found && last.Status.ID == id && !last.terminal() && strings.HasSuffix(w.ran(), "two wait")
	}, forkSettle, 25*time.Millisecond)
}

func TestTakeHeld_AForkedRunThatCopiedTheTakeHoldsThePullRequestWhileItIsOpen(t *testing.T) {
	t.Parallel()

	w, rounds := takeForkSeed(t)
	forkOpen(t, w, "command:two#1")

	result, err := w.engine.RunFile(heldItemB, testProject, takeFile(t, heldTake("b", 41, "owner", "apply")), modeOff())

	require.NoError(t, err)
	require.NotNil(t, result.Stopped, "the open fork holds the pull request by the take it copied")
	assert.Equal(t, "REFUSE: #41 is held by the run of item "+testItem+", which is still open. Nothing posted.", result.Stopped.Output)
	assert.Equal(t, 1, rounds.count(41, takeover.ModeApply), "only the take of the first run reached the forge")
}

func TestTakeHeld_AForkThatStartsAtTheTakeTakesItAgainBecauseItsSourceHasEnded(t *testing.T) {
	t.Parallel()

	w, rounds := takeForkSeed(t)
	forkOpen(t, w, "pr_take:a#1")

	assert.Equal(t, 2, rounds.count(41, takeover.ModeApply), "the fork ran the take again: its source run holds nothing")

	result, err := w.engine.RunFile(heldItemB, testProject, takeFile(t, heldTake("b", 41, "owner", "apply")), modeOff())

	require.NoError(t, err)
	require.NotNil(t, result.Stopped, "the open fork holds the pull request by its own take")
	assert.Contains(t, result.Stopped.Output, "#41 is held by the run of item "+testItem)
	assert.Equal(t, 2, rounds.count(41, takeover.ModeApply))
}
