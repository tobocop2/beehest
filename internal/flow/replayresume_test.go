package flow

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// repliesPerCall makes start number n of each call answer with the text and session "<call>-start<n>". A call writes its output file from the start
// that need gives for it, and from its first start when need has no entry.
func (r *agentRig) repliesPerCall(need map[string]int) {
	var mu sync.Mutex

	starts := map[string]int{}
	r.h.agents.result = func(request AgentRequest) agent.Result {
		mu.Lock()
		starts[request.Call]++
		n := starts[request.Call]
		mu.Unlock()

		out := costing(1)
		out.Text = fmt.Sprintf("%s-start%d", request.Call, n)
		out.Session = out.Text

		name, _, _ := strings.Cut(strings.TrimPrefix(request.Call, "agent:"), "#")
		if n >= need[name] {
			r.put(outputPath(request.Prompt), `{"verdict":"file-of-`+out.Text+`"}`)
		}

		return out
	}
}

// childFailsOnce fails the first run of the command "child".
func (r *agentRig) childFailsOnce() {
	var failed atomic.Bool

	r.h.commands.before = func(_ context.Context, request CommandRequest) error {
		if request.Run[0] == "child" && failed.CompareAndSwap(false, true) {
			return errFake
		}

		return nil
	}
}

// lastRan returns the last command line that starts with first.
func (r *agentRig) lastRan(first string) string {
	all := r.h.commands.ran()
	for i := len(all) - 1; i >= 0; i-- {
		if strings.HasPrefix(all[i], first) {
			return all[i]
		}
	}

	return ""
}

// stepIDs lists the number and the name of each recorded step of the test run.
func stepIDs(t *testing.T, client *Client) []string {
	t.Helper()

	records, err := client.records(testRun)
	require.NoError(t, err)

	ids := make([]string, len(records))
	for i, record := range records {
		ids[i] = strconv.Itoa(record.StepID) + ":" + record.StepName
	}

	return ids
}

func declaredCall(name string, tries int) string {
	return name + ` = agent(model = "m", prompt = "prompts/a.md", outputs = ["verdict"], output_tries = ` + strconv.Itoa(tries) + `, name = "` + name + `")` + "\n"
}

// childFirstFlow spawns a child that fails on its first run, then runs body, and fails when the child failed.
func childFirstFlow(body string) string {
	return "def worker(item):\n    command(run = [\"child\"])\n\n" +
		"def main(item):\n    runs = spawn(items = [\"21\"], entry = \"worker\")\n" + indent(body) +
		"    if not gather(runs).results[0].ok:\n        fail(\"the child failed\")\n"
}

func indent(body string) string {
	return "    " + strings.ReplaceAll(strings.TrimSuffix(body, "\n"), "\n", "\n    ") + "\n"
}

// replaysAsRecorded resumes a run whose child failed and checks that each finished step comes back as it ran: the same results, the same
// steps, no new agent run, and the same cost.
func replaysAsRecorded(t *testing.T, rig *agentRig, body string, starts int) {
	t.Helper()

	rig.childFailsOnce()
	engine, client := rig.failedOnce(t, childFirstFlow(body), "the child failed")
	shown, steps, spent, kept := rig.lastRan("show"), stepIDs(t, client), spentOf(t, client), keptResults(t, engine)
	require.Len(t, kept, starts+3, "one kept result for each agent run, and one for the commit of each of the three accepted calls")
	require.Len(t, rig.h.agents.seen(), starts)

	_, err := resumeAndJoin(t, engine, client)

	require.NoError(t, err)
	assert.Equal(t, shown, rig.lastRan("show"), "each finished call keeps its own text, session and file")
	assert.Len(t, rig.h.agents.seen(), starts, "no finished call starts again")
	assert.Equal(t, steps, stepIDs(t, client)[:len(steps)], "the replay takes the steps of the record")
	assert.InDelta(t, spent, spentOf(t, client), 0)
	assert.InDelta(t, float64(starts), spentOf(t, client), 0, "the status shows what each agent run cost")
	assert.Equal(t, kept, keptResults(t, engine), "the rewind keeps the stream, and a replay adds nothing to it")

	for _, step := range stepIDs(t, client) {
		assert.NotContains(t, step, "writeStream", "a kept result takes no step number")
	}
}

// keptResults reads the kept read results of the test run.
func keptResults(t *testing.T, engine *Engine) []keptResult {
	t.Helper()

	kept, _, err := dbos.ReadStream[keptResult](engine.ctx, testRun, keptStream, dbos.WithReadStreamSnapshot())
	require.NoError(t, err)

	return kept
}

const showThree = `command(run = ["show", a.text, a.session, a.verdict, b.text, b.session, b.verdict, c.text, c.session, c.verdict])`

func TestResume_FinishedCallsAfterAnEarlierFailedStepKeepTheirResults(t *testing.T) {
	t.Parallel()

	for _, retried := range []string{"a", "c"} {
		for _, tries := range []int{1, 3} {
			for _, between := range []int{0, 2} {
				t.Run(fmt.Sprintf("%s takes %d tries, %d commands between", retried, tries, between), func(t *testing.T) {
					t.Parallel()

					rig := newAgentRig(t)
					rig.repliesPerCall(map[string]int{retried: tries})
					body := declaredCall("a", tries) + strings.Repeat(`command(run = ["x"])`+"\n", between) + declaredCall("b", tries) + declaredCall("c", tries) + showThree

					replaysAsRecorded(t, rig, body, 2+tries)
				})
			}
		}
	}
}

func TestResume_FinishedCallsReplayOnBothStores(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		body   string
		starts int
	}{
		"two calls with two tries": {declaredCall("a", 2) + declaredCall("b", 2) + declaredCall("c", 2) + showThree, 4},
		"a call in a loop": {"seen = []\nfor i in range(3):\n    " + declaredCall("a", 2) +
			"    seen.extend([a.text, a.verdict])\ncommand(run = [\"show\"] + seen)\n", 6},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			onBothStores(t, func(t *testing.T, rig *agentRig) {
				t.Helper()
				rig.repliesPerCall(map[string]int{"a": 2})
				replaysAsRecorded(t, rig, c.body, c.starts)
			})
		})
	}
}

func TestResume_ACallWhoseInputChangedRunsAgain(t *testing.T) {
	t.Parallel()

	const flow = "def worker(item):\n    command(run = [\"child\"])\n\n" +
		"def main(item):\n    ok = gather(spawn(items = [\"21\"], entry = \"worker\")).results[0].ok\n" +
		"    a = agent(model = \"m\", prompt = \"prompts/a.md\", inputs = {\"ok\": str(ok)}, outputs = [\"verdict\"], name = \"a\")\n" +
		"    command(run = [\"show\", a.text, a.verdict])\n" +
		"    if not ok:\n        fail(\"the child failed\")\n"

	rig := newAgentRig(t)
	rig.repliesPerCall(nil)
	rig.childFailsOnce()
	engine := rig.h.engine(t)
	_, err := engine.RunFile(testItem, testProject, flowFile(t, flow, "Child ok: {{ .ok }}. Write to {{ .output_file }}\n"), modeOff())
	require.ErrorContains(t, err, "the child failed")

	client := rig.h.client(t, testVersion)
	_, err = resumeAndJoin(t, engine, client)

	require.NoError(t, err)
	assert.Len(t, rig.h.agents.seen(), 2, "the other prompt takes a run of its own")
	assert.Equal(t, "show agent:a#1-start2 file-of-agent:a#1-start2", rig.lastRan("show"))
	assert.InDelta(t, 2, spentOf(t, client), 0, "both runs stay on record")
}

// wrappedHandle is a store handle that is not the context type of the workflow library, as a test hook is.
type wrappedHandle struct{ dbos.Context }

func TestResume_AFinishedCommitKeepsTheHeadThatItRecorded(t *testing.T) {
	t.Parallel()

	for name, change := range map[string]func(*Engine){
		"store handle as made": func(*Engine) {},
		"wrapped store handle": func(e *Engine) { e.ctx = wrappedHandle{e.ctx} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			keepsTheHeadOfEachCommit(t, change)
		})
	}
}

func keepsTheHeadOfEachCommit(t *testing.T, change func(*Engine)) {
	t.Helper()

	rig := commitRig(t)

	var starts atomic.Int32

	rig.h.agents.result = func(request AgentRequest) agent.Result {
		n := strconv.Itoa(int(starts.Add(1)))
		rig.put(filepath.Join(rig.dir, "f"+n+".txt"), n)
		rig.put(outputPath(request.Prompt), `{"commit_subject":"fix(a): `+n+`","commit_body":"Body."}`)

		return exited
	}
	rig.childFailsOnce()
	call := func(name string) string {
		return name + ` = agent(model = "m", prompt = "prompts/a.md", name = "` + name + `")` + "\n"
	}
	engine := rig.h.engineWith(t, change)
	// The resumed run ends at fail(): the workflow library cannot decode the result of a run through a wrapped handle.
	flow := childFirstFlow(call("a")+call("b")+`command(run = ["show", a.head_sha, str(a.committed), b.head_sha, str(b.committed)])`) + `    fail("stopped at the end")` + "\n"
	client := rig.failedOn(t, engine, flow, "the child failed")
	shown, tip := rig.lastRan("show"), rig.tip(t)
	heads := strings.Fields(shown)
	require.Len(t, heads, 5)
	require.NotEqual(t, heads[1], heads[3], "each call has the head of its own commit")

	_, err := resumeAndJoin(t, engine, client)

	require.ErrorContains(t, err, "stopped at the end")
	assert.Equal(t, shown, rig.lastRan("show"), "the head of the first call is not the head of the later one")
	assert.Equal(t, tip, rig.tip(t), "the replay commits nothing")
	assert.EqualValues(t, 2, starts.Load())
}

func TestResume_AFinishedPinnedStepStopsTheReplayAfterTheHeadMoved(t *testing.T) {
	t.Parallel()

	rig := commitRig(t)
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		if strings.HasPrefix(request.Call, "agent:b") {
			rig.put(filepath.Join(rig.dir, "moved.txt"), "moved")
		}

		rig.put(outputPath(request.Prompt), `{"verdict":"ok","commit_subject":"fix(b): move","commit_body":"Body."}`)

		return exited
	}
	rig.childFailsOnce()
	pinned := `a = agent(model = "m", prompt = "prompts/a.md", pin = "` + rig.head + `", outputs = ["verdict"], name = "a")` + "\n"
	engine, client := rig.failedOnce(t, childFirstFlow(pinned+`b = agent(model = "m", prompt = "prompts/a.md", name = "b")`+"\n"), "the child failed")

	_, err := resumeAndJoin(t, engine, client)

	require.ErrorContains(t, err, "the pin is "+rig.head)
}

// refuseRecord makes the store refuse the record of the first read of the call a, once the step body ran, until the returned function takes the refusal away.
func refuseRecord(t *testing.T, engine *Engine) (allow func()) {
	t.Helper()

	db, err := sql.Open("sqlite", filepath.Join(engine.dir, databaseFile)+"?_pragma=busy_timeout(30000)")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	_, err = db.ExecContext(t.Context(), `CREATE TRIGGER refuse_record BEFORE INSERT ON operation_outputs WHEN NEW.function_name = 'agent:a#1/read1' AND NEW.error IS NULL BEGIN SELECT RAISE(ABORT, 'refused record'); END`)
	require.NoError(t, err)

	return func() {
		_, err := db.ExecContext(t.Context(), `DROP TRIGGER refuse_record`)
		require.NoError(t, err)
	}
}

func TestResume_AResultKeptBeforeItsStepWasRecordedIsReadOnce(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.repliesPerCall(nil)
	engine := rig.h.engine(t)
	allow := refuseRecord(t, engine)
	flow := childlessFlow(declaredCall("a", 1) + `command(run = ["show", a.text, a.verdict])`)

	_, err := engine.RunFile(testItem, testProject, flowFile(t, flow, "Write to {{ .output_file }}\n"), modeOff())
	require.ErrorContains(t, err, "refused record")
	require.Len(t, keptResults(t, engine), 1, "the result was kept before the record failed")
	allow()

	client := rig.h.client(t, testVersion)
	_, err = resumeAndJoin(t, engine, client)

	require.NoError(t, err)
	assert.Equal(t, "show agent:a#1-start1 file-of-agent:a#1-start1", rig.lastRan("show"))
	assert.Len(t, rig.h.agents.seen(), 1)
	assert.Len(t, keptResults(t, engine), 2, "one for the read and one for the commit")
	assert.InDelta(t, 1, spentOf(t, client), 0)
}

func childlessFlow(body string) string {
	return "def main(item):\n" + indent(body)
}

// noStreams is a store whose streams cannot be read.
type noStreams struct{ dbos.Context }

func (noStreams) ReadStream(dbos.Client, string, string, ...dbos.ReadStreamOption) ([]any, bool, error) {
	return nil, false, errFake
}

func TestResume_AStoreThatCannotBeReadStopsTheReplay(t *testing.T) {
	t.Parallel()

	engine := newAgentRig(t).h.engine(t)
	broken := func(empty bool) *script {
		failing := &failingRead{Context: engine.ctx, at: 1, empty: empty}

		return &script{ctx: engine.ctx, e: &Engine{ctx: failing, dir: engine.dir}, in: ItemInput{Item: testItem}}
	}

	_, err := broken(false).ownRun(PhaseInput{})
	require.ErrorContains(t, err, "find the earlier agent runs")

	unread := &script{ctx: engine.ctx, e: engine}
	_, _, err = unread.keptOf(noStreams{engine.ctx}, "run")
	require.ErrorContains(t, err, "read the results of the agent runs")

	_, err = unread.readOnce(noStreams{engine.ctx}, agentArgs{}, PhaseOutput{}, false)
	require.ErrorContains(t, err, "read the results of the agent runs")

	require.ErrorContains(t, broken(false).cannotRepeat("agent:a#1"), "find the item tree")
	require.ErrorContains(t, broken(true).cannotRepeat("agent:a#1"), "then run beehest run "+testItem)
}

// forgetResults removes the kept results of the reads, which leaves the store as a build before this rule wrote it.
func forgetResults(t *testing.T, engine *Engine) {
	t.Helper()

	db, err := sql.Open("sqlite", "file:"+filepath.Join(engine.dir, databaseFile))
	require.NoError(t, err)

	defer func() { require.NoError(t, db.Close()) }()

	done, err := db.ExecContext(t.Context(), `DELETE FROM streams WHERE key = 'agent_results'`)
	require.NoError(t, err)

	removed, err := done.RowsAffected()
	require.NoError(t, err)
	require.Positive(t, removed)
}

func TestResume_ARunWithNoKeptResultKeepsTheStepsThatPassed(t *testing.T) {
	t.Parallel()

	for name, passes := range map[string]int{"at the first try": 1, "after a refused try": 2} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newAgentRig(t)
			rig.repliesPerCall(map[string]int{"a": passes})
			rig.childFailsOnce()
			flow := bodyFlow(declaredCall("a", 2) + `command(run = ["child"])` + "\n")
			engine, client := rig.failedOnce(t, flow, errFake.Error())
			forgetResults(t, engine)

			_, err := resumeAndJoin(t, engine, client)

			require.NoError(t, err)
			assert.Len(t, rig.h.agents.seen(), passes, "the resume goes back to the failed command only")
		})
	}
}

func TestResume_ARunWithNoKeptResultStopsAndNamesTheWayOn(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.repliesPerCall(map[string]int{"a": 2})
	rig.childFailsOnce()
	flow := childFirstFlow(declaredCall("a", 2) + `command(run = ["show", a.text])`)
	engine, client := rig.failedOnce(t, flow, "the child failed")
	forgetResults(t, engine)

	_, err := resumeAndJoin(t, engine, client)

	require.ErrorContains(t, err, "cannot repeat the finished step agent:a#1")
	require.ErrorContains(t, err, "beehest cancel "+testItem)
	require.ErrorContains(t, err, "beehest run "+testItem)
	assert.Len(t, rig.h.agents.seen(), 2, "the stop starts no agent")

	_, err = resumeAndJoin(t, engine, client)
	require.ErrorContains(t, err, "cannot repeat the finished step agent:a#1", "a second resume stops the same way")

	require.NoError(t, client.Cancel(testItem))
	_, err = engine.RunFile(testItem, testProject, flowFile(t, flow, "Write to {{ .output_file }}\n"), modeOff())

	require.NoError(t, err)
	assert.Len(t, rig.h.agents.seen(), 3, "the new attempt runs the call once")
}

func TestResume_ARefusedTryWithNoKeptResultRunsTheAgentAgain(t *testing.T) {
	t.Parallel()

	for name, tries := range map[string]int{"one try": 1, "two tries": 2} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newAgentRig(t)
			rig.repliesPerCall(map[string]int{"a": tries + 1})
			engine, client := rig.failedOnce(t, resumedFlow("output_tries = "+strconv.Itoa(tries)+", "), noOutput)
			forgetResults(t, engine)

			_, err := resumeAndJoin(t, engine, client)

			require.NoError(t, err)
			assert.Len(t, rig.h.agents.seen(), tries+1)
		})
	}
}

func TestResume_ItemsOfAGatherKeepTheirOwnCalls(t *testing.T) {
	t.Parallel()

	const flow = "def worker(item):\n    command(run = [\"child\"])\n    a = " +
		`agent(model = "m", prompt = "prompts/a.md", outputs = ["verdict"], output_tries = 2, name = "a")` + "\n\n" +
		"def main(item):\n    done = gather(spawn(items = [\"21\", \"22\"], entry = \"worker\"))\n" +
		"    b = " + `agent(model = "m", prompt = "prompts/a.md", outputs = ["verdict"], name = "b")` + "\n" +
		"    command(run = [\"show\", b.text, b.verdict])\n" +
		"    if [r for r in done.results if not r.ok]:\n        fail(\"a child failed\")\n"

	onBothStores(t, func(t *testing.T, rig *agentRig) {
		t.Helper()
		rig.repliesPerCall(nil)
		rig.childFailsOnce()
		engine, client := rig.failedOnce(t, flow, "a child failed")
		shown := rig.lastRan("show")

		_, err := resumeAndJoin(t, engine, client)

		require.NoError(t, err)
		assert.Equal(t, shown, rig.lastRan("show"))
		assert.Len(t, rig.h.agents.seen(), 3, "only the child that failed before its call runs one")
	})
}
