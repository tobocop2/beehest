package flow

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// The ends of one start of the stand-in agent of the tests of a resume.
const (
	endOK      = "ok"      // it writes its output file
	endNone    = "none"    // it writes no output file
	endBad     = "bad"     // it writes a file that fails its check
	endLimit   = "limit"   // a provider limit stops it, with no session
	endSession = "session" // a provider limit stops it, with a session
	endTurns   = "turns"   // the turn cap stops it
	endTrailer = "trailer" // it writes a commit message that is refused
	endEdits   = "edits"   // the agent CLI refuses its edits
)

const (
	againPrompt = "Write to {{ .output_file }}\n"
	againFails  = "the child failed"
)

// againRig is a rig whose agent ends each start as the test says and whose commands fail and edit as the test says.
type againRig struct {
	*agentRig

	mu sync.Mutex
	// ends are the ends of the starts of each call, by item and call name without its number: "12 a". A start after the last one ends as ok.
	ends map[string][]string
	// starts counts the starts of each call, and total counts all of them.
	starts map[string]int
	total  int
	// paid is what the agents of each item cost.
	paid map[string]float64
	// finished maps each numbered call that wrote an accepted output to the start that wrote it. again lists the finished calls that started an agent once more.
	finished map[string]string
	again    []string
	models   []string
	prompts  []string
	// childFails is the number of times that the command "child <item>" fails, by item.
	childFails map[string]int
	// heldChild, when set, is the item whose command "child" waits until the flow runs the command "release", which closes released.
	heldChild string
	released  chan struct{}
	release   func()
	// edits makes each "show" command change the tracked file.
	edits   bool
	tracked string
	lines   int
	shown   map[string]string
}

func newAgainRig(t *testing.T, base *agentRig, ends map[string][]string) *againRig {
	t.Helper()

	r := &againRig{agentRig: base, ends: ends, starts: map[string]int{}, paid: map[string]float64{}, finished: map[string]string{}, childFails: map[string]int{}, shown: map[string]string{}}
	r.released = make(chan struct{})
	r.release = sync.OnceFunc(func() { close(r.released) })
	r.tracked = filepath.Join(r.dir, "tracked.txt")
	r.h.agents.result = r.answer
	r.h.commands.before = r.command
	// The flows of these tests start agents, a run and its children to depth 2, and no gate.
	r.h.listenTo(append(agentQueues(), itemsQueueOf(0), itemsQueueOf(1), itemsQueueOf(2))...)

	// The folder of a killed process holds the file already.
	if _, err := os.Stat(r.tracked); err != nil {
		r.put(r.tracked, "one\n")
		gitIn(t, r.dir, "add", "tracked.txt")
		gitIn(t, r.dir, "commit", "-q", "-m", "a tracked file")
	}

	return r
}

// answer is one start of the stand-in agent. Its text and its file name the start, so a result that mixes two starts shows.
func (r *againRig) answer(q AgentRequest) agent.Result {
	r.mu.Lock()
	defer r.mu.Unlock()

	label, _, _ := strings.Cut(strings.TrimPrefix(q.Call, "agent:"), "#")
	key, numbered := q.Item+" "+label, q.Item+" "+q.Call

	if _, done := r.finished[numbered]; done {
		r.again = append(r.again, numbered)
	}

	r.total++
	nth := r.starts[key]
	r.starts[key]++
	r.models, r.prompts = append(r.models, q.Model), append(r.prompts, q.Prompt)

	end := endOK
	if nth < len(r.ends[key]) {
		end = r.ends[key][nth]
	}

	out := costing(1)
	out.Text = fmt.Sprintf("%s-start%d", strings.ReplaceAll(key, " ", "-"), nth+1)
	out.Session = "sess-" + out.Text

	r.paid[q.Item]++

	switch end {
	case endLimit:
		return costlyLimit("")
	case endSession:
		return costlyLimit(out.Session)
	}

	r.end(q, end, numbered, &out)

	return out
}

// costlyLimit is a run that a provider limit stopped after it cost a dollar.
func costlyLimit(session string) agent.Result {
	out := limitedIn(session)
	out.Cost = 1

	return out
}

// end writes what a start that no limit stopped leaves.
func (r *againRig) end(q AgentRequest, end, numbered string, out *agent.Result) {
	file := outputPath(q.Prompt)

	switch end {
	case endOK, endTurns:
		if end == endTurns {
			out.Outcome = agent.OutcomeTurnCap
		}

		r.finished[numbered] = out.Text
		if strings.HasSuffix(file, ".json") {
			r.put(file, `{"verdict":"file-of-`+out.Text+`"}`)
		}
	case endBad:
		r.put(file, `{"verdict":3}`)
	case endTrailer:
		r.put(filepath.Join(r.dir, "a.txt"), out.Text)
		r.put(file, `{"verdict":"x","commit_subject":"fix(a): x","commit_body":"Body.\n\n`+signedOff+`"}`)
	case endEdits:
		out.Denials = []agent.Denial{{Tool: "Edit", Target: filepath.Join(r.dir, "a.txt"), Edit: true}}
	}
}

// command fails "child <item>", or "child" in the run of an item, as often as the test says, and records each "show <key> <values>".
func (r *againRig) command(ctx context.Context, q CommandRequest) error {
	if q.Run[0] == "child" && q.Item == r.heldChild {
		select {
		case <-r.released:
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	switch q.Run[0] {
	case "child":
		if item := append(slices.Clone(q.Run), q.Item)[1]; r.childFails[item] > 0 {
			r.childFails[item]--

			return errFake
		}
	case "release":
		r.release()
	case "show":
		r.shown[q.Run[1]] = strings.Join(q.Run[1:], " ")

		if r.edits {
			r.lines++
			r.put(r.tracked, strings.Repeat("a later step\n", r.lines))
		}
	}

	return nil
}

// againState is what a user sees of a run: the last values that each call returned, and the starts of agents that it paid for.
type againState struct {
	shown string
	total int
}

func (r *againRig) state() againState {
	r.mu.Lock()
	defer r.mu.Unlock()

	return againState{shown: strings.Join(slices.Sorted(maps.Values(r.shown)), " | "), total: r.total}
}

// holds checks the rule of every resume: keepsResults, and the status counts what the agents cost.
func (r *againRig) holds(t *testing.T, client *Client) {
	t.Helper()
	r.keepsResults(t)

	r.mu.Lock()
	paid := r.paid[testItem]
	r.mu.Unlock()

	view, err := client.Steps(testRun)
	require.NoError(t, err)

	require.InDelta(t, paid, view.Spent.Cost, 0.001, "the status shows what the agents of the run cost")
}

// keepsResults checks that no finished call started an agent again and that no result mixes two starts.
func (r *againRig) keepsResults(t *testing.T) {
	t.Helper()

	r.mu.Lock()
	again := slices.Clone(r.again)
	r.mu.Unlock()

	require.Empty(t, again, "a finished call started an agent again")
	r.mixesNoStarts(t)
}

// mixesNoStarts checks that no result has the text of one start and the file of another.
func (r *againRig) mixesNoStarts(t *testing.T) {
	t.Helper()

	r.mu.Lock()
	shown := maps.Clone(r.shown)
	r.mu.Unlock()

	for _, line := range shown {
		if words := strings.Fields(line); len(words) > 2 {
			require.Equal(t, "file-of-"+words[1], words[2], "the text and the file of a result come from two starts: %s", line)
		}
	}
}

// eachStore runs test on SQLite and on Postgres.
func eachStore(t *testing.T, test func(t *testing.T, rig *agentRig)) {
	t.Helper()

	eachStoreOf(t, newAgentRig, test)
}

func eachStoreOf(t *testing.T, rigOf func(*testing.T) *agentRig, test func(t *testing.T, rig *agentRig)) {
	t.Helper()

	t.Run("sqlite", func(t *testing.T) {
		t.Parallel()
		test(t, rigOf(t))
	})
	t.Run("postgres", func(t *testing.T) {
		t.Parallel()

		rig := rigOf(t)
		rig.h.opts.Database = storetest.NewPostgres(t)
		rig.h.fresh(t)
		test(t, rig)
	})
}

// againCall is an agent call of the name with a declared output, and a command that shows its text and its output.
func againCall(name, more string) string {
	return name + ` = agent(model = "m", prompt = "prompts/a.md", outputs = ["verdict"], ` + more + `name = "` + name + `")` + "\n" +
		`command(run = ["show", "` + name + `", ` + name + `.text, ` + name + ".verdict])\n"
}

// againFlow is a flow whose main runs body. worker is the child 21, which runs the command "child 21".
func againFlow(body string) string {
	return "def worker(item):\n    command(run = [\"child\", \"21\"])\n\n" + bodyFlow(body)
}

const (
	againSpawn   = `runs = spawn(items = ["21"], entry = "worker")` + "\n"
	againGather  = "if not gather(runs, failure = \"return\").results[0].ok:\n    fail(\"" + againFails + "\")\n"
	againHandled = `ok = gather(spawn(items = ["21"], entry = "worker"), failure = "return").results[0].ok` + "\n"
	againEnd     = "if not ok:\n    fail(\"" + againFails + "\")\n"
)

// fails runs the flow to its first failure.
func (r *againRig) fails(t *testing.T, flow, want string) (*Engine, *Client, string) {
	t.Helper()

	file := flowFile(t, flow, againPrompt)
	engine := r.h.engine(t)
	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.ErrorContains(t, err, want)
	printStateIfTheTestFails(t, engine, err, func() string { return "" })

	return engine, r.h.client(t, testVersion), file
}

func TestResumeAgain_ARefusedLastTryGetsOneNewTryOnEachResume(t *testing.T) {
	t.Parallel()

	for tries := 1; tries <= 3; tries++ {
		for _, end := range []string{endNone, endBad} {
			t.Run(fmt.Sprintf("%s, %d tries", end, tries), func(t *testing.T) {
				t.Parallel()
				eachStore(t, func(t *testing.T, base *agentRig) {
					t.Helper()

					rig := newAgainRig(t, base, map[string][]string{"12 a": slices.Repeat([]string{end}, tries+2)})
					flow := againFlow(`command(run = ["first"])` + "\n" + againCall("a", "output_tries = "+strconv.Itoa(tries)+", "))
					engine, client, _ := rig.fails(t, flow, "output")
					require.Equal(t, tries, rig.state().total, "the run makes its own tries")

					for more := 1; more <= 2; more++ {
						_, err := resumeAndJoin(t, engine, client)
						require.Error(t, err)
						require.Equal(t, tries+more, rig.state().total, "each resume starts one agent")
						rig.holds(t, client)
					}

					_, err := resumeAndJoin(t, engine, client)
					require.NoError(t, err)
					require.Equal(t, tries+3, rig.state().total)
					rig.holds(t, client)

					start := fmt.Sprintf("12-a-start%d", tries+3)
					assert.Equal(t, []string{"first", "show a " + start + " file-of-" + start}, rig.h.commands.ran(), "the step before the call ran once")
				})
			})
		}
	}
}

func TestResumeAgain_ARefusedCommitMessageAndRefusedEditsGetANewTry(t *testing.T) {
	t.Parallel()

	for _, end := range []string{endTrailer, endEdits} {
		t.Run(end, func(t *testing.T) {
			t.Parallel()
			eachStoreOf(t, commitRig, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newAgainRig(t, base, map[string][]string{"12 a": {end}})
				engine, client, _ := rig.fails(t, againFlow(againCall("a", "")), "")

				_, err := resumeAndJoin(t, engine, client)
				require.NoError(t, err)
				require.Equal(t, 2, rig.state().total)
				rig.holds(t, client)
			})
		})
	}
}

// TestResumeAgain_CallsThatFinishedBeforeTheReadOfAFailedChildAreNotWalked moves the read of the failed child away from its start, by the tries of the first call and by the steps between the calls.
func TestResumeAgain_CallsThatFinishedBeforeTheReadOfAFailedChildAreNotWalked(t *testing.T) {
	t.Parallel()

	for tries := 1; tries <= 3; tries++ {
		for between := range 4 {
			t.Run(fmt.Sprintf("%d tries, %d steps between", tries, between), func(t *testing.T) {
				t.Parallel()
				eachStore(t, func(t *testing.T, base *agentRig) {
					t.Helper()

					more := "output_tries = " + strconv.Itoa(tries) + ", "
					rig := newAgainRig(t, base, map[string][]string{"12 a": slices.Repeat([]string{endNone}, tries-1)})
					rig.childFails["21"] = 1
					flow := againFlow(againSpawn + againCall("a", more) + strings.Repeat("command(run = [\"x\"])\n", between) + againCall("b", more) + againCall("c", more) + againGather)
					engine, client, _ := rig.fails(t, flow, againFails)
					first, before := rig.state(), againStarts(t, engine)

					_, err := resumeAndJoin(t, engine, client)
					require.NoError(t, err)
					require.Equal(t, first, rig.state())
					require.Equal(t, before, againStarts(t, engine), "the records of the finished calls stay in place")
					rig.holds(t, client)
				})
			})
		}
	}
}

// againStarts lists the step id and the id of each agent run that the test run recorded.
func againStarts(t *testing.T, engine *Engine) []string {
	t.Helper()

	steps, err := dbos.GetWorkflowSteps(engine.ctx, testRun)
	require.NoError(t, err)

	var starts []string

	for _, step := range steps {
		if step.StepName == phaseName {
			starts = append(starts, fmt.Sprintf("%d %s", step.StepID, step.ChildWorkflowID))
		}
	}

	return starts
}

// againCases are the calls that finished before a failure of the run.
var againCases = map[string]struct {
	body  string
	ends  map[string][]string
	edits bool
}{
	"a limit with no session":                  {body: againCall("a", ""), ends: map[string][]string{"12 a": {endLimit}}},
	"a limit with no session, a later edit":    {body: againCall("a", ""), ends: map[string][]string{"12 a": {endLimit}}, edits: true},
	"a limit with a session, a later edit":     {body: againCall("a", ""), ends: map[string][]string{"12 a": {endSession}}, edits: true},
	"a limit, a refused try, a later edit":     {body: againCall("a", "output_tries = 2, "), ends: map[string][]string{"12 a": {endLimit, endNone}}, edits: true},
	"the good try in the middle of three":      {body: againCall("a", "output_tries = 3, "), ends: map[string][]string{"12 a": {endNone}}},
	"the good try is the last of three":        {body: againCall("a", "output_tries = 3, "), ends: map[string][]string{"12 a": {endNone, endBad}}},
	"text only, a limit, a later edit":         {body: `a = agent(model = "m", prompt = "prompts/a.md", edits = False, name = "a")` + "\n" + `command(run = ["show", "a", a.text])` + "\n", ends: map[string][]string{"12 a": {endLimit}}, edits: true},
	"a fallback model after the turn cap":      {body: `a = agent(model = "m", prompt = "prompts/a.md", edits = False, name = "a")` + "\nif a.stop != \"\":\n    a = agent(model = \"m2\", prompt = \"prompts/a.md\", outputs = [\"verdict\"], name = \"a\")\n" + `command(run = ["show", "a", a.text, a.verdict])` + "\n", ends: map[string][]string{"12 a": {endTurns, endLimit}}, edits: true},
	"the same call in a loop":                  {body: "for i in range(3):\n    a = agent(model = \"m\", prompt = \"prompts/a.md\", outputs = [\"verdict\"], name = \"a\")\n    command(run = [\"show\", str(i), a.text, a.verdict])\n", ends: map[string][]string{"12 a": {endOK, endLimit}}, edits: true},
	"a call in the session of the call before": {body: againCall("a", "") + againCall("b", "resume = a.session, "), ends: map[string][]string{"12 a": {endLimit}}, edits: true},
}

// TestResumeAgain_AFinishedCallKeepsItsResult reads the failed child before the calls when the workflow handles the failure, and else after them.
func TestResumeAgain_AFinishedCallKeepsItsResult(t *testing.T) {
	t.Parallel()

	for name, c := range againCases {
		for _, handled := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, handled %t", name, handled), func(t *testing.T) {
				t.Parallel()
				eachStore(t, func(t *testing.T, base *agentRig) {
					t.Helper()

					rig := newAgainRig(t, base, c.ends)
					rig.edits = c.edits
					rig.childFails["21"] = 2
					flow := againFlow(againSpawn + c.body + againGather)

					if handled {
						flow = againFlow(againHandled + c.body + againEnd)
					}

					engine, client, _ := rig.fails(t, flow, againFails)
					first := rig.state()

					_, err := resumeAndJoin(t, engine, client)
					require.ErrorContains(t, err, againFails, "the child fails twice")
					require.Equal(t, first, rig.state())

					_, err = resumeAndJoin(t, engine, client)
					require.NoError(t, err)
					require.Equal(t, first, rig.state())
					rig.holds(t, client)
				})
			})
		}
	}
}

// TestResumeAgain_AWalkedCallThatAsksForSomethingElseStartsANewAgent changes what the call asks for before the resume. A call that the resume does not walk again keeps its result.
func TestResumeAgain_AWalkedCallThatAsksForSomethingElseStartsANewAgent(t *testing.T) {
	t.Parallel()

	text := `a = agent(model = MODEL, prompt = "prompts/a.md", edits = False, name = "a")` + "\n" + `command(run = ["show", "a", a.text])` + "\n"
	declared := strings.Replace(againCall("a", ""), `"m"`, "MODEL", 1)

	for name, c := range map[string]struct {
		body, model, prompt string
		handled             bool
		starts              int
	}{
		"model, declared output":         {body: declared, model: `"m" if ok else "m2"`, handled: true, starts: 2},
		"model, text only":               {body: text, model: `"m" if ok else "m2"`, handled: true, starts: 2},
		"prompt file, declared output":   {body: declared, model: `"m"`, prompt: "Other. ", handled: true, starts: 2},
		"prompt file, text only":         {body: text, model: `"m"`, prompt: "Other. ", handled: true, starts: 2},
		"prompt file, call not walked":   {body: declared, model: `"m"`, prompt: "Other. ", starts: 1},
		"same ask, a rerun after limits": {body: declared, model: `"m"`, handled: true, starts: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newAgainRig(t, base, map[string][]string{"12 a": {endLimit}})
				rig.edits = true
				rig.childFails["21"] = 1
				body := strings.Replace(c.body, "MODEL", c.model, 1)
				flow := againFlow(againSpawn + body + againGather)

				if c.handled {
					flow = againFlow(againHandled + body + againEnd)
				}

				engine, client, file := rig.fails(t, flow, againFails)
				require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(file), "prompts", "a.md"), []byte(c.prompt+againPrompt), 0o600))
				rig.finished = map[string]string{}

				_, err := resumeAndJoin(t, engine, client)
				require.NoError(t, err)
				rig.holds(t, client)
				// The first of the starts met the limit.
				require.Equal(t, c.starts+1, rig.state().total)
				assert.Contains(t, rig.state().shown, fmt.Sprintf("a 12-a-start%d", c.starts+1))
			})
		})
	}
}

// TestResumeAgain_ACallThatTheResumeSkipsMovesNoFinishedCall has a call that only the failure of the child starts. The resume skips it, so each later call has another step number.
func TestResumeAgain_ACallThatTheResumeSkipsMovesNoFinishedCall(t *testing.T) {
	t.Parallel()

	fix := "if not ok:\n    agent(model = \"m\", prompt = \"prompts/a.md\", edits = False, name = \"fix\")\n"
	loop := "for i in range(3):\n    " + againCall("a", "")

	for name, c := range map[string]struct {
		body string
		ends map[string][]string
	}{
		"one call":                    {body: againCall("a", "")},
		"two calls":                   {body: againCall("a", "") + againCall("b", "")},
		"a bad file before the good":  {body: againCall("a", "output_tries = 2, ") + againCall("b", ""), ends: map[string][]string{"12 a": {endBad}}},
		"a limit before the good run": {body: againCall("a", "") + againCall("b", ""), ends: map[string][]string{"12 a": {endLimit}}},
		"a loop":                      {body: loop},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newAgainRig(t, base, c.ends)
				rig.childFails["21"], rig.edits = 1, true
				engine, client, _ := rig.fails(t, againFlow(againHandled+fix+c.body+againEnd), againFails)
				first := rig.state()

				_, err := resumeAndJoin(t, engine, client)
				require.NoError(t, err)
				require.Equal(t, first, rig.state())
				require.Empty(t, rig.again)
			})
		})
	}
}

// movedFlow is a flow that handles the failure of the child 22 and then reuses the child 23, which succeeded: a walk records no start of 23, so each later step number moves down.
func movedFlow(body string) string {
	return "def worker22(item):\n    command(run = [\"child\", \"22\"])\n\ndef worker23(item):\n    command(run = [\"child\", \"23\"])\n\n" + bodyFlow(
		"ok = gather(spawn(items = [\"22\"], entry = \"worker22\"), failure = \"return\").results[0].ok\n"+
			"gather(spawn(items = [\"23\"], entry = \"worker23\"), failure = \"return\")\n"+body+againEnd)
}

// TestResumeAgain_AMovedCallKeepsTheCostOfEachOfItsTries walks a finished call at other step numbers. The status counts its refused and its limited agent runs too.
func TestResumeAgain_AMovedCallKeepsTheCostOfEachOfItsTries(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		ends []string
		body string
	}{
		"refused tries":                {ends: []string{endBad, endNone}},
		"a limit":                      {ends: []string{endLimit}},
		"a limit with a session":       {ends: []string{endSession}},
		"limits between refused tries": {ends: []string{endLimit, endBad, endSession, endNone}},
		"a loop":                       {ends: []string{endBad, endOK, endLimit, endOK, endNone}, body: "for i in range(3):\n    " + strings.Replace(againCall("f", "output_tries = 3, "), "\n", "\n    ", 1)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newAgainRig(t, base, map[string][]string{"12 f": c.ends})
				rig.childFails["22"], rig.edits = 2, true
				engine, client, _ := rig.fails(t, movedFlow(cmp.Or(c.body, againCall("f", "output_tries = 3, "))), againFails)
				first, before := rig.state(), againStarts(t, engine)
				rig.holds(t, client)

				_, err := resumeAndJoin(t, engine, client)
				require.ErrorContains(t, err, againFails, "the child fails twice")
				require.NotEqual(t, before, againStarts(t, engine), "the step numbers moved")
				require.Equal(t, first, rig.state())
				rig.holds(t, client)

				_, err = resumeAndJoin(t, engine, client)
				require.NoError(t, err)
				require.Equal(t, first, rig.state())
				rig.holds(t, client)
			})
		})
	}
}

// TestResumeAgain_AMovedRefusedCallGetsOneNewTryOnEachResume has a call whose refused output ended the run after a child failed. The first new try fails too.
func TestResumeAgain_AMovedRefusedCallGetsOneNewTryOnEachResume(t *testing.T) {
	t.Parallel()

	for name, ends := range map[string][]string{
		"refused tries": {endNone, endBad, endNone}, "a limit in one try": {endNone, endLimit, endBad, endNone},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newAgainRig(t, base, map[string][]string{"12 f": ends})
				rig.childFails["22"] = 1
				engine, client, _ := rig.fails(t, movedFlow(againCall("f", "output_tries = 2, ")), "output")
				before := againStarts(t, engine)
				require.Equal(t, len(ends)-1, rig.state().total)

				_, err := resumeAndJoin(t, engine, client)
				require.ErrorContains(t, err, noFile)
				require.Equal(t, len(ends), rig.state().total, "the resume starts one agent")

				after := againStarts(t, engine)
				require.Len(t, after, len(ends))
				require.NotEqual(t, before, after[:len(before)], "the step numbers moved")
				rig.holds(t, client)

				_, err = resumeAndJoin(t, engine, client)
				require.NoError(t, err)
				require.Equal(t, len(ends)+1, rig.state().total)
				rig.holds(t, client)
			})
		})
	}
}

// TestResumeAgain_AWalkCountsTheTriesOfAnEarlierPromptOnce changes the prompt of a call, so the first resume starts it anew. The later resumes walk only the new agent run, which holds the cost of the old ones.
func TestResumeAgain_AWalkCountsTheTriesOfAnEarlierPromptOnce(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		more, fails string
		ends        []string
		starts      int
	}{
		"a finished call":                     {fails: againFails, starts: 2},
		"a finished call after refused tries": {more: "output_tries = 3, ", fails: againFails, ends: []string{endBad, endNone}, starts: 4},
		"a refused call":                      {fails: "output", ends: []string{endBad}, starts: 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newAgainRig(t, base, map[string][]string{"12 f": c.ends})
				rig.childFails["21"] = 3
				engine, client, file := rig.fails(t, againFlow(againHandled+againCall("f", c.more)+againEnd), c.fails)
				require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(file), "prompts", "a.md"), []byte("Other. "+againPrompt), 0o600))
				rig.finished = map[string]string{}

				for range 2 {
					_, err := resumeAndJoin(t, engine, client)
					require.ErrorContains(t, err, againFails)
					require.Equal(t, c.starts, rig.state().total)
					rig.holds(t, client)
				}

				_, err := resumeAndJoin(t, engine, client)
				require.NoError(t, err)
				require.Equal(t, c.starts, rig.state().total)
				rig.holds(t, client)
			})
		})
	}
}

// shiftWorker holds two children: lane runs one agent call and then the command "child", and bare runs only the command.
const shiftWorker = "def lane(item):\n    a = agent(model = \"m\", prompt = \"prompts/a.md\", outputs = [\"verdict\"], name = \"lane\")\n    command(run = [\"child\"])\n\n" +
	"def bare(item):\n    command(run = [\"child\"])\n\n"

// TestResumeAgain_AWaitForFailedChildrenKeepsTheFinishedCalls resumes flows whose waits read failed children. Some waits take other steps in the walk than in the run.
func TestResumeAgain_AWaitForFailedChildrenKeepsTheFinishedCalls(t *testing.T) {
	t.Parallel()

	const checks = "ok = all([r.ok for r in done.results])\n"

	for name, c := range map[string]struct {
		body  string
		fails map[string]int
		// starts is the number of agent runs of the children.
		starts int
		// same is true for a walk that takes the same steps.
		same bool
		// held is the child that waits for the command "release" of the body.
		held string
	}{
		"a first_of before the gather": {
			// The child 23 ends after the first first_of, so one look never returns both children and leaves the second first_of without a run.
			body:   "runs = spawn(items = [\"22\", \"23\"], entry = \"lane\", name = \"fan\")\nfirst_of(runs = runs, name = \"w\")\ncommand(run = [\"release\"])\ndone = gather(runs, failure = \"return\")\n" + checks + "if not ok:\n    first_of(runs = runs, name = \"w\")\n",
			fails:  map[string]int{"22": 1},
			starts: 2,
			held:   "23",
		},
		"a gather that starts a child again": {
			body:   "done = gather(spawn(items = [\"22\", \"23\"], entry = \"bare\", retries = 1, name = \"fan\"), failure = \"return\")\n" + checks + "if not ok:\n    command(run = [\"x\"])\n",
			fails:  map[string]int{"22": 2},
			starts: 0,
		},
		"a swarm with two failed children": {
			body:   "done = gather(spawn(items = [\"21\", \"22\", \"23\", \"24\", \"25\"], entry = \"lane\", name = \"fan\"), failure = \"return\")\n" + checks,
			fails:  map[string]int{"22": 1, "24": 1},
			starts: 5,
			same:   true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newAgainRig(t, base, map[string][]string{"12 f": {endBad, endLimit}})
				rig.childFails, rig.heldChild = maps.Clone(c.fails), c.held
				engine, client, _ := rig.fails(t, shiftWorker+bodyFlow(c.body+againCall("f", "output_tries = 2, ")+againCall("g", "")+againEnd), againFails)
				first, before := rig.state(), againStarts(t, engine)
				require.Equal(t, c.starts+4, first.total)
				rig.holds(t, client)

				_, err := resumeAndJoin(t, engine, client)
				require.NoError(t, err)
				require.Equal(t, c.same, slices.Equal(before, againStarts(t, engine)), "the step numbers moved")
				require.Equal(t, first, rig.state())
				rig.holds(t, client)
			})
		})
	}
}

func TestResumeAgain_AFinishedCallKeepsItsCommit(t *testing.T) {
	t.Parallel()

	for _, handled := range []bool{false, true} {
		t.Run(fmt.Sprintf("handled %t", handled), func(t *testing.T) {
			t.Parallel()
			eachStoreOf(t, commitRig, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newAgainRig(t, base, nil)
				rig.childFails["21"] = 1
				answer := rig.h.agents.result
				rig.h.agents.result = func(q AgentRequest) agent.Result {
					out := answer(q)
					rig.put(filepath.Join(rig.dir, "a.txt"), out.Text)
					rig.put(outputPath(q.Prompt), `{"verdict":"file-of-`+out.Text+`","commit_subject":"fix(a): x","commit_body":"Body."}`)

					return out
				}
				calls := againCall("a", "") + `command(run = ["commit", a.head_sha, str(a.committed)])` + "\n"
				flow := againFlow(againSpawn + calls + againGather)

				if handled {
					flow = againFlow(againHandled + calls + againEnd)
				}

				engine, client, _ := rig.fails(t, flow, againFails)
				head := gitIn(t, rig.dir, "rev-parse", "HEAD")

				_, err := resumeAndJoin(t, engine, client)
				require.NoError(t, err)
				rig.holds(t, client)
				assert.Equal(t, head, gitIn(t, rig.dir, "rev-parse", "HEAD"), "the resume makes no commit")

				for _, line := range rig.h.commands.ran() {
					if strings.HasPrefix(line, "commit ") {
						assert.Equal(t, "commit "+head+" True", line, "each walk returns the commit of the call")
					}
				}
			})
		})
	}
}

// againLane is the function work<item>: it handles the failure of its child, and an agent call finishes before it fails.
func againLane(item, child string) string {
	return "def worker" + child + "(item):\n    command(run = [\"child\", \"" + child + "\"])\n\n" +
		"def work" + item + "(item):\n    ok = gather(spawn(items = [\"" + child + "\"], entry = \"worker" + child + "\"), failure = \"return\").results[0].ok\n" +
		"    a = agent(model = \"m\", prompt = \"prompts/a.md\", outputs = [\"verdict\"], output_tries = 2, name = \"a\")\n" +
		"    command(run = [\"show\", \"" + item + "\", a.text, a.verdict])\n    if not ok:\n        fail(\"the child failed\")\n\n"
}

func TestResumeAgain_TwoItemsSideBySideAndAChildRunKeepTheirFinishedCalls(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newAgainRig(t, base, map[string][]string{"22 a": {endLimit}, "23 a": {endNone}, "12 a": {endLimit}})
		rig.edits = true
		rig.childFails["32"], rig.childFails["33"] = 1, 1
		flow := againLane("22", "32") + againLane("23", "33") +
			"def main(item):\n    runs = spawn(items = [\"22\"], entry = \"work22\", name = \"one\").runs + spawn(items = [\"23\"], entry = \"work23\", name = \"two\").runs\n    a = agent(model = \"m\", prompt = \"prompts/a.md\", outputs = [\"verdict\"], name = \"a\")\n" +
			"    command(run = [\"show\", \"main\", a.text, a.verdict])\n    if not all([one.ok for one in gather(runs, failure = \"return\").results]):\n        fail(\"the child failed\")\n"
		engine, client, _ := rig.fails(t, flow, againFails)
		first := rig.state()

		_, err := resumeAndJoin(t, engine, client)
		require.NoError(t, err)
		require.Equal(t, first, rig.state())
		rig.holds(t, client)
	})
}

// TestResumeAgain_ARefusedCallAfterAFailedChildGetsItsTryInTheSameResume has both failures at once: a child that the run never read, and a refused output.
func TestResumeAgain_ARefusedCallAfterAFailedChildGetsItsTryInTheSameResume(t *testing.T) {
	t.Parallel()

	for name, flow := range map[string]string{
		"not read": againFlow(againSpawn + `command(run = ["wait"])` + "\n" + againCall("a", "") + againCall("b", "") + againGather),
		"handled":  againFlow(againHandled + againCall("a", "") + againCall("b", "") + againEnd),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newAgainRig(t, base, map[string][]string{"12 b": {endNone}})
				rig.childFails["21"] = 1
				engine, client, _ := rig.fails(t, flow, noFile)

				_, err := resumeAndJoin(t, engine, client)
				require.NoError(t, err)
				require.Equal(t, 3, rig.state().total, "a once, b twice")
				rig.holds(t, client)
			})
		})
	}
}

const noFile = "the agent wrote no output file"

// TestResumeAgain_TheNewTryNeverTakesTheResultOfAnAgentOfFinish has an agent call in finish, whose records the resume drops: the new try reaches their step numbers.
func TestResumeAgain_TheNewTryNeverTakesTheResultOfAnAgentOfFinish(t *testing.T) {
	t.Parallel()

	for undos := range 4 {
		t.Run(fmt.Sprintf("%d steps before it", undos), func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newAgainRig(t, base, map[string][]string{"12 a": {endNone, endNone}})
				flow := againFlow(againCall("a", "")) + "\ndef finish(item):\n" + strings.Repeat("    command(run = [\"tidy\"])\n", undos) +
					"    " + strings.ReplaceAll(strings.TrimSpace(againCall("z", "")), "\n", "\n    ") + "\n"
				engine, client, _ := rig.fails(t, flow, noFile)

				_, err := resumeAndJoin(t, engine, client)
				require.ErrorContains(t, err, noFile)

				_, err = resumeAndJoin(t, engine, client)
				require.NoError(t, err)
				assert.Contains(t, rig.state().shown, "a 12-a-start3 file-of-12-a-start3")
				assert.Equal(t, 3, rig.starts["12 a"])
			})
		})
	}
}

func TestResumeAgain_ARunThatCancelEndedGetsItsNewTry(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newAgainRig(t, base, map[string][]string{"12 a": {endNone}})
		engine, client, _ := rig.fails(t, againFlow(againCall("a", "")), noFile)
		require.NoError(t, client.Cancel(testItem))

		_, err := resumeAndJoin(t, engine, client)
		require.NoError(t, err)
		require.Equal(t, 2, rig.state().total)
		rig.holds(t, client)
	})
}

// TestResumeAgain_AChangedModelReachesTheNewTryAndNoFinishedCall changes the workflow file between the run and the resume.
func TestResumeAgain_AChangedModelReachesTheNewTryAndNoFinishedCall(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newAgainRig(t, base, map[string][]string{"12 b": {endNone}})
		flow := againFlow(againCall("a", "") + againCall("b", ""))
		engine, client, file := rig.fails(t, flow, noFile)
		require.NoError(t, os.WriteFile(file, []byte(strings.ReplaceAll(flow, `model = "m"`, `model = "m2"`)), 0o600))
		require.NoError(t, client.ResumeOnThisFile(testItem))

		handle, err := dbos.RetrieveWorkflow[ItemResult](engine.ctx, testRun)
		require.NoError(t, err)

		_, err = resultOfHandle(t, engine.ctx, handle)
		require.NoError(t, err)
		rig.holds(t, client)
		assert.Equal(t, []string{"m", "m", "m2"}, rig.models)
	})
}

func TestResumeAgain_ARunAtItsCapStopsAndStartsNoAgent(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()
		base.h.opts.MaxRunBudget = 1.5
		rig := newAgainRig(t, base, map[string][]string{"12 a": {endNone, endNone, endNone}})
		engine, client, _ := rig.fails(t, againFlow(againCall("a", "")), noFile)

		_, err := resumeAndJoin(t, engine, client)
		require.ErrorContains(t, err, noFile, "1 spent is under the cap, so the try runs")

		require.NoError(t, client.Resume(testItem))
		waitOn(t, waiting[struct{}]{what: "the resumed run to stop on the cap", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) {
			return struct{}{}, stoppedRun(t, client, testRun) != nil, nil
		}})
		assert.Equal(t, 2, rig.state().total, "no agent starts past the cap")
	})
}

// TestResumeAgain_AForkAfterAResumeStartsAtItsStep forks a run whose resume gave a new try, from the step after the call.
func TestResumeAgain_AForkAfterAResumeStartsAtItsStep(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newAgainRig(t, base, map[string][]string{"12 a": {endNone}})
		rig.childFails["21"] = 2
		flow := againFlow(againCall("a", "") + `command(run = ["child", "21"], name = "last")` + "\n")
		engine, client, _ := rig.fails(t, flow, noFile)

		_, err := resumeAndJoin(t, engine, client)
		require.Error(t, err)

		id, err := client.Fork(ForkRequest{Run: testRun, Step: "command:last#2"})
		require.NoError(t, err)

		handle, err := dbos.RetrieveWorkflow[ItemResult](engine.ctx, id)
		require.NoError(t, err)

		_, err = resultOfHandle(t, engine.ctx, handle)
		require.Error(t, err, "the command fails twice")
		require.Equal(t, 2, rig.state().total, "the fork replays both tries of the call")
		require.Empty(t, rig.again)
	})
}

// TestResumeAgain_AForkFromACallThatAResumeKeptRunsTheCallAgain restarts a run at a finished call. The user asks for that call again, so it starts a new agent.
func TestResumeAgain_AForkFromACallThatAResumeKeptRunsTheCallAgain(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newAgainRig(t, base, nil)
		rig.childFails["21"] = 2
		engine, client, _ := rig.fails(t, againFlow(againHandled+againCall("a", "")+againEnd), againFails)

		_, err := resumeAndJoin(t, engine, client)
		require.ErrorContains(t, err, againFails)
		require.Equal(t, 1, rig.state().total, "the resume keeps the finished call")

		id, err := client.Fork(ForkRequest{Run: testRun, Step: "agent:a#1"})
		require.NoError(t, err)

		handle, err := dbos.RetrieveWorkflow[ItemResult](engine.ctx, id)
		require.NoError(t, err)

		_, err = resultOfHandle(t, engine.ctx, handle)
		require.ErrorContains(t, err, againFails, "the fork replays the failed child")
		require.Equal(t, 2, rig.state().total, "the fork runs the call again")
	})
}

// TestResumeAgain_ALaterResumeKeepsTheNewTryOfAnEarlierOne walks a call again whose second try came from a resume. The walk goes through both tries.
func TestResumeAgain_ALaterResumeKeepsTheNewTryOfAnEarlierOne(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newAgainRig(t, base, map[string][]string{"12 a": {endNone}})
		rig.childFails["21"] = 2
		engine, client, _ := rig.fails(t, againFlow(againHandled+againCall("a", "")+againEnd), noFile)

		_, err := resumeAndJoin(t, engine, client)
		require.ErrorContains(t, err, againFails, "the new try passed, and the child failed again")

		first := rig.state()
		require.Equal(t, 2, first.total)

		_, err = resumeAndJoin(t, engine, client)
		require.NoError(t, err)
		require.Equal(t, first, rig.state())
		rig.holds(t, client)
	})
}

// TestResumeAgain_AnAdoptedFileKeepsAFinishedCallThatAsksTheSame adopts a changed workflow file. The changed model of a call is a wish of its author, so that call starts a new agent.
func TestResumeAgain_AnAdoptedFileKeepsAFinishedCallThatAsksTheSame(t *testing.T) {
	t.Parallel()

	call := againCall("a", "")

	for name, c := range map[string]struct {
		call   string
		starts int
	}{
		"a new last step":              {call, 1},
		"a new last step, a new model": {strings.Replace(call, `"m"`, `"m2"`, 1), 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newAgainRig(t, base, nil)
				rig.edits = true
				rig.childFails["21"] = 1
				engine, client, file := rig.fails(t, againFlow(againHandled+call+againEnd), againFails)
				adopted := againFlow(againHandled + c.call + againEnd + `command(run = ["adopted"])` + "\n")
				require.NoError(t, os.WriteFile(file, []byte(adopted), 0o600))
				require.NoError(t, client.ResumeOnThisFile(testItem))

				handle, err := dbos.RetrieveWorkflow[ItemResult](engine.ctx, testRun)
				require.NoError(t, err)

				_, err = resultOfHandle(t, engine.ctx, handle)
				require.NoError(t, err)
				require.Equal(t, c.starts, rig.state().total)
				require.Contains(t, rig.h.commands.ran(), "adopted")

				rig.finished, rig.again = map[string]string{}, nil
				rig.holds(t, client)
			})
		})
	}
}

// againAll makes the random test run each of its seeds, the kill test stop before each store write, and the two large tables of a call with a fallback run each row. They take minutes, so the suite runs a part of them.
var againAll = flag.Bool("again-all", false, "run every seed of the random resume test, every kill of the kill test and every row of the fallback tables")

// randomRuns is the number of random runs of TestResumeAgainRandom_NoFinishedAgentRunsAgainAndNoResultMixesTwoRuns on each store, and randomRunsOfSuite is the number without the flag.
const randomRuns, randomRunsOfSuite = 80, 10

// movingSeed is a seed after those, which each run of the test adds. Its main handles the failure of a child, reuses a later child that succeeded and then walks refused tries, so the resume moves them.
const movingSeed = 123

// TestResumeAgainRandom_NoFinishedAgentRunsAgainAndNoResultMixesTwoRuns walks random workflows with random ends of each agent start, failures and changes, and resumes each until it passes.
// The rule holds after each resume, and some walks take refused and limited tries at other step numbers. A run that passes has started each agent as often as its ends say, so no finished agent ran twice and none was left out.
func TestResumeAgainRandom_NoFinishedAgentRunsAgainAndNoResultMixesTwoRuns(t *testing.T) {
	t.Parallel()

	var moved atomic.Int64

	t.Cleanup(func() {
		t.Logf("refused and limited tries at other step numbers: %d", moved.Load())
		assert.Positive(t, moved.Load(), "no random walk moved a refused or a limited try")
	})

	seeds := randomRunsOfSuite
	if *againAll {
		seeds = randomRuns
	}

	for n := range seeds + 1 {
		seed := n
		if n == seeds {
			seed = movingSeed
		}

		t.Run(fmt.Sprintf("seed %d", seed), func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()
				moved.Add(randomRun(t, base, rand.New(rand.NewPCG(uint64(seed), 2061)))) //nolint:gosec // the seed makes the same walk again
			})
		})
	}
}

// randomWalk is a random workflow: its text, the ends of the starts of its agent calls and the number of failures of its children.
type randomWalk struct {
	random   *rand.Rand
	body     strings.Builder
	workers  strings.Builder
	ends     map[string][]string
	fails    map[string]int
	children int
	handled  []string
}

// call adds the ends of a call of the item and returns its keywords.
func (w *randomWalk) call(item, name string) string {
	ends := make([]string, w.random.IntN(4))
	for i := range ends {
		ends[i] = []string{endNone, endBad, endLimit, endSession}[w.random.IntN(4)]
	}

	w.ends[item+" "+name] = ends

	return "output_tries = " + strconv.Itoa(1+w.random.IntN(3)) + ", "
}

// child adds a spawned child that can fail and that can run an agent call of its own, and returns its item.
func (w *randomWalk) child() string {
	w.children++
	item := strconv.Itoa(20 + w.children)
	w.fails[item] = w.random.IntN(3)

	fmt.Fprintf(&w.workers, "def worker%s(item):\n", item)

	if w.random.IntN(2) == 0 {
		w.workers.WriteString("    c = agent(model = \"m\", prompt = \"prompts/a.md\", outputs = [\"verdict\"], " + w.call(item, "c") + "name = \"c\")\n" +
			"    command(run = [\"show\", \"c" + item + "\", c.text, c.verdict])\n")
	}

	w.workers.WriteString("    command(run = [\"child\", \"" + item + "\"])\n\n")

	return item
}

// step adds one random step of main.
func (w *randomWalk) step(n int) {
	name := "abcdefghijklmnopqrstuvwxyz"[n : n+1]

	switch w.random.IntN(6) {
	case 0:
		w.body.WriteString("command(run = [\"x\"])\n")
	case 1:
		item := "f" + strconv.Itoa(n)
		w.fails[item] = w.random.IntN(2)
		fmt.Fprintf(&w.body, "command(run = [\"child\", %q])\n", item)
	case 2:
		item := w.child()
		fmt.Fprintf(&w.body, "run%s = spawn(items = [%q], entry = \"worker%s\")\n", item, item, item)
		w.handled = append(w.handled, fmt.Sprintf("gather(run%s, failure = \"return\").results[0].ok", item))
	case 3:
		item := w.child()
		fmt.Fprintf(&w.body, "ok%s = gather(spawn(items = [%q], entry = \"worker%s\"), failure = \"return\").results[0].ok\n", item, item, item)
		w.handled = append(w.handled, "ok"+item)
	default:
		w.body.WriteString(againCall(name, w.call(testItem, name)))
	}
}

func newRandomWalk(random *rand.Rand) *randomWalk {
	w := &randomWalk{random: random, ends: map[string][]string{}, fails: map[string]int{}}
	for n := range 3 + random.IntN(5) {
		w.step(n)
	}

	w.body.WriteString("bad = False\n")

	for _, ok := range w.handled {
		fmt.Fprintf(&w.body, "if not %s:\n    bad = True\n", ok)
	}

	w.body.WriteString("if bad:\n    fail(\"" + againFails + "\")\n")

	return w
}

// movedTries counts the agent runs of the test run that a limit or a refused output ended, that another try followed, and whose step number is not the one that they started at.
func movedTries(t *testing.T, engine *Engine) int64 {
	t.Helper()

	steps, err := dbos.GetWorkflowSteps(engine.ctx, testRun)
	require.NoError(t, err)

	var (
		moved int64
		last  dbos.StepInfo
	)

	for _, step := range steps {
		if step.StepName == phaseName {
			last = step
		}

		isNextTry := strings.Contains(step.StepName, "/clear") && !strings.HasSuffix(step.StepName, "/clear1")
		if !isNextTry && !strings.Contains(step.StepName, "/limit") {
			continue
		}

		if !strings.HasPrefix(last.ChildWorkflowID+"-", childID(testRun, last.StepID)+"-") {
			moved++
		}
	}

	return moved
}

// randomRun runs one random workflow and resumes it until it passes. It returns the refused and limited tries that the walks moved, see movedTries.
func randomRun(t *testing.T, base *agentRig, random *rand.Rand) int64 {
	t.Helper()

	const mostResumes = 40

	walk := newRandomWalk(random)
	rig := newAgainRig(t, base, walk.ends)
	rig.childFails, rig.edits = maps.Clone(walk.fails), random.IntN(2) == 0
	flow := walk.workers.String() + bodyFlow(walk.body.String())
	file := flowFile(t, flow, againPrompt)
	engine := rig.h.engine(t)
	client := rig.h.client(t, testVersion)

	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("ends %v\nfailures %v\n%s", walk.ends, walk.fails, flow)
		}
	})

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	resumes, moved := 0, int64(0)

	for ; err != nil; resumes++ {
		require.Less(t, resumes, mostResumes, "the run never passes: %v", err)
		rig.keepsResults(t)

		if random.IntN(3) == 0 {
			rig.put(rig.tracked, fmt.Sprintf("changed before resume %d\n", resumes))
		}

		// A walked spawn refuses an item whose run failed again, and its error names the resume of that item. The store keeps only the text of the error.
		_, advice, _ := strings.Cut(err.Error(), "Run beehest resume ")
		if item, _, found := strings.Cut(advice, " "); found && item != testItem {
			_, _ = resultOfHandle(t, engine.ctx, resumeRunOf(t, engine, client, item)) //nolint:errcheck // the item may fail again, and the next turn resumes it once more
		} else {
			// The refused spawn stops the walk, so the status leaves out the calls after it until the next walk reaches them.
			rig.holds(t, client)
		}

		_, err = resumeAndJoin(t, engine, client)
		moved += movedTries(t, engine)
	}

	rig.holds(t, client)

	want := map[string]int{}
	for call := range rig.starts {
		want[call] = len(walk.ends[call]) + 1
	}

	require.Equal(t, want, rig.starts, "each call started once for each end")
	t.Logf("resumes=%d starts=%d moved=%d", resumes, rig.state().total, moved)

	return moved
}
