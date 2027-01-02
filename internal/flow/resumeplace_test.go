package flow

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/require"
)

const (
	// placeFan starts the children 21 and 22 in one spawn and reads both results at once, so a resume walks every later step.
	placeFan = "done = gather(spawn(items = [\"21\", \"22\"], entry = \"w\", name = \"fan\"))\nok1 = done.results[0].ok\nok2 = done.results[1].ok\n"
	placeEnd = "if not (ok1 and ok2):\n    fail(\"" + againFails + "\")\n"
	// placeWorker is the function of the children: the command "child" fails as often as the test says.
	placeWorker = "def w(item):\n    command(run = [\"child\"])\n\n"
	// loopSign is the start of the note of a step in a loop whose result a resume kept.
	loopSign = "A resume kept the result of this step, and the step is in a loop."
)

// placeCall is an agent call with a declared output, and a command that shows its text and its output under key.
func placeCall(key, label, model string, tries int, indent string) string {
	return indent + "v = agent(model = \"" + model + "\", prompt = \"prompts/a.md\", outputs = [\"verdict\"], output_tries = " + strconv.Itoa(tries) + ", name = \"" + label + "\")\n" +
		indent + "command(run = [\"show\", " + key + ", v.text, v.verdict])\n"
}

// twoChildFlow is a flow that runs body between the start of the two children and the failure of the run.
func twoChildFlow(body string) string { return placeWorker + bodyFlow(placeFan+body+placeEnd) }

// shownAt returns what the last walk showed under key.
func (r *againRig) shownAt(key string) string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.shown[key]
}

// loopNotes maps each step of the test run to its note, for the steps that have one.
func loopNotes(t *testing.T, client *Client) map[string]string {
	t.Helper()

	view, err := client.Steps(testRun)
	require.NoError(t, err)

	notes := map[string]string{}

	for _, line := range view.Steps {
		if line.LoopNote != "" {
			notes[line.Name] = line.LoopNote
		}
	}

	return notes
}

func TestResumePlace_ACallThatAResumeSkipsChangesNoLaterResume(t *testing.T) {
	t.Parallel()

	for name, before := range map[string]string{
		"a call of another name":       "if not ok1:\n    agent(model = \"m\", prompt = \"prompts/a.md\", edits = False, name = \"fix\")\n",
		"a call of the same name":      "if not ok1:\n" + placeCall(`"p0"`, "a", "m2", 1, "    "),
		"reached, skipped and reached": "if ok1 == ok2:\n" + placeCall(`"p0"`, "a", "m2", 1, "    "),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newAgainRig(t, base, nil)
				rig.childFails["21"], rig.childFails["22"] = 1, 2
				engine, client, _ := rig.fails(t, twoChildFlow(before+placeCall(`"p1"`, "a", "m", 1, "")), againFails)
				first := rig.shownAt("p1")
				require.Equal(t, 2, rig.state().total)

				_, err := resumeAndJoin(t, engine, client)
				require.ErrorContains(t, err, againFails, "the child 22 fails twice")
				require.Equal(t, 2, rig.state().total, "the first resume starts no agent")

				_, err = resumeAndJoin(t, engine, client)
				require.NoError(t, err)
				require.Equal(t, 2, rig.state().total, "the second resume starts no agent")
				require.Equal(t, first, rig.shownAt("p1"), "the call keeps its first result")
				rig.mixesNoStarts(t)
				require.Empty(t, loopNotes(t, client), "no call is in a loop")
			})
		})
	}
}

func TestResumePlace_TwoCallsThatAskTheSameKeepTheirOwnResults(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newAgainRig(t, base, nil)
		rig.childFails["21"] = 1
		skipped := "if not ok1:\n" + placeCall(`"p0"`, "a", "m", 1, "    ")
		engine, client, _ := rig.fails(t, twoChildFlow(skipped+placeCall(`"p1"`, "a", "m", 1, "")), againFails)

		_, err := resumeAndJoin(t, engine, client)
		require.NoError(t, err)
		require.Equal(t, 2, rig.state().total)
		require.Equal(t, "p1 12-a-start2 file-of-12-a-start2", rig.shownAt("p1"), "the second call keeps its own result")
	})
}

// TestResumePlace_CallsThatResumesSkipOrAddStartNoFinishedCallAgain changes the calls before a finished call in the first resume. Two more resumes walk the call again.
func TestResumePlace_CallsThatResumesSkipOrAddStartNoFinishedCallAgain(t *testing.T) {
	t.Parallel()

	text := "agent(model = \"m\", prompt = \"prompts/a.md\", edits = False, name = \"fix\")\n"

	for name, c := range map[string]struct {
		before string
		// added is the number of agents that the first resume starts for a call that it reaches for the first time.
		added int
	}{
		"no branch":                      {before: text},
		"a call that the resumes skip":   {before: "if not ok1:\n    " + text},
		"a call that the resumes add":    {before: "if ok1:\n    " + text, added: 1},
		"a loop with fewer rounds later": {before: "for _ in range(1 if ok1 else 2):\n    " + text},
		"a loop with more rounds later":  {before: "for _ in range(2 if ok1 else 1):\n    " + text, added: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newAgainRig(t, base, nil)
				rig.childFails["21"], rig.childFails["22"] = 1, 3
				engine, client, _ := rig.fails(t, twoChildFlow(c.before+placeCall(`"p1"`, "a", "m", 1, "")), againFails)
				first := rig.state()

				for resume := 1; resume <= 3; resume++ {
					_, err := resumeAndJoin(t, engine, client)
					require.Equal(t, resume == 3, err == nil, "resume %d ended with %v", resume, err)
					require.Equal(t, first.total+c.added, rig.state().total, "resume %d starts no agent for a finished call", resume)
					require.Equal(t, first.shown, rig.state().shown, "resume %d", resume)
				}

				rig.mixesNoStarts(t)
			})
		})
	}
}

// TestResumePlace_ARoundThatTakesTheResultOfAnotherRoundShowsIt has rounds that ask the same. A resume skips the first round, so the second one takes the result of the first.
func TestResumePlace_ARoundThatTakesTheResultOfAnotherRoundShowsIt(t *testing.T) {
	t.Parallel()

	round := "if (it == 1 and not ok1) or (it == 2 and not ok2):\n" + placeCall(`"p" + str(it)`, "fix", "m", 1, "    ")

	for name, c := range map[string]struct {
		helper, body string
		fails22      int
	}{
		"both rounds ran":          {body: "for it in [1, 2]:\n    " + indented(round), fails22: 2},
		"only the first ran":       {body: "for it in [1, 2]:\n    " + indented(strings.Replace(round, "not ok2", "ok1", 1)), fails22: 1},
		"a function in the loop":   {helper: "def fix(it, ok1, ok2):\n    " + indented(round) + "\n", body: "for it in [1, 2]:\n    fix(it, ok1, ok2)\n", fails22: 2},
		"a list of rounds":         {helper: "def fix(it, ok1, ok2):\n    " + indented(round) + "\n", body: "[fix(it, ok1, ok2) for it in [1, 2]]\n", fails22: 2},
		"a key function of sorted": {body: "def fix(it):\n    " + indented(round) + "    return it\nsorted([1, 2], key = fix)\n", fails22: 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newAgainRig(t, base, nil)
				rig.childFails["21"], rig.childFails["22"] = 1, c.fails22
				engine, client, _ := rig.fails(t, c.helper+twoChildFlow(c.body), againFails)
				require.Empty(t, loopNotes(t, client), "no resume kept a result")

				started := rig.state().total
				_, err := resumeAndJoin(t, engine, client)
				require.Equal(t, c.fails22 == 1, err == nil, "%v", err)
				require.Equal(t, started, rig.state().total)
				require.Equal(t, "p2 12-fix-start1 file-of-12-fix-start1", rig.shownAt("p2"), "the second round has the result of the first")

				notes := loopNotes(t, client)
				require.Len(t, notes, 1)
				require.Contains(t, notes["agent:fix#1"], loopSign)
				require.Contains(t, notes["agent:fix#1"], "beehest fork "+testRun+` --from "agent:fix#1"`)

				view, err := client.Steps(testRun)
				require.NoError(t, err)
				require.Contains(t, view.Notes(), "check agent:fix#1: a resume kept the result, which can be the one of another round of the loop")
			})
		})
	}
}

// TestResumePlace_ARoundWithItsOwnNameOrDataNeverTakesTheResultOfAnotherRound skips the first round in the resume. A name keeps the result of the second round, and other data start a new agent.
func TestResumePlace_ARoundWithItsOwnNameOrDataNeverTakesTheResultOfAnotherRound(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		more, shown string
		starts      int
	}{
		"its own name": {`name = "fix" + str(it)`, "p2 12-fix2-start1 file-of-12-fix2-start1", 2},
		"its own data": {`data = {"round": it}, name = "fix"`, "p2 12-fix-start3 file-of-12-fix-start3", 3},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newAgainRig(t, base, nil)
				rig.childFails["21"] = 1
				body := "for it in [1, 2]:\n    if it == 2 or not ok1:\n" + strings.Replace(placeCall(`"p" + str(it)`, "fix", "m", 1, "        "), `name = "fix"`, c.more, 1)
				engine, client, _ := rig.fails(t, twoChildFlow(body), againFails)

				_, err := resumeAndJoin(t, engine, client)
				require.NoError(t, err)
				require.Equal(t, c.starts, rig.state().total)
				require.Equal(t, c.shown, rig.shownAt("p2"))
			})
		})
	}
}

// TestResumePlace_OnlyAKeptResultInALoopGetsTheNote reads the notes of lines with more than one agent run. The last one gave the result.
func TestResumePlace_OnlyAKeptResultInALoopGetsTheNote(t *testing.T) {
	t.Parallel()

	inLoop := placeAt("a", 1)
	inLoop.Loop = true

	row := dbos.WorkflowStatus{ID: testRun, Attributes: map[string]any{endedAttribute: endedAgents{
		"kept": {Run: testRun, Place: inLoop, Step: "agent:a#1/read1"}, "retried": {Run: testRun, Place: inLoop, Retry: true}, "outside": {Run: testRun, Place: placeAt("a", 1), Step: "agent:a#1/read1"},
	}}}
	lines := []StepLine{{Name: "kept last", phases: []string{"new", "kept"}}, {Name: "kept first", phases: []string{"kept", "new"}}, {Name: "never dropped", phases: []string{"retried"}}, {Name: "no loop", phases: []string{"outside"}}, {Name: "no agent"}}

	require.NoError(t, noteLoops(row, lines))
	require.Contains(t, lines[0].LoopNote, loopSign)

	for _, line := range lines[1:] {
		require.Empty(t, line.LoopNote, line.Name)
	}

	require.ErrorContains(t, noteLoops(dbos.WorkflowStatus{ID: testRun, Attributes: map[string]any{endedAttribute: 7}}, nil), "read the finished agent runs of run "+testRun)
}

// indented moves each line of a block after the first one four spaces to the right.
func indented(block string) string {
	return strings.ReplaceAll(strings.TrimRight(block, "\n"), "\n", "\n    ") + "\n"
}

// TestResumePlace_ACallInAChangedFile adopts a workflow file whose call moved down a line, and one whose call stayed.
func TestResumePlace_ACallInAChangedFile(t *testing.T) {
	t.Parallel()

	const warning = "no earlier agent run is at the place of this step"

	call := againCall("a", "")

	for name, c := range map[string]struct {
		adopted        string
		starts, warned int
		ends           []string
	}{
		"the call moved, and starts a new agent":         {againFlow(againHandled + "command(run = [\"adopted\"])\n" + call + againEnd), 2, 1, nil},
		"the new agent of the moved call has more tries": {againFlow(againHandled + "command(run = [\"adopted\"])\n" + againCall("a", "output_tries = 2, ") + againEnd), 4, 1, []string{endOK, endLimit, endBad}},
		"the call stayed, and keeps its result":          {againFlow(againHandled + call + againEnd + "command(run = [\"adopted\"])\n"), 1, 0, nil},
		"the call is in a loop now, and starts too":      {againFlow(againHandled + "for _ in [1]: " + strings.Replace(call, "\n", "; ", 1) + againEnd), 2, 1, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newAgainRig(t, base, map[string][]string{"12 a": c.ends})
				rig.childFails["21"] = 2
				engine, client, file := rig.fails(t, againFlow(againHandled+call+againEnd), againFails)
				require.NoError(t, os.WriteFile(file, []byte(c.adopted), 0o600))

				var out lockedBuffer

				engine.logger = slog.New(slog.NewTextHandler(&out, nil))

				require.NoError(t, client.ResumeOnThisFile(testItem))

				handle, err := dbos.RetrieveWorkflow[ItemResult](engine.ctx, testRun)
				require.NoError(t, err)

				_, err = resultOfHandle(t, engine.ctx, handle)
				require.ErrorContains(t, err, againFails, "the child fails twice")

				_, err = resumeAndJoin(t, engine, client)
				require.NoError(t, err)
				require.Equal(t, c.starts, rig.state().total, "the last resume keeps the call of the changed file")
				require.Equal(t, c.warned, strings.Count(out.String(), warning), out.String())
				rig.mixesNoStarts(t)

				view, err := client.Steps(testRun)
				require.NoError(t, err)
				require.InDelta(t, float64(c.starts), view.Spent.Cost, 0.001, "the status shows the cost of each start")
			})
		})
	}
}

// TestResumePlace_ACallInALoadedFileWithANewName moves the file that holds the agent call and changes its load line. Each line and column stays.
// A resume dropped the finished agent step, and only the place of its call finds the result again. The place holds the file name.
func TestResumePlace_ACallInALoadedFileWithANewName(t *testing.T) {
	t.Parallel()

	const warning = "no earlier agent run is at the place of this step"

	loaded := "def step():\n    " + indented(againCall("a", ""))
	flowOf := func(name, more string) string {
		return "load(\"//" + name + "\", \"step\")\n" + againFlow(againHandled+"step()\n"+againEnd+more)
	}

	for name, c := range map[string]struct {
		after          string
		starts, warned int
	}{
		"the file keeps its name, and the call keeps its result": {"old.star", 1, 0},
		"the file has a new name, and the call starts again":     {"new.star", 2, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newAgainRig(t, base, nil)
				rig.childFails["21"] = 2

				file := flowFile(t, flowOf("old.star", ""), againPrompt)
				before := filepath.Join(filepath.Dir(file), "old.star")
				require.NoError(t, os.WriteFile(before, []byte(loaded), 0o600))

				engine := rig.h.engine(t)
				_, err := engine.RunFile(testItem, testProject, file, modeOff())
				require.ErrorContains(t, err, againFails)

				client := rig.h.client(t, testVersion)

				require.NoError(t, os.Rename(before, filepath.Join(filepath.Dir(file), c.after)))
				require.NoError(t, os.WriteFile(file, []byte(flowOf(c.after, "command(run = [\"adopted\"])\n")), 0o600))

				var out lockedBuffer

				engine.logger = slog.New(slog.NewTextHandler(&out, nil))

				require.NoError(t, client.ResumeOnThisFile(testItem))

				handle, err := dbos.RetrieveWorkflow[ItemResult](engine.ctx, testRun)
				require.NoError(t, err)

				_, err = resultOfHandle(t, engine.ctx, handle)
				require.ErrorContains(t, err, againFails, "the child fails twice")

				_, err = resumeAndJoin(t, engine, client)
				require.NoError(t, err)
				require.Equal(t, c.starts, rig.state().total)
				require.Equal(t, c.warned, strings.Count(out.String(), warning), out.String())
				rig.mixesNoStarts(t)
			})
		})
	}
}

// TestResumePlace_TheAdviceNamesTheCostOfAComment gives a plain resume to a run whose workflow file has one more comment line. The advice names the cost before the user pays it.
func TestResumePlace_TheAdviceNamesTheCostOfAComment(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		call := placeCall(`"first"`, "a", "m", 1, "")
		rig := newAgainRig(t, base, nil)
		rig.childFails["21"] = 1
		engine, client, file := rig.fails(t, againFlow(againHandled+call+againEnd), againFails)
		require.NoError(t, os.WriteFile(file, []byte(againFlow(againHandled+"# a note\n"+call+againEnd)), 0o600))

		_, err := resumeAndJoin(t, engine, client)
		require.ErrorContains(t, err, "To keep the finished steps and run the changed file, run beehest resume 12 --on-this-file. "+
			"But an agent call whose line or column moved runs again and costs again")
		require.NotContains(t, err.Error(), "fails at a child", "one resume on the changed file is enough")
		require.Equal(t, 1, rig.state().total, "the refusal starts no agent")
	})
}

// TestResumePlace_OneResumeOnThisFileEndsARefusalAtEachDepth follows the advice of a refused changed file to the end of the run, for a failed child at each depth.
// The refusal of each child is stored before the next command, so the order of the runs is always the same.
func TestResumePlace_OneResumeOnThisFileEndsARefusalAtEachDepth(t *testing.T) {
	t.Parallel()

	for depth := 1; depth <= 3; depth++ {
		t.Run(strconv.Itoa(depth), func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newAgainRig(t, base, nil)
				rig.h.listenTo(append(agentQueues(), itemsQueueOf(0), itemsQueueOf(1), itemsQueueOf(2), itemsQueueOf(3))...)

				deepest := strconv.Itoa(20 + depth)
				rig.childFails[deepest] = 1

				var text strings.Builder

				text.WriteString("def w" + deepest + "(item):\n    command(run = [\"child\"])\n\n")

				for item := 20 + depth - 1; item > 20; item-- {
					fmt.Fprintf(&text, "def w%d(item):\n    if not gather(spawn(items = [\"%d\"], entry = \"w%d\")).results[0].ok:\n        fail(\"%s\")\n\n", item, item+1, item+1, againFails)
				}

				text.WriteString(bodyFlow("ok = gather(spawn(items = [\"21\"], entry = \"w21\")).results[0].ok\n" + placeCall(`"first"`, "a", "m", 1, "") + againEnd))
				flow := text.String()
				engine, client, file := rig.fails(t, flow, againFails)
				require.NoError(t, os.WriteFile(file, []byte(flow+"\n# a note\n"), 0o600))

				_, err := resumeAndJoin(t, engine, client)
				require.ErrorContains(t, err, "changed since the run started")

				for item := 21; item <= 20+depth; item++ {
					child, err := dbos.RetrieveWorkflow[ItemResult](engine.ctx, fmt.Sprintf("item-%d-r1", item))
					require.NoError(t, err)

					_, err = resultOfHandle(t, engine.ctx, child)
					require.Error(t, err, "child %d", item)
					require.NotContains(t, err.Error(), "changed since the run started", "the refused run opens no child: %d", item)
				}

				require.NoError(t, client.ResumeOnThisFile(testItem))

				handle, err := dbos.RetrieveWorkflow[ItemResult](engine.ctx, testRun)
				require.NoError(t, err)

				_, err = resultOfHandle(t, engine.ctx, handle)
				require.NoError(t, err)
				require.Equal(t, 1, rig.state().total, "the finished call of the run is kept")
				rig.mixesNoStarts(t)
			})
		})
	}
}

// TestResumePlace_ACommentStartsTheCallsBelowItAgain adds one comment line to a workflow file whose run finished two calls.
func TestResumePlace_ACommentStartsTheCallsBelowItAgain(t *testing.T) {
	t.Parallel()

	first, second := placeCall(`"first"`, "a", "m", 1, ""), placeCall(`"second"`, "b", "m", 1, "")

	for name, c := range map[string]struct {
		adopted string
		starts  int
	}{
		"above both calls":  {"# a note\n" + first + second, 4},
		"between the calls": {first + "# a note\n" + second, 3},
		"below both calls":  {first + second + "# a note\n", 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newAgainRig(t, base, nil)
				rig.childFails["21"] = 2
				engine, client, file := rig.fails(t, againFlow(againHandled+first+second+againEnd), againFails)
				require.NoError(t, os.WriteFile(file, []byte(againFlow(againHandled+c.adopted+againEnd)), 0o600))
				require.NoError(t, client.ResumeOnThisFile(testItem))

				handle, err := dbos.RetrieveWorkflow[ItemResult](engine.ctx, testRun)
				require.NoError(t, err)

				_, err = resultOfHandle(t, engine.ctx, handle)
				require.ErrorContains(t, err, againFails, "the child fails twice")
				require.Equal(t, c.starts, rig.state().total)

				_, err = resumeAndJoin(t, engine, client)
				require.NoError(t, err)
				require.Equal(t, c.starts, rig.state().total, "the next resume keeps both calls")
				rig.mixesNoStarts(t)
			})
		})
	}
}

// TestResumePlace_ACallInALoadedFile has calls that only their file, or only their caller, tells apart. The resume skips the first one.
func TestResumePlace_ACallInALoadedFile(t *testing.T) {
	t.Parallel()

	library := "def fix(key):\n" + placeCall("key", "a", "m", 1, "    ")
	apart := "if not ok1:\n    one(\"p0\")\ntwo(\"p1\")\n"
	through := "load(\"//lib.star\", \"fix\")\n\ndef go(key):\n    fix(key)\n"

	for name, c := range map[string]struct {
		load, calls string
		files       map[string]string
	}{
		"one position that calls a function of either file": {
			load:  "load(\"//one.star\", one = \"fix\")\nload(\"//two.star\", two = \"fix\")\n\n",
			calls: "pick = two if ok1 else one\npick(\"p1\" if ok1 else \"p0\")\n", files: map[string]string{"one.star": library, "two.star": library},
		},
		"two files with a call at the same line and column": {
			load: "load(\"//one.star\", one = \"fix\")\nload(\"//two.star\", two = \"fix\")\n\n", calls: apart, files: map[string]string{"one.star": library, "two.star": library},
		},
		"one function that two files load": {
			load: "load(\"//one.star\", one = \"go\")\nload(\"//two.star\", two = \"go\")\n\n", calls: apart, files: map[string]string{"lib.star": library, "one.star": through, "two.star": through},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newAgainRig(t, base, nil)
				rig.childFails["21"] = 1
				file := flowFile(t, c.load+twoChildFlow(c.calls), againPrompt)

				for path, text := range c.files {
					require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(file), path), []byte(text), 0o600))
				}

				engine, client := rig.h.engine(t), rig.h.client(t, testVersion)
				_, err := engine.RunFile(testItem, testProject, file, modeOff())
				require.ErrorContains(t, err, againFails)

				_, err = resumeAndJoin(t, engine, client)
				require.NoError(t, err)
				require.Equal(t, 2, rig.state().total)
				require.Equal(t, "p1 12-a-start2 file-of-12-a-start2", rig.shownAt("p1"))
			})
		})
	}
}

// TestResumePlace_TheStatusShowsTheModelOfAMovedCallOnItsOwnLine skips a call of the same name with another model, so the number of the later call becomes the one of the skipped call.
func TestResumePlace_TheStatusShowsTheModelOfAMovedCallOnItsOwnLine(t *testing.T) {
	t.Parallel()

	rig := newAgainRig(t, newAgentRig(t), nil)
	rig.childFails["21"] = 1
	calls := "if not ok1:\n" + placeCall(`"p0"`, "a", "m0", 1, "    ") + placeCall(`"p1"`, "a", "m1", 1, "") + placeCall(`"p2"`, "a", "m2", 1, "")
	engine, client, _ := rig.fails(t, twoChildFlow(calls), againFails)

	_, err := resumeAndJoin(t, engine, client)
	require.NoError(t, err)

	view, err := client.Steps(testRun)
	require.NoError(t, err)

	models := map[string]string{}

	for _, line := range view.Steps {
		if line.Model != "" {
			models[line.Name] = line.Model
		}
	}

	require.Equal(t, map[string]string{"agent:a#1": "m1", "agent:a#2": "m2"}, models)
}

// placeRound is one agent call that a walk makes: one round of a call of the text.
type placeRound struct {
	done              string
	starts            int
	refused, recorded bool
}

// modelCall is one agent call in the text of a random flow.
type modelCall struct {
	label, model string
	tries        int
	// cond is 0 for a call that every walk reaches, 1 for a call only while the child 21 failed, 2 for one only while the child 22 failed and 3 for one only while both children ended alike.
	cond int
	// loop is 0 for one round, 1 for two rounds while the child 21 failed and then one, and 2 for one round while the child 21 failed and then two.
	loop int
	// helper is true for a call that a function of the file makes, which two calls can share.
	helper bool
	rounds [2]placeRound
}

func (p *modelCall) reached(ok [2]bool) bool {
	return p.cond == 0 || p.cond == 1 && !ok[0] || p.cond == 2 && !ok[1] || p.cond == 3 && ok[0] == ok[1]
}

func (p *modelCall) count(ok [2]bool) int {
	if p.loop == 1 && !ok[0] || p.loop == 2 && ok[0] {
		return 2
	}

	return 1
}

// placeModel is a model of a run that holds the rules of a resume and nothing of the engine: a call is known by its place, a finished call starts no agent again and keeps its result,
// a call whose refused output ended the run gets one try on each resume, and the rounds of a loop are known by their order.
type placeModel struct {
	calls []*modelCall
	ends  map[string][]string
	nth   map[string]int
	fails [2]int
	ok    [2]bool
	total int
}

// try runs one try of a round: starts until one that no limit stops. It reports whether the output was accepted.
func (m *placeModel) try(p *modelCall, r *placeRound) bool {
	for {
		end := endOK
		if n := m.nth[p.label]; n < len(m.ends[p.label]) {
			end = m.ends[p.label][n]
		}

		m.nth[p.label]++
		m.total++
		r.starts++

		if end == endOK {
			r.done = fmt.Sprintf("12-%s-start%d", p.label, m.nth[p.label])
		}

		if end != endLimit && end != endSession {
			return end == endOK
		}
	}
}

// run runs the tries of a round and reports whether the output was accepted.
func (m *placeModel) run(p *modelCall, r *placeRound) bool {
	r.recorded = true
	tries := p.tries

	if r.refused {
		tries = 1
	}

	for try := 0; r.done == "" && try < tries; try++ {
		m.try(p, r)
	}

	r.refused = r.done == ""

	return !r.refused
}

// children runs the children that did not succeed yet, and forgets which steps the run holds.
func (m *placeModel) children() {
	for i := range m.ok {
		m.ok[i] = m.ok[i] || m.fails[i] == 0
		m.fails[i] = max(0, m.fails[i]-1)
	}

	for _, p := range m.calls {
		p.rounds[0].recorded, p.rounds[1].recorded = false, false
	}
}

// walk is one walk of the run. It returns "" for a run that passes, "output" for a refused output and "child" for the failure of a child.
func (m *placeModel) walk() string {
	if !m.ok[0] || !m.ok[1] {
		m.children()
	}

	for _, p := range m.calls {
		for k := range p.count(m.ok) {
			if p.reached(m.ok) && !m.run(p, &p.rounds[k]) {
				return "output"
			}
		}
	}

	if !m.ok[0] || !m.ok[1] {
		return "child"
	}

	return ""
}

// least is the cost of each start of the rounds whose steps the run holds.
func (m *placeModel) least() int {
	sum := 0

	for _, p := range m.calls {
		for _, r := range p.rounds {
			if r.recorded {
				sum += r.starts
			}
		}
	}

	return sum
}

// text is the text of the call number i with its condition and its loop. The command after the call shows its result under p<i>.<round>.
func (p *modelCall) text(i int) string {
	head, indent := "", ""
	key := fmt.Sprintf("\"p%d.0\"", i)

	if p.cond > 0 {
		head = []string{"", "if not ok1:\n", "if not ok2:\n", "if ok1 == ok2:\n"}[p.cond]
		indent = "    "
	}

	if p.loop > 0 {
		head += indent + "for k in range(" + []string{"", "1 if ok1 else 2", "2 if ok1 else 1"}[p.loop] + "):\n"
		indent += "    "
		key = fmt.Sprintf("\"p%d.\" + str(k)", i)
	}

	if p.helper {
		return head + indent + "h" + p.label + "(" + key + ")\n"
	}

	return head + placeCall(key, p.label, p.model, p.tries, indent)
}

// randomEnds are the ends of the starts of one label. Two limits in a row end the try in another way, which the model leaves out.
func randomEnds(random *rand.Rand) []string {
	isLimit := func(end string) bool { return end == endLimit || end == endSession }
	ends := make([]string, random.IntN(5))

	for i := range ends {
		ends[i] = []string{endNone, endBad, endLimit, endSession, endNone}[random.IntN(5)]
		if i > 0 && isLimit(ends[i]) && isLimit(ends[i-1]) {
			ends[i] = endBad
		}
	}

	return ends
}

// randomCall makes the call number i. A plain call has a model of its own, no loop and no function.
func randomCall(random *rand.Rand, i int, plain bool) *modelCall {
	conditions := []int{0, 0, 0, 1, 2, 3}
	if plain {
		conditions = conditions[:5]
	}

	p := &modelCall{label: []string{"a", "b"}[random.IntN(2)], model: "m" + strconv.Itoa(i), tries: 1 + random.IntN(3), cond: conditions[random.IntN(len(conditions))]}
	if plain {
		return p
	}

	p.loop = []int{0, 0, 0, 1, 2}[random.IntN(5)]
	p.helper = random.IntN(4) == 0

	// Half of the calls ask the same as each other call with their label.
	if random.IntN(2) != 0 {
		p.model = "m"
	}

	if p.helper {
		p.model, p.tries = "m", 2
	}

	return p
}

// randomPlaceFlow makes a random flow and returns its model and its text.
func randomPlaceFlow(random *rand.Rand, plain bool) (*placeModel, string) {
	m := &placeModel{ends: map[string][]string{}, nth: map[string]int{}}
	m.fails = [2]int{random.IntN(3), random.IntN(4)}

	var body strings.Builder

	for i := range 2 + random.IntN(4) {
		p := randomCall(random, i, plain)
		m.calls = append(m.calls, p)
		body.WriteString(p.text(i))

		if random.IntN(3) == 0 {
			body.WriteString("command(run = [\"x\"])\n")
		}
	}

	m.ends["a"], m.ends["b"] = randomEnds(random), randomEnds(random)

	helpers := "def ha(key):\n" + placeCall("key", "a", "m", 2, "    ") + "\ndef hb(key):\n" + placeCall("key", "b", "m", 2, "    ") + "\n"

	return m, helpers + twoChildFlow(body.String())
}

// randomPlaces is a group of random flows: the second number of their seeds, the seeds of the suite and the number of seeds with the flag again-all.
type randomPlaces struct {
	stream uint64
	seeds  []uint64
	all    int
	plain  bool
}

// TestResumePlaceRandom_FlowsWithMovedCallsAgreeWithAModel walks random flows with calls under a condition, loops with a changing count, calls that ask the same and functions that two calls share, through each resume until the run passes.
func TestResumePlaceRandom_FlowsWithMovedCallsAgreeWithAModel(t *testing.T) {
	t.Parallel()

	for name, group := range map[string]randomPlaces{
		// In the seeds 10 and 18 the walk leaves out a call that started agents, and a later call of its number takes over their cost. The status then shows the cost of each start,
		// so the model asks for at least the cost of the calls that the run holds and at most the cost of all starts, and not for the first sum.
		"plain": {stream: 20942, seeds: []uint64{4, 10, 18}, all: 30, plain: true},
		"all":   {stream: 20612, seeds: []uint64{0, 1, 2, 3, 4, 5, 6, 7}, all: 40},
	} {
		seeds := group.seeds
		if *againAll {
			seeds = make([]uint64, group.all)
			for i := range seeds {
				seeds[i] = uint64(i)
			}
		}

		for _, seed := range seeds {
			t.Run(fmt.Sprintf("%s seed %d", name, seed), func(t *testing.T) {
				t.Parallel()
				eachStore(t, func(t *testing.T, base *agentRig) {
					t.Helper()

					model, flow := randomPlaceFlow(rand.New(rand.NewPCG(seed, group.stream)), group.plain) //nolint:gosec // the seed makes the same flow again
					rig := newAgainRig(t, base, map[string][]string{"12 a": model.ends["a"], "12 b": model.ends["b"]})
					rig.edits = seed%2 == 0
					rig.agreesWith(t, model, flow)
				})
			})
		}
	}
}

// agreesWith runs the flow, resumes it until it passes, and compares each walk with the model: its end, the starts, the shown results and the cost.
func (r *againRig) agreesWith(t *testing.T, model *placeModel, flow string) {
	t.Helper()

	r.childFails["21"], r.childFails["22"] = model.fails[0], model.fails[1]
	engine, client := r.h.engine(t), r.h.client(t, testVersion)

	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("ends %v\n%s", model.ends, flow)
		}
	})

	_, err := engine.RunFile(testItem, testProject, flowFile(t, flow, againPrompt), modeOff())
	noted := 0

	for walk := 1; ; walk++ {
		require.Less(t, walk, 30, "the run never passes: %v", err)
		require.Equal(t, model.walk(), endOfWalk(err), "walk %d ended with %v", walk, err)
		r.matches(t, model, walk)

		view, viewErr := client.Steps(testRun)
		require.NoError(t, viewErr)
		require.GreaterOrEqual(t, view.Spent.Cost, float64(model.least())-0.001, "walk %d", walk)
		require.LessOrEqual(t, view.Spent.Cost, float64(model.total)+0.001, "walk %d", walk)

		noted += min(1, len(view.LoopSteps))

		if err == nil {
			t.Logf("LOOPNOTE walks=%d noted=%d", walk, noted)

			return
		}

		_, err = resumeAndJoin(t, engine, client)
	}
}

// matches compares the starts and the shown results with the model after a walk.
func (r *againRig) matches(t *testing.T, model *placeModel, walk int) {
	t.Helper()
	r.mixesNoStarts(t)
	require.Equal(t, model.total, r.state().total, "walk %d starts as many agents as the model says", walk)

	for i, p := range model.calls {
		for k, one := range p.rounds {
			if one.recorded && one.done != "" {
				key := fmt.Sprintf("p%d.%d", i, k)
				require.Equal(t, fmt.Sprintf("%s %s file-of-%s", key, one.done, one.done), r.shownAt(key), "walk %d shows the result of the call", walk)
			}
		}
	}
}

// endOfWalk names the end of a walk as the model does. A walked spawn that refuses its child has an end that the model does not know.
func endOfWalk(err error) string {
	switch {
	case err == nil:
		return ""
	case strings.Contains(err.Error(), "Run beehest resume "):
		return "refused spawn"
	case strings.Contains(err.Error(), againFails):
		return "child"
	}

	return "output"
}

// childSteps are the records of a run that started the child 21 and then ran the agent call a.
func childSteps(after ...dbos.StepInfo) []dbos.StepInfo {
	steps := append([]dbos.StepInfo{
		{StepName: itemName, ChildWorkflowID: "item-21-r1"}, {StepName: phaseName, ChildWorkflowID: "phase-1"}, {StepName: "agent:a#1/read1", Output: `{"text":"done"}`},
	}, after...)
	for i := range steps {
		steps[i].StepID = i
	}

	return steps
}

// TestResumePlace_TheRewindForAFailedChildStopsWhereTheRunReadTheFailure holds the step that a resume goes back to for the failed child 21.
func TestResumePlace_TheRewindForAFailedChildStopsWhereTheRunReadTheFailure(t *testing.T) {
	t.Parallel()

	outcome := childOutcome{Item: "21"}
	gathered, err := json.Marshal(map[string]any{"outcomes": []childOutcome{outcome}})
	require.NoError(t, err)
	first, err := json.Marshal(map[string]any{"ended": []endedRun{{Outcome: outcome}}})
	require.NoError(t, err)

	later := []dbos.StepInfo{{StepName: phaseName, ChildWorkflowID: "phase-2"}, {StepName: "agent:b#2/read1", Output: `{"text":"done"}`}}

	for name, c := range map[string]struct {
		after []dbos.StepInfo
		at    int
	}{
		"after the commit of the last call":    {[]dbos.StepInfo{{StepName: "agent:a#1/commit", Output: `{}`}}, 4},
		"before a gather that read the child":  {append([]dbos.StepInfo{{StepName: gatherKind + "#1", Output: string(gathered)}}, later...), 3},
		"before a first_of that read it":       {append([]dbos.StepInfo{{StepName: firstOfKind + "#1", Output: string(first)}}, later...), 3},
		"before a step that failed":            {append([]dbos.StepInfo{{StepName: "command#1", Error: errFake}}, later...), 3},
		"after a call that a command followed": {append([]dbos.StepInfo{{StepName: "command#1", Output: `{}`}}, later...), 6},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, c.at, resumePoint(childSteps(c.after...), 0, true))
		})
	}
}
