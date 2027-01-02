package flow

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	// placeSoon is the time in which a run that may start must start.
	placeSoon = 20 * time.Second
	// placeQuiet is the time in which a run that may not start must not start. The library reads a new limit once each second.
	placeQuiet = 3 * time.Second
)

// placeRig runs a parent that spawns the items in order on the items queue. Each item runs one command, and the command of an item in busy blocks until the test closes its channel.
type placeRig struct {
	h      *harness
	engine *Engine
	client *Client
	done   chan error
	// logged is the log of the engine.
	logged safeBuffer
	// manual is true when the test sends each tick of the engine itself.
	manual bool
	// stopTicks ends the ticks, so that the engine of a restart gets none.
	stopTicks context.CancelFunc

	mu      sync.Mutex
	started []string
	busy    map[string]chan struct{}
}

const askText = `wait("go?", name = "ask")`

// placeFlow starts the items in asks first, with an entry that asks a person, and then the items in works. The fake tracker gives every item the same item.id, so the entry decides and not the id.
func placeFlow(ask string, asks, works []string) string {
	var flow strings.Builder

	flow.WriteString("load(\"@beehest//hold.star\", \"hold_item\", \"hold_unmoved\")\n\n" +
		"def child(item):\n    command(name = \"w\", run = [\"w\"])\n\n" +
		"def asking(item):\n    " + strings.ReplaceAll(ask, "\n", "\n    ") + "\n    command(name = \"w\", run = [\"w\"])\n\n" +
		"def working(item):\n    command(name = \"w\", run = [\"w\"])\n\ndef main(item):\n    runs = []\n")

	for entry, ids := range [][]string{asks, works} {
		if len(ids) > 0 {
			flow.WriteString("    runs = runs + spawn(items = [\"" + strings.Join(ids, "\", \"") + "\"], entry = \"" + []string{"asking", "working"}[entry] +
				"\", name = \"s" + strconv.Itoa(entry) + "\").runs\n")
		}
	}

	return flow.String() + "    gather(runs, name = \"g\", failure = \"return\")\n"
}

// placeTicks sends the engine tick that a real engine gets every 2 seconds, until ctx ends. The harness has no ticker of its own.
func placeTicks(ctx context.Context, h *harness) {
	go func() {
		for ctx.Err() == nil {
			select {
			case <-ctx.Done():
				return
			case h.ticks <- time.Time{}:
				time.Sleep(20 * time.Millisecond)
			}
		}
	}()
}

func newPlaceRig(t *testing.T, places int, busy ...string) *placeRig {
	t.Helper()

	return placeRigOn(newHarness(t), places, busy...)
}

// placeRigOn makes the rig over a harness: `places` places, and as many items that may wait.
func placeRigOn(h *harness, places int, busy ...string) *placeRig {
	p := &placeRig{h: h, done: make(chan error, 1), busy: map[string]chan struct{}{}, stopTicks: func() {}}
	h.opts.MaxConcurrent, h.opts.MaxReviewConcurrent, h.opts.MaxWaiting, h.opts.PerLogin = places, places, places, 1

	for _, id := range busy {
		p.busy[id] = make(chan struct{})
	}

	h.commands.before = func(ctx context.Context, request CommandRequest) error {
		if request.Item == testItem {
			return nil
		}

		p.mu.Lock()
		p.started = append(p.started, request.Item)
		held := p.busy[request.Item]
		p.mu.Unlock()

		if held == nil {
			return nil
		}

		select {
		case <-held:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	return p
}

func (p *placeRig) start(t *testing.T, text string) {
	t.Helper()

	if !p.manual {
		var ctx context.Context

		ctx, p.stopTicks = context.WithCancel(t.Context())
		placeTicks(ctx, p.h)
	}

	p.engine = p.h.engineWith(t, func(engine *Engine) { engine.logger = newLogger(&p.logged, runRedactor(nil)) })
	p.client = p.h.client(t, testVersion)

	file := writeFlow(t, text)
	prompts := filepath.Join(filepath.Dir(file), "prompts")
	require.NoError(t, os.Mkdir(prompts, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(prompts, "work.md"), []byte("Work.\n"), 0o600))

	go func() {
		_, err := p.engine.RunFile(testItem, testProject, file, modeOff())
		p.done <- err
	}()
}

func (p *placeRig) ran(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	return slices.Contains(p.started, id)
}

// rowOf returns the row of the last run of the item, and false when the item has none.
func (p *placeRig) rowOf(id string) (dbos.WorkflowStatus, bool) {
	last, found, err := latestRun(viewOf(p.engine.ctx, p.engine.dir), id)

	return last.Status, err == nil && found
}

// asking says whether the last run of the item asks a person now, by the one rule of status.
func (p *placeRig) asking(id string) bool {
	row, found := p.rowOf(id)
	if !found {
		return false
	}

	question, _, err := p.engine.asClient().waitOf(row.ID)

	return err == nil && question != ""
}

// limit is the limit that the store holds for a queue. It is 0 when the read fails.
func (p *placeRig) limit(queue string) int {
	return storedLimit(p.engine, queue)
}

func storedLimit(engine *Engine, name string) int {
	queue, err := dbos.RetrieveQueue(engine.ctx, name)
	if err != nil || queue.GetWorkerConcurrency() == nil {
		return 0
	}

	return *queue.GetWorkerConcurrency()
}

func placeUntil(bound time.Duration, check func() bool) bool {
	for end := time.Now().Add(bound); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if check() {
			return true
		}
	}

	return check()
}

func (p *placeRig) asksSoon(t *testing.T, id string) {
	t.Helper()

	require.True(t, placeUntil(placeSoon, func() bool { return p.asking(id) }), "item %s starts and asks a person", id)
}

func (p *placeRig) runsSoon(t *testing.T, id, why string) {
	t.Helper()

	require.True(t, placeUntil(placeSoon, func() bool { return p.ran(id) }), "item %s starts: %s", id, why)
}

func (p *placeRig) staysOut(t *testing.T, id, why string) {
	t.Helper()

	require.False(t, placeUntil(placeQuiet, func() bool { return p.ran(id) }), "item %s does not start: %s", id, why)
}

func (p *placeRig) answer(t *testing.T, id, text string) {
	t.Helper()

	require.True(t, placeUntil(placeSoon, func() bool { return p.client.Reply(id, Reply{Text: text}) == nil }), "item %s takes the answer", id)
}

func TestItemsQueue_AnItemThatWaitsForAPersonGivesItsPlaceToTheNextItem(t *testing.T) {
	t.Parallel()

	hold := "hold_item(name = \"h\", id = \"1\", raw = '" + holdAnswerNote + "')"
	unmoved := `hold_unmoved(name = "h", id = "1", fix = struct(report = "", text = "nothing to do", head_sha = "abc"), check = None, again = "run the gate again")`

	for name, ask := range map[string]string{
		"a_plain_question":         askText,
		"a_question_with_choices":  `wait("go?", name = "ask", choices = ["yes", "no"])`,
		"a_wait_with_a_timeout":    `wait("go?", name = "ask", timeout = "1h")`,
		"an_answer_on_the_forge":   `wait("go?", name = "ask", to = ["bo"], via = 7, choices = ["yes", "no"], timeout = "1h")`,
		"an_item_on_hold":          hold,
		"an_agent_with_no_commits": unmoved,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := newPlaceRig(t, 1)
			p.h.writer = newFakeWriter()
			p.start(t, placeFlow(ask, []string{"21"}, []string{"22"}))
			p.asksSoon(t, "21")

			p.runsSoon(t, "22", "item 21 waits for a person, so the one place is free")
			assert.False(t, p.ran("21"), "item 21 still waits")
		})
	}
}

func TestItemsQueue_ALostGateJobThatAsksTheOwnerGivesThePlaceBack(t *testing.T) {
	t.Parallel()

	h, _, _ := lostHarness(t, 2*time.Minute)
	p := placeRigOn(h, 1)
	p.start(t, placeFlow("host_up(name = \"start\", host = \"gpu-b\")\ngate(name = \"check\")", []string{"21"}, []string{"22"}))
	p.asksSoon(t, "21")

	p.runsSoon(t, "22", "item 21 asks the owner about the lost job")
}

// The place moves in the same way on both databases, through the answer and the end of each item.
func TestItemsQueue_TheAnswerEndsTheWaitAndTheLimitGoesBack(t *testing.T) {
	t.Parallel()

	for name, newOn := range map[string]func(*testing.T) *harness{"sqlite": newHarness, "postgres": postgresHarness} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := placeRigOn(newOn(t), 1)
			p.start(t, placeFlow(askText, []string{"21"}, []string{"22"}))
			p.asksSoon(t, "21")
			p.runsSoon(t, "22", "item 21 waits for a person")
			assert.Equal(t, 2, p.limit(itemsQueueName))

			p.answer(t, "21", "go")
			require.NoError(t, receive(t, p.done))
			assert.True(t, placeUntil(placeSoon, func() bool { return p.limit(itemsQueueName) == 1 }), "no item waits, so the limit is max_concurrent again")
		})
	}
}

// The controls: no person is asked in these waits, so the item keeps its place.
func TestItemsQueue_AnItemThatWaitsForNoPersonKeepsItsPlace(t *testing.T) {
	t.Parallel()

	for name, body := range map[string]string{
		"a_command":        `command(name = "w", run = ["w"])`,
		"a_timed_ci_look":  `sleep("1h", name = "ci")`,
		"a_provider_limit": `agent(name = "fix", prompt = "prompts/work.md", model = "m")`,
		"a_child_run":      `gather(spawn(items = ["31"], entry = "child", name = "c").runs, name = "gc", failure = "return")`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := newPlaceRig(t, 1, "21", "31")
			p.h.agents.result = func(AgentRequest) agent.Result { return limited(time.Now().Add(time.Hour), 0) }
			p.start(t, placeFlow(body, []string{"21"}, []string{"22"}))
			require.True(t, placeUntil(placeSoon, func() bool {
				row, found := p.rowOf("21")

				return found && row.Status == dbos.WorkflowStatusPending
			}), "item 21 starts")

			p.staysOut(t, "22", "item 21 holds the one place")
			assert.Equal(t, 1, p.limit(itemsQueueName))
		})
	}
}

func TestItemsQueue_AChildThatWaitsForAPersonFreesAPlaceOfItsOwnDepthOnly(t *testing.T) {
	t.Parallel()

	p := newPlaceRig(t, 1)
	flow := strings.Replace(placeFlow(`gather(spawn(items = ["31", "32"], entry = "child", name = "c").runs, name = "gc", failure = "return")`, []string{"21"}, []string{"22"}),
		"def child(item):\n", "def child(item):\n    "+askText+"\n", 1)
	p.start(t, flow)

	p.asksSoon(t, "31")
	p.asksSoon(t, "32")
	assert.True(t, placeUntil(placeSoon, func() bool { return p.limit(itemsQueueOf(2)) == 2 }), "the queue of depth 2 has a waiting item")
	assert.Equal(t, 1, p.limit(itemsQueueName), "the parent of the waiting items waits for a run, not for a person")
	assert.False(t, p.ran("22"))
}

func TestItemsQueue_TheItemsThatWaitForAPersonHaveALimit(t *testing.T) {
	t.Parallel()

	p := newPlaceRig(t, 2)
	p.start(t, placeFlow(askText, []string{"21", "22", "23", "24"}, []string{"25"}))

	for _, id := range []string{"21", "22", "23", "24"} {
		p.asksSoon(t, id)
	}

	p.staysOut(t, "25", "two waiting items gave a place back, and the next two keep theirs")
	assert.Equal(t, 4, p.limit(itemsQueueName), "max_concurrent and max_waiting are 2")

	p.answer(t, "21", "go")
	p.runsSoon(t, "25", "one waiting item has ended")
}

func TestItemsQueue_WithMaxWaitingZeroAWaitingItemKeepsItsPlaceAndItsLogin(t *testing.T) {
	t.Parallel()

	p := newPlaceRig(t, 1)
	p.h.opts.MaxWaiting = 0
	p.h.logins = fakeLogins{byItem: map[string]string{"21": "a", "22": "b"}}
	p.start(t, placeFlow(askText, []string{"21"}, []string{"22"}))
	p.asksSoon(t, "21")
	p.staysOut(t, "22", "max_waiting is 0")

	busy, err := p.engine.busyLogins(t.Context(), nil)
	require.NoError(t, err)
	assert.Contains(t, busy, "a", "the waiting item keeps its login")

	free, err := p.engine.freeSlots()
	require.NoError(t, err)
	assert.Equal(t, 0, free)

	p.answer(t, "21", "go")
	p.runsSoon(t, "22", "item 21 has ended")
}

func TestItemsQueue_AnAnsweredItemGoesOnAtOnceAndNoNewItemStartsUntilAPlaceIsFree(t *testing.T) {
	t.Parallel()

	for name, end := range map[string]string{"the_answer": "1h", "the_timeout": "6s"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := newPlaceRig(t, 1, "21", "22")
			p.start(t, placeFlow(`wait("go?", name = "ask", timeout = "`+end+`")`, []string{"21"}, []string{"22", "23"}))
			p.asksSoon(t, "21")
			p.runsSoon(t, "22", "it takes the place that item 21 gave back")

			if name == "the_answer" {
				p.answer(t, "21", "go")
			}

			p.runsSoon(t, "21", "the wait has ended, although item 22 holds the one place")
			p.staysOut(t, "23", "two items work")

			close(p.busy["21"])
			p.staysOut(t, "23", "item 22 still holds the one place")

			close(p.busy["22"])
			p.runsSoon(t, "23", "the place is free")
			require.NoError(t, receive(t, p.done))
		})
	}
}

// meetThenStay holds the first agents until count of them run, so the limit is reached. Each agent then stays for a moment, so that one more agent would be seen.
func meetThenStay(count int32) func(context.Context, AgentRequest) {
	var working atomic.Int32

	met := make(chan struct{})

	return func(ctx context.Context, _ AgentRequest) {
		if working.Add(1) == count {
			close(met)
		}

		select {
		case <-met:
			time.Sleep(500 * time.Millisecond)
		case <-ctx.Done():
		}
	}
}

// Six items ask and then run an agent. The answers come as fast as the questions, so items wait, work and start at the same time.
func TestItemsQueue_TheOpenItemsAndTheAgentsStayUnderTheirLimits(t *testing.T) {
	t.Parallel()

	const places = 2

	ids := []string{"21", "22", "23", "24", "25", "26"}
	p := newPlaceRig(t, places)
	p.h.logins = fakeLogins{byItem: map[string]string{"21": "a", "22": "b", "23": "c", "24": "d", "25": "e", "26": "f"}}
	p.h.agents.result = func(AgentRequest) agent.Result { return costing(0) }
	p.h.agents.talk = meetThenStay(places)
	p.start(t, placeFlow(askText+"\nagent(name = \"fix\", prompt = \"prompts/work.md\", model = \"m\")", ids, nil))

	peak, asked := 0, map[string]bool{}

	look := func() bool {
		open, err := dbos.ListWorkflows(p.engine.ctx, dbos.WithFilterQueueName(itemsQueueName), dbos.WithFilterStatus(dbos.WorkflowStatusPending))
		if err != nil {
			return false
		}

		peak = max(peak, len(open))

		// The first answer waits until four items ask, so the queue is full once.
		waiting := 0

		for _, id := range ids {
			if p.asking(id) {
				waiting++
			}
		}

		for _, id := range ids {
			if (waiting == 2*places || len(asked) > 0) && !asked[id] && p.asking(id) {
				asked[id] = p.client.Reply(id, Reply{Text: "go"}) == nil
			}
		}

		return len(p.done) > 0
	}

	require.True(t, placeUntil(3*placeSoon, look), "every item ends: the most open items were %d", peak)
	require.NoError(t, receive(t, p.done))
	assert.Equal(t, 2*places, peak, "the open items reach max_concurrent plus max_waiting and never pass it")

	p.h.agents.mu.Lock()
	defer p.h.agents.mu.Unlock()

	assert.Equal(t, places, p.h.agents.maxTotal, "no more than max_concurrent agents run at one time")
}

func TestFreeSlots_AnItemThatWaitsForAPersonTakesNoFreePlace(t *testing.T) {
	t.Parallel()

	h, _ := queueHarness(t, []model.Item{queueItem("21", model.SeverityP1)})
	p := &placeRig{h: h, done: make(chan error, 1)}
	h.commands.before = func(_ context.Context, request CommandRequest) error {
		if request.Item == testItem && request.Run[0] == "look" {
			placeUntil(placeSoon, func() bool { return p.asking("21") })
		}

		return nil
	}

	p.start(t, queueLoad+`def work(item):
    wait("go?", name = "ask")

def main(item):
    runs = spawn(items = ["21"], entry = "work", name = "s")
    command(name = "look", run = ["look"])
    q = queue(name = "q")
    command(name = "seen", run = ["seen", q.rows[0].state, "free=" + str(q.free)])
    gather(runs, name = "g", failure = "return")
`)

	seen := func() []string { return h.commands.ranBy(testItem) }
	require.True(t, placeUntil(placeSoon, func() bool { return len(seen()) == 2 }))
	assert.Equal(t, "seen running free=2", seen()[1], "agents.max_concurrent is 2, and the one open run waits for a person")

	p.answer(t, "21", "go")
	require.NoError(t, receive(t, p.done))
}

func TestBusyLogins_AnItemThatWaitsForAPersonHoldsNoLogin(t *testing.T) {
	t.Parallel()

	p := newPlaceRig(t, 2, "22")
	p.start(t, placeFlow(askText, []string{"21"}, []string{"22"}))
	p.asksSoon(t, "21")

	busyNow := func() []string {
		busy, err := p.engine.busyLogins(t.Context(), nil)
		require.NoError(t, err)

		return busy
	}

	p.runsSoon(t, "22", "a place is free")
	assert.NotEmpty(t, busyNow(), "item 22 works, so its login is busy")

	close(p.busy["22"])
	assert.True(t, placeUntil(placeSoon, func() bool { return len(busyNow()) == 0 }), "only the waiting item is open, so no login is busy")
}

func TestWithoutWaiting_AnOpenAgentStepKeepsItsLoginWhileItsItemAsks(t *testing.T) {
	t.Parallel()

	p := newPlaceRig(t, 1)
	p.start(t, placeFlow(askText, []string{"21"}, nil))
	p.asksSoon(t, "21")

	row, found := p.rowOf("21")
	require.True(t, found)

	phase := dbos.WorkflowStatus{ID: "phase", Name: phaseName, ParentWorkflowID: row.ID, Status: dbos.WorkflowStatusPending}
	left, err := p.engine.withoutWaiting(t.Context(), []dbos.WorkflowStatus{row, phase})

	require.NoError(t, err)
	assert.Equal(t, []dbos.WorkflowStatus{phase}, left)
}

func TestAsksPerson_OnlyAnItemRunThatStartedOnThisBuildCounts(t *testing.T) {
	t.Parallel()

	p := newPlaceRig(t, 1)
	p.start(t, placeFlow(askText, []string{"21"}, nil))
	p.asksSoon(t, "21")

	row, found := p.rowOf("21")
	require.True(t, found)
	require.Positive(t, row.Attempts, "the run has started")

	row.Status = dbos.WorkflowStatusEnqueued
	never, other, step := row, row, row
	never.Attempts = 0
	other.ApplicationVersion = "another build"
	step.Name = phaseName

	for name, test := range map[string]struct {
		row  dbos.WorkflowStatus
		want bool
	}{"goes back to its wait": {row, true}, "never started": {never, false}, "another build": {other, false}, "an agent step": {step, false}} {
		asks, err := p.engine.asksPerson(test.row, []string{questionKey})

		require.NoError(t, err, name)
		assert.Equal(t, test.want, asks, name)
	}
}

func TestRound_AReadyItemStartsWhileAnotherItemWaitsForAPerson(t *testing.T) {
	t.Parallel()

	rig := idleRig(t, "7 "+idleItem, queueItem("7", model.SeverityP1), queueItem(idleItem, model.SeverityP1))
	rig.h.opts.MaxConcurrent, rig.h.opts.MaxWaiting = 1, 1
	engine := rig.engine(t)
	placeTicks(t.Context(), rig.h)
	idlePrior(t, engine, "7", "wait")

	p := &placeRig{h: rig.h, engine: engine}
	p.asksSoon(t, "7")

	idleRun(t, rig, engine, nil)

	assert.Contains(t, startedChildren(rig), idleItem, "item 7 waits for a person, so its place is free: %v", rig.questions)
}

// The queue of the restart has no tick, so only the limit that the engine sets before it starts the queues brings both items back.
func TestItemsQueue_ARestartBringsEachWaitingItemBackToItsQuestion(t *testing.T) {
	t.Parallel()

	for name, newOn := range map[string]func(*testing.T) *harness{"sqlite": newHarness, "postgres": postgresHarness} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := placeRigOn(newOn(t), 1)
			p.start(t, placeFlow(askText, []string{"21", "22"}, nil))
			p.asksSoon(t, "21")
			p.asksSoon(t, "22")
			require.NoError(t, p.engine.Shutdown(t.Context()))

			p.backAfterRestart(t)
		})
	}
}

// backAfterRestart starts an engine on the store of the rig and requires that items 21 and 22 both run again before an answer comes, and that each takes its answer.
func (p *placeRig) backAfterRestart(t *testing.T) {
	t.Helper()

	p.stopTicks()
	p.engine = p.h.engine(t)
	p.client = p.h.client(t, testVersion)

	require.Equal(t, 2, p.limit(itemsQueueName), "one place, and one more for a waiting item")

	for _, id := range []string{"21", "22"} {
		require.True(t, placeUntil(placeSoon, func() bool {
			row, found := p.rowOf(id)

			return found && row.Status == dbos.WorkflowStatusPending && row.Attempts > 1
		}), "item %s runs again after the restart", id)
	}

	p.answer(t, "22", "go")
	p.runsSoon(t, "22", "it has its answer")
	p.answer(t, "21", "go")
	p.runsSoon(t, "21", "it has its answer")
}

// The state folder is empty in the test process, so the helper test does nothing there.
var (
	waitingState = flag.String("waiting-state", "", "the state folder of the helper process that a test kills while its items wait")
	waitingReady = flag.String("waiting-ready", "", "the file that the helper process writes when its items wait")
)

func TestWaitingItemsHelper(t *testing.T) {
	t.Parallel()

	if *waitingState == "" {
		t.Skip("helper of TestItemsQueue_AKillDuringTheWaitsBringsEachWaitingItemBack")
	}

	p := newPlaceRig(t, 1)
	p.h.opts.StateDir = *waitingState
	p.start(t, placeFlow(askText, []string{"21", "22"}, nil))
	p.asksSoon(t, "21")
	p.asksSoon(t, "22")
	require.NoError(t, os.WriteFile(*waitingReady, nil, 0o600))
	time.Sleep(time.Hour)
}

func TestItemsQueue_AKillDuringTheWaitsBringsEachWaitingItemBack(t *testing.T) {
	t.Parallel()

	p := newPlaceRig(t, 1)
	ready := filepath.Join(t.TempDir(), "ready")

	var output safeBuffer

	helper := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestWaitingItemsHelper$", "-waiting-state="+p.h.opts.StateDir, "-waiting-ready="+ready) //nolint:gosec // the test starts its own binary
	// The kill leaves the temp folders of the helper behind, so they go inside a folder that this test removes.
	helper.Env = append(helper.Environ(), "TMPDIR="+t.TempDir())
	helper.Stdout, helper.Stderr = &output, &output
	require.NoError(t, helper.Start())

	waits := placeUntil(2*placeSoon, func() bool {
		_, err := os.Stat(ready)

		return err == nil
	})

	require.NoError(t, helper.Process.Kill(), "SIGKILL")
	require.Error(t, helper.Wait(), "the process ended by the signal")
	require.True(t, waits, "two items wait at the kill, and there is one place:\n%s", &output)

	p.backAfterRestart(t)
}

// An engine that a second kill stops between its launch and its first dequeue leaves each item in the queue, with its question.
func TestItemsQueue_ARestartCountsAWaitingItemThatIsBackInTheQueue(t *testing.T) {
	t.Parallel()

	p := newPlaceRig(t, 1)
	p.start(t, placeFlow(askText, []string{"21", "22"}, nil))
	p.asksSoon(t, "21")
	p.asksSoon(t, "22")
	require.NoError(t, p.engine.Shutdown(t.Context()))
	execStopCost(t, p.h.opts.StateDir, "UPDATE workflow_status SET status = 'ENQUEUED' WHERE queue_name = '"+itemsQueueName+"'")

	p.backAfterRestart(t)
}

func TestItemsQueue_AnotherBuildSetsTheLimitOfItsOwnConfig(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.opts.MaxConcurrent = 3
	first := h.engine(t)
	require.Equal(t, 3, storedLimit(first, itemsQueueName))
	require.NoError(t, first.Shutdown(t.Context()))

	h.opts.MaxConcurrent, h.opts.Version = 1, testVersion+"-next"

	assert.Equal(t, 1, storedLimit(h.engine(t), itemsQueueName), "the limit of the build before does not stay")
}

func TestItemsQueue_ASecondEngineOnTheStoreIsRefusedAndWritesNoLimit(t *testing.T) {
	t.Parallel()

	for name, newOn := range map[string]func(*testing.T) *harness{"sqlite": newHarness, "postgres": postgresHarness} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newOn(t)
			first := h.engine(t)

			other := h.opts
			other.MaxConcurrent = 7

			if name == "postgres" {
				other.StateDir = t.TempDir() + "/state"
				other.Database = sameDatabase(t, h.opts.Database)
			}

			_, err := NewEngine(t.Context(), other, h.deps())

			require.Error(t, err)
			assert.Equal(t, 2, storedLimit(first, itemsQueueName))
		})
	}
}

func execStore(t *testing.T, engine *Engine, statement string) {
	t.Helper()

	db, err := engine.places.handle(t.Context())
	require.NoError(t, err)

	_, err = db.ExecContext(t.Context(), statement)
	require.NoError(t, err)
}

func TestItemsQueue_AFailedWriteOfTheLimitIsLoggedAndTheNextTickWritesIt(t *testing.T) {
	t.Parallel()

	p := newPlaceRig(t, 1)
	p.manual = true
	p.start(t, placeFlow(askText, []string{"21"}, []string{"22"}))
	p.asksSoon(t, "21")

	execStore(t, p.engine, `CREATE TRIGGER no_limit BEFORE UPDATE ON queues BEGIN SELECT RAISE(ABORT, 'the disk is full'); END`)
	p.h.tick(t)

	assert.Equal(t, 1, p.limit(itemsQueueName), "the old limit stays")
	assert.Contains(t, p.logged.String(), "cannot set the limit of an items queue")
	assert.Contains(t, p.logged.String(), "the disk is full")

	execStore(t, p.engine, `DROP TRIGGER no_limit`)
	p.h.tick(t)

	assert.Equal(t, 2, p.limit(itemsQueueName))
	p.runsSoon(t, "22", "the next tick wrote the limit")

	const line = "cannot set the limit of an items queue"

	failures := strings.Count(p.logged.String(), line)

	execStore(t, p.engine, `CREATE TRIGGER no_limit BEFORE UPDATE ON queues BEGIN SELECT RAISE(ABORT, 'the disk is full'); END`)
	p.h.tick(t)
	assert.Equal(t, failures, strings.Count(p.logged.String(), line), "a tick writes nothing when the stored limit is right")
}

func TestItemsQueue_AQuestionThatCannotBeReadKeepsTheLimitAndFailsTheReads(t *testing.T) {
	t.Parallel()

	p := newPlaceRig(t, 1)
	p.manual = true
	p.start(t, placeFlow(askText, []string{"21"}, nil))
	p.asksSoon(t, "21")
	execStore(t, p.engine, fmt.Sprintf(`UPDATE workflow_events SET value = 'broken' WHERE key = '%s'`, questionKey))

	const cause = "read the question of "

	_, err := p.engine.freeSlots()
	require.ErrorContains(t, err, "count the open runs of the items queue: "+cause)

	_, err = p.engine.busyLogins(t.Context(), nil)
	require.ErrorContains(t, err, cause)

	p.h.tick(t)
	assert.Equal(t, 1, p.limit(itemsQueueName))
	assert.Contains(t, p.logged.String(), cause)
}

// The library logs a warning for each read of an event that a run did not set, and the tick runs every two seconds.
// Item 21 asks with the question event, item 23 asks with the ask event, and item 22 works and never asked.
func TestItemsQueue_TheTicksAndTheReadsOfARoundWriteNoLineToTheLog(t *testing.T) {
	t.Parallel()

	for name, newOn := range map[string]func(*testing.T) *harness{"sqlite": newHarness, "postgres": postgresHarness} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := placeRigOn(newOn(t), 3, "22")
			p.manual = true
			flow := strings.Replace(placeFlow(askText, []string{"21"}, []string{"22"}), "def main(item):\n    runs = []\n",
				"def choosing(item):\n    wait(\"go?\", name = \"ask\", choices = [\"yes\", \"no\"])\n\n"+
					"def main(item):\n    runs = spawn(items = [\"23\"], entry = \"choosing\", name = \"s2\").runs\n", 1)
			p.start(t, flow)
			p.asksSoon(t, "21")
			p.asksSoon(t, "23")
			p.runsSoon(t, "22", "there are three places")

			logged := func() string {
				text, err := os.ReadFile(filepath.Join(p.h.opts.StateDir, logFileName))
				require.NoError(t, err)

				return string(text) + p.logged.String()
			}
			before := logged()

			for range 3 {
				p.h.tick(t)
			}

			free, err := p.engine.freeSlots()
			require.NoError(t, err)
			assert.Equal(t, 2, free, "three places, and only item 22 takes one")

			_, err = p.engine.busyLogins(t.Context(), nil)
			require.NoError(t, err)
			assert.Equal(t, 5, p.limit(itemsQueueName), "the ticks counted both kinds of question")
			assert.Empty(t, strings.TrimPrefix(logged(), before), "no new line")
		})
	}
}

func TestItemsQueue_AReadOfTheRunsThatAskedThatFailsKeepsTheLimitAndFailsTheReads(t *testing.T) {
	t.Parallel()

	p := newPlaceRig(t, 1)
	p.manual = true
	p.start(t, placeFlow(askText, []string{"21"}, nil))
	p.asksSoon(t, "21")
	execStore(t, p.engine, `ALTER TABLE workflow_events RENAME TO events_away`)

	const cause = "read the runs that asked: "

	_, err := p.engine.freeSlots()
	require.ErrorContains(t, err, "count the open runs of the items queue: "+cause)

	_, err = p.engine.busyLogins(t.Context(), nil)
	require.ErrorContains(t, err, cause)

	p.h.tick(t)
	assert.Equal(t, 1, p.limit(itemsQueueName))
	assert.Contains(t, p.logged.String(), cause)

	execStore(t, p.engine, `ALTER TABLE events_away RENAME TO workflow_events`)
	p.h.tick(t)
	assert.Equal(t, 2, p.limit(itemsQueueName), "the next tick reads again")
}

func TestMoveItemsLimit_NamesTheQueueWhoseRunsItCannotList(t *testing.T) {
	t.Parallel()

	p := newPlaceRig(t, 1)
	p.manual = true
	p.start(t, placeFlow(askText, []string{"21"}, nil))
	p.asksSoon(t, "21")

	execStore(t, p.engine, `ALTER TABLE workflow_status RENAME COLUMN queue_name TO queue_away`)

	err := p.engine.moveItemsLimit(itemsQueueName)

	execStore(t, p.engine, `ALTER TABLE workflow_status RENAME COLUMN queue_away TO queue_name`)
	require.ErrorContains(t, err, "list the open runs of the items queue")
	assert.Equal(t, 1, p.limit(itemsQueueName), "a failed list writes no limit")
}

func TestPlaceStoreAsked_NamesTheOpenThatFailsAndReadsNothingWhenNil(t *testing.T) {
	t.Parallel()

	_, err := brokenPlaces(t).asked(t.Context())
	require.ErrorContains(t, err, "open the store to read the runs that asked")

	var none *placeStore

	asked, err := none.asked(t.Context())
	require.NoError(t, err)
	assert.Empty(t, asked)
}

func TestScanAsked_ARowThatHoldsNoIDFailsTheRead(t *testing.T) {
	t.Parallel()

	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	rows, err := db.QueryContext(t.Context(), "SELECT 'item-1-r1', 'ask' UNION ALL SELECT NULL, 'ask'")
	require.NoError(t, err)

	t.Cleanup(func() { require.NoError(t, rows.Close()) })

	asked, err := scanAsked(rows)
	require.ErrorContains(t, err, "read a run that asked")
	assert.Empty(t, asked, "a read that fails returns no run, not the runs before the failed row")
}

func TestNewEngine_RefusesANegativeMaxWaiting(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.opts.MaxWaiting = -1

	_, err := NewEngine(t.Context(), h.opts, h.deps())

	require.ErrorIs(t, err, errBadOptions)
	require.ErrorContains(t, err, "agents.max_waiting is -1: set it to 0 or more")
}

func TestMoveItemsLimit_NamesTheQueueThatItCannotRead(t *testing.T) {
	t.Parallel()

	require.ErrorContains(t, newHarness(t).engine(t).moveItemsLimit("items.99"), "read the items.99 queue")
}
