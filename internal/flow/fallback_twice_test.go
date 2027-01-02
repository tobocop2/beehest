package flow

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The same call runs twice in one run, in a loop. The first one finished on the free fallback, and the second one is open.

var twiceShapes = []accShape{
	{name: "run, name"},
	{name: "run, no name", unnamed: true},
	{name: "child, name", child: true},
	{name: "child, no name", child: true, unnamed: true},
}

// twice is the workflow file with the call in a loop of two rounds. Each round shows its result.
func (s accShape) twice() string {
	flow := strings.Replace(s.flow(), "    v = agent(", "    for n in [\"one\", \"two\"]:\n        v = agent(", 1)

	return strings.Replace(flow, "    command(run = [\"child\"])", "        command(run = [\"show\", n, v.verdict])\n    command(run = [\"child\"])", 1)
}

// twiceEnd is how the second call ended before the resume.
type twiceEnd struct {
	name string
	// ownRoom gives the runner of the call room again after the first call, so the second call starts there.
	ownRoom, limited, killed bool
}

var twiceEnds = []twiceEnd{
	{name: "refused on the fallback"},
	{name: "killed on the fallback", killed: true},
	{name: "moved by a limit, refused", ownRoom: true, limited: true},
	{name: "moved by a limit, killed", ownRoom: true, limited: true, killed: true},
	{name: "refused on its own runner", ownRoom: true},
	{name: "killed on its own runner", ownRoom: true, killed: true},
}

// starts lists the starts before the resume.
func (e twiceEnd) starts() []string {
	switch {
	case e.limited:
		return []string{accFree, accOwn, accFree}
	case e.ownRoom:
		return []string{accFree, accOwn}
	}

	return []string{accFree, accFree}
}

// after lists the start that the resume makes, and the error that the run ends with. The runner of the first call decides nothing.
func (e twiceEnd) after(c accChange) (start, refusal string) {
	switch {
	case !e.ownRoom || e.limited:
		return c.after(accRefused)
	case c.name == "another runner":
		return ",oc-new/paid", ""
	}

	return "," + accOwn, ""
}

// firstTwice runs the flow until its second call ended as end says.
func (r *accRig) firstTwice(t *testing.T, s accShape, end twiceEnd) {
	t.Helper()

	if end.ownRoom {
		r.roomAfter = 1
	}

	if end.limited {
		r.limitOn = "oc-go"
	}

	if end.killed {
		r.h.agents.hangAt = len(end.starts())
		r.kill(t, s.twice())

		// The stand-in agent answers when the kill ends it, so the rig holds the killed call as finished. The first call stays finished.
		seen := r.h.agents.seen()
		killed := seen[len(seen)-1]
		delete(r.finished, killed.Item+" "+killed.Call)

		return
	}

	want := "output"
	if s.child {
		want = againFails
	}

	r.ends = map[string][]string{s.key(): {endOK, endNone}}
	r.engine, r.client, r.file = r.fails(t, s.twice(), want)
}

// twiceRow is one row: the second call ended as end says, and the resume goes on with the change c.
func (r *accRig) twiceRow(t *testing.T, s accShape, end twiceEnd, c accChange) {
	t.Helper()

	r.firstTwice(t, s, end)

	before := strings.Join(end.starts(), ",")
	require.Equal(t, before, ranOn(r.h.agents.seen()), "the starts before the resume")
	r.costs(map[string]float64{"oc-free": 0.7, "oc-go": 1})
	r.logins.clock.set(fallbackStart.Add(2 * time.Hour))
	r.logins.room.Store(c.room)

	err := r.goOn(t, c.text(s.twice()))
	start, refusal := end.after(c)

	assert.Equal(t, before+start, ranOn(r.h.agents.seen()), "ACC-STARTS")
	assert.Empty(t, r.again, "a finished call started again")
	assert.Contains(t, r.shown["one"], "-start1", "the result of the first call")

	endsAs(t, err, s.child, refusal)

	if refusal == "" {
		assert.NotEmpty(t, r.shown["two"])
		assert.NotContains(t, r.shown["two"], "-start1", "the second call has the result of the first")
	}
}

func TestAcceptance_TheSecondOfTwoSameCallsRefusedTakesNothingFromTheFirst(t *testing.T) {
	t.Parallel()
	twiceTable(t, false)
}

func TestAcceptance_TheSecondOfTwoSameCallsKilledTakesNothingFromTheFirst(t *testing.T) {
	t.Parallel()
	twiceTable(t, true)
}

// twiceTable runs the rows whose second call was killed, or the rows whose second call was refused.
func twiceTable(t *testing.T, killed bool) {
	t.Helper()

	for i, s := range twiceShapes {
		for j, end := range twiceEnds {
			for k, c := range accChanges {
				if end.killed != killed || !runsRow(i+j+k, len(twiceShapes)) {
					continue
				}

				t.Run(s.name+"/"+end.name+"/"+c.name, func(t *testing.T) {
					t.Parallel()
					eachStore(t, func(t *testing.T, base *agentRig) {
						t.Helper()

						newAccRig(t, base).twiceRow(t, s, end, c)
					})
				})
			}
		}
	}
}

// The ends of the second call in the test of its number.
const (
	numberRefused = "refused on its own runner"
	numberKilled  = "killed on its own runner"
	numberNone    = "not started"
)

// numberAbove is the call above the two calls.
const numberAbove = `agent(model = "m", prompt = "prompts/a.md", edits = False, name = "x")`

// numberShapes are the two calls in a loop, and on two lines. Two calls with no name on two lines are each the first call of their place, so only their numbers and lines tell them apart.
var numberShapes = []accShape{
	{name: "loop, name"},
	{name: "loop, no name", unnamed: true},
	{name: "two lines, no name", unnamed: true, lines: true},
}

// twoLines is the workflow file with the call and the command after it written twice. The second call has the name b, or the name of the first one.
func (s accShape) twoLines() string {
	head, body, _ := strings.Cut(s.flow(), "\n")

	second := body
	if !s.oneName {
		second = strings.Replace(body, `name = "a"`, `name = "b"`, 1)
	}

	return head + "\n" + body + second
}

// numbered is the workflow file: a child, a call above the two calls, and the two calls. With end numberNone the step after the first call fails, so the second one does not start.
func (s accShape) numbered(end string) string {
	flow := s.twice()
	if s.lines {
		flow = s.twoLines()
	}

	flow = strings.Replace(flow, "):\n", "):\n    done = gather(spawn(items = [\"21\"], entry = \"w\", name = \"fan\"), failure = \"return\")\n    "+numberAbove+"\n", 1) + "\ndef w(item):\n    command(run = [\"child\"])\n"
	if end == numberNone {
		flow = strings.Replace(flow, `command(run = ["show", n, v.verdict])`, `command(run = ["child"])`, 1)
	}

	return flow
}

// firstNumbered runs the flow until its second call ended as end says, and returns the starts so far. The first call finished on the fallback, and then the runner of the call has room.
func (r *accRig) firstNumbered(t *testing.T, s accShape, end string) string {
	t.Helper()

	r.roomAfter = 2
	r.childFails["21"] = 1
	before := "alice/m," + accFree + "," + accOwn

	switch end {
	case numberKilled:
		r.h.agents.hangAt = 3
		r.kill(t, s.numbered(end))

		return before
	case numberNone:
		r.childFails[testItem] = 1
		r.engine, r.client, r.file = r.fails(t, s.numbered(end), errFake.Error())
		before = "alice/m," + accFree
	default:
		r.ends = map[string][]string{s.key(): {endOK, endNone}}
		r.engine, r.client, r.file = r.fails(t, s.numbered(end), "output")
	}

	half := &halfRig{againRig: r.againRig, engine: r.engine}
	reopenAlone(t, r.client)
	require.NoError(t, half.ends(t, "item-21-r1"), "the child ends well after the run recorded its failure")

	return before
}

// The resume goes back to a child before all calls, and the edit removes a call above the two calls but keeps its line, so the second call has the number that the first one had.
// The first call finished on the fallback. A second call that started goes on with its own runner, which has no room. One that did not start chooses its own runner, which has room.
func TestAcceptance_ACallWithTheOldNumberOfAnotherTakesNothingFromIt(t *testing.T) {
	t.Parallel()

	for _, s := range numberShapes {
		for _, end := range []string{numberRefused, numberKilled, numberNone} {
			for name, text := range map[string]string{
				"plain resume":           "",
				"the call above is gone": strings.Replace(s.numbered(end), numberAbove, "gone = True", 1),
			} {
				t.Run(s.name+"/"+end+"/"+name, func(t *testing.T) {
					t.Parallel()
					eachStore(t, func(t *testing.T, base *agentRig) {
						t.Helper()

						r := newAccRig(t, base)
						before := r.firstNumbered(t, s, end)
						require.Equal(t, before, ranOn(r.h.agents.seen()), "the starts before the resume")
						r.logins.room.Store(end == numberNone)

						require.NoError(t, r.goOn(t, text), "ACC-END")
						assert.Equal(t, before+","+accOwn, ranOn(r.h.agents.seen()), "ACC-STARTS")
					})
				})
			}
		}
	}
}

// movedRow is a row of two calls that move: the edit removes the line of the call above them, so the second one gets the number that the first one had.
// The first call finished on the fallback, and it starts again because it moved. want lists the starts of both calls after the edit.
type movedRow struct {
	name  string
	shape accShape
	ends  []string
	// other names another fallback in the file, and room gives the runner of the calls room.
	other, room bool
	want        string
}

// Two calls with no name on two lines have nothing that tells them apart: the second one goes on with the runner of the first while the file names it.
var movedRows = []movedRow{
	{"loop, name", accShape{}, []string{numberRefused, numberKilled, numberNone}, false, true, accFree + "," + accOwn},
	{"loop, no name", accShape{unnamed: true}, []string{numberRefused, numberKilled, numberNone}, false, true, accOwn + "," + accOwn},
	{"two lines, a name each", accShape{lines: true}, []string{numberKilled}, false, false, accFree + "," + accOwn},
	{"two lines, one name", accShape{lines: true, oneName: true}, []string{numberKilled}, false, false, accFree + "," + accFree},
	{"two lines, no name", accShape{lines: true, unnamed: true}, []string{numberKilled}, false, true, accOwn + "," + accFree},
	{"two lines, no name, another fallback", accShape{lines: true, unnamed: true}, []string{numberKilled}, true, true, accOwn + "," + accOwn},
}

// moved is the workflow file with no call above the two calls.
func (row movedRow) moved(end string) string {
	flow := strings.Replace(row.shape.numbered(end), "    "+numberAbove+"\n", "", 1)
	if row.other {
		flow = strings.ReplaceAll(flow, `"oc-free"`, `"oc-other"`)
	}

	return flow
}

func TestAcceptance_ACallThatMovedGoesOnOnlyOnARunnerThatTheFileNames(t *testing.T) {
	t.Parallel()

	for _, row := range movedRows {
		for _, end := range row.ends {
			t.Run(row.name+"/"+end, func(t *testing.T) {
				t.Parallel()
				eachStore(t, func(t *testing.T, base *agentRig) {
					t.Helper()

					r := newAccRig(t, base)
					before := r.firstNumbered(t, row.shape, end)
					r.logins.room.Store(row.room)

					require.NoError(t, r.goOn(t, row.moved(end)), "ACC-END")
					assert.Equal(t, before+","+row.want, ranOn(r.h.agents.seen()), "ACC-STARTS")
				})
			})
		}
	}
}

// The runner of the call and its fallback load a skill with different lines. A finished call keeps its result when the file changes or drops its fallback, because the line is no part of what the call asks for.
// The resume goes back past the prompt of the call, so another skill is another ask, as a changed prompt is, and the call starts again.
func TestAcceptance_AFinishedCallWithASkillKeepsItsResult(t *testing.T) {
	t.Parallel()

	flow := bodyFlow("done = gather(spawn(items = [\"21\"], entry = \"w\", name = \"fan\"), failure = \"return\")\n"+
		`agent(model = "paid", runner = "oc-go", prompt = "prompts/a.md", skill = "tdd", name = "a", `+fallbackArg+")\n"+
		"command(run = [\"child\"])\n") + "\ndef w(item):\n    command(run = [\"child\"])\n"

	for name, row := range map[string]struct{ text, starts string }{
		"plain resume":     {starts: accFree},
		"another fallback": {text: strings.Replace(flow, `"oc-free"`, `"oc-other"`, 1), starts: accFree},
		"no fallback":      {text: strings.Replace(flow, ", "+fallbackArg, "", 1), starts: accFree},
		"another skill":    {text: strings.Replace(flow, `"tdd"`, `"tdx"`, 1), starts: accFree + "," + accFree},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				base.h.skillLine = func(login, skill string) string { return "/" + login + "-line:" + skill }

				r := newAccRig(t, base)
				r.childFails["21"], r.childFails[testItem] = 1, 1
				r.engine, r.client, r.file = r.fails(t, flow, errFake.Error())

				require.NoError(t, r.goOn(t, row.text), "ACC-END")
				assert.Equal(t, row.starts, ranOn(r.h.agents.seen()), "ACC-STARTS")
			})
		})
	}
}
