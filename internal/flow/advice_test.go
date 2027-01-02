package flow

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// hintState is a store that holds the run of one item in one state.
type hintState struct {
	engine *Engine
	client *Client
	item   string
	run    string
	// end stops the run that the state left open. The test calls it before the context of the client ends.
	end func()
}

const hintSecondRoundFails = `def main(item):
    if round_pass().number == 0:
        next_pass()
        return None
    fail("boom")
`

func hintItem(t *testing.T, flow string, stopRC int) (hintState, *harness) {
	t.Helper()

	h := newHarness(t)
	if stopRC != 0 {
		h.commands.reply = func(CommandRequest) (CommandOutput, error) { return CommandOutput{RC: stopRC}, nil }
	}

	s := hintState{engine: h.engine(t), client: h.client(t, testVersion), item: testItem, run: testRun}
	_, err := s.engine.RunFile(testItem, testProject, writeFlow(t, flow), modeOff())
	t.Logf("the run: %v", err)

	return s, h
}

func hintOpenItem(t *testing.T) hintState {
	t.Helper()

	h := newHarness(t)
	h.flowIs(t, askOnlyFlow)
	s := hintState{engine: h.engine(t), client: h.client(t, testVersion), item: testItem, run: testRun}
	done := runInBackground(s.engine, testItem)
	waitOn(t, ownerAsks(t, h))
	s.end = func() {
		_ = s.client.CancelRun(testRun) //nolint:errcheck // the row may have ended the run

		h.tick(t)
		receive(t, done)
	}

	return s
}

// hintCanceledItem is an item whose run was canceled while it asked its question.
func hintCanceledItem(t *testing.T) hintState {
	t.Helper()

	h := newHarness(t)
	h.flowIs(t, askOnlyFlow)
	s := hintState{engine: h.engine(t), client: h.client(t, testVersion), item: testItem, run: testRun}
	done := runInBackground(s.engine, testItem)
	waitOn(t, ownerAsks(t, h))
	require.NoError(t, s.client.Cancel(testItem))
	h.tick(t)
	receive(t, done)
	s.end = func() { _ = s.client.CancelRun(testRun) } //nolint:errcheck // a row that does not resume the run has nothing to cancel

	return s
}

func hintOpenPass(t *testing.T) hintState {
	t.Helper()

	w := openWaitingPass(t)

	return hintState{engine: w.engine, client: w.client, item: testRound, run: w.pass}
}

var hintStates = []struct {
	name  string
	build func(*testing.T) hintState
}{
	{"open", hintOpenItem},
	{"done", func(t *testing.T) hintState {
		t.Helper()
		s, _ := hintItem(t, "def main(item):\n    pass\n", 0)

		return s
	}},
	{"failed", func(t *testing.T) hintState {
		t.Helper()
		s, _ := hintItem(t, bodyFlow(`fail("boom")`), 0)

		return s
	}},
	{"stopped", func(t *testing.T) hintState {
		t.Helper()
		s, _ := hintItem(t, bodyFlow(`command(name = "x", run = ["probe"], stop_on_rc = [3])`), 3)

		return s
	}},
	{"canceled", hintCanceledItem},
	{"open pass", hintOpenPass},
	{"failed pass", func(t *testing.T) hintState {
		t.Helper()

		h := roundOfNoRepository(t)
		s := hintState{engine: h.engine(t), client: h.client(t, testVersion), item: testRound, run: passID(testRoundBase, 1, 1)}
		_, err := s.engine.RunFile(testRound, testProject, writeFlow(t, hintSecondRoundFails), modeOff())
		require.NoError(t, err)
		pollRunState(t, s.client, s.run, runFailed)

		return s
	}},
	{"canceled pass", func(t *testing.T) hintState {
		t.Helper()

		s := hintOpenPass(t)
		require.NoError(t, s.client.CancelRun(s.run))

		return s
	}},
}

func hintSend(t *testing.T, c *Client, id string) error {
	t.Helper()

	_, err := c.Send(id, Outgoing{Topic: "go", Value: text(t, "x")})

	return err
}

func hintSay(c *Client, id string) error {
	_, err := c.Listening(id)

	return err
}

// hintRun is beehest run for an item. It answers a refusal of the start; an error of the run itself is not one.
func hintRun(t *testing.T, s hintState, item string) error {
	t.Helper()

	_, err := s.engine.RunFile(item, testProject, writeFlow(t, "def main(item):\n    pass\n"), modeOff())

	for _, refusal := range []error{ErrWrongState, ErrBadItem, errRunFailed, errNoRun, errProjectConflict, errStranded, context.DeadlineExceeded} {
		if errors.Is(err, refusal) {
			return err
		}
	}

	return nil
}

var hintCommands = []struct {
	name string
	run  func(*testing.T, hintState) error
}{
	{"resume", func(_ *testing.T, s hintState) error { return s.client.Resume(s.item) }},
	{"cancel", func(_ *testing.T, s hintState) error { return s.client.Cancel(s.item) }},
	{"answer", func(_ *testing.T, s hintState) error { return s.client.Reply(s.item, Reply{Text: "x"}) }},
	{"send", func(t *testing.T, s hintState) error {
		t.Helper()

		return hintSend(t, s.client, s.item)
	}},
	{"say", func(_ *testing.T, s hintState) error { return hintSay(s.client, s.item) }},
	{"resume run id", func(_ *testing.T, s hintState) error { return s.client.Resume(s.run) }},
	{"cancel run id", func(_ *testing.T, s hintState) error { return s.client.Cancel(s.run) }},
	{"answer run id", func(_ *testing.T, s hintState) error { return s.client.Reply(s.run, Reply{Text: "x"}) }},
	{"send run id", func(t *testing.T, s hintState) error {
		t.Helper()

		return hintSend(t, s.client, s.run)
	}},
	{"say run id", func(_ *testing.T, s hintState) error { return hintSay(s.client, s.run) }},
	{"run", func(t *testing.T, s hintState) error {
		t.Helper()

		return hintRun(t, s, s.item)
	}},
}

var namedCommand = regexp.MustCompile(`beehest (cancel --run|cancel|resume|run) ([A-Za-z0-9/_-]*[A-Za-z0-9])`)

// hintProse holds the words that end a command in the text of a hint.
var hintProse = map[string]bool{"to": true, "and": true, "again": true, "then": true, "or": true, "for": true, "first": true}

// wholeCommands gives each beehest command of a text with every word of it, up to a mark or a word of prose.
func wholeCommands(text string) []string {
	var found []string

	for _, rest := range strings.Split(text, "beehest ")[1:] {
		var words []string

		for _, word := range strings.Fields(rest) {
			if hintProse[word] {
				break
			}

			bare := strings.TrimRight(word, ".,;:)`")
			words = append(words, bare)

			if bare != word {
				break
			}
		}

		if len(words) > 0 {
			found = append(found, strings.Join(words, " "))
		}
	}

	return found
}

func TestWholeCommands_ReadEachWordUpToAMarkOrProse(t *testing.T) {
	t.Parallel()

	for text, want := range map[string][]string{
		"Run beehest resume 12 to continue it":                {"resume 12"},
		"Run beehest retry 12, or beehest resume 12.":         {"retry 12", "resume 12"},
		"run `beehest resume 12` and then `beehest run 12 p`": {"resume 12", "run 12 p"},
		"Run beehest run 12 p wrong to start again":           {"run 12 p wrong"},
		"Run beehest cancel --run item-12-r1, then go on":     {"cancel --run item-12-r1"},
		"no command, and this beehest and its store":          nil,
	} {
		assert.Equal(t, want, wholeCommands(text), text)
	}
}

// openState is true for a state whose run is open: beehest run joins that run.
func openState(name string) bool {
	return strings.HasPrefix(name, "open")
}

// hintNamesStep checks a refusal that names no command: it says how to reach the run, or it needs no next step.
func hintNamesStep(t *testing.T, s hintState, state string, err error) {
	t.Helper()

	// A run that ended with no pass to end needs no next step after a cancel.
	nothingLeft := state != "open pass" && state != "failed pass" && strings.HasSuffix(err.Error(), "has nothing to cancel")
	guided := strings.Contains(err.Error(), "Give the item id "+s.item)
	assert.True(t, guided || nothingLeft, "the refusal names no next step: %v", err)
}

// errHint is the answer to a command that is not one of this item, with each of its words.
var errHint = errors.New("the hint names a command that does not fit the run")

// acceptHint runs one whole command that a hint names, and answers its refusal. A wrong id, a word too many and a command that does not exist are refused too.
func acceptHint(t *testing.T, s hintState, state, command string) error {
	t.Helper()

	switch command {
	case "status":
		return nil
	case "cancel --run " + s.run:
		return s.client.CancelRun(s.run)
	case "cancel " + s.item:
		return s.client.Cancel(s.item)
	case "resume " + s.item:
		return s.client.Resume(s.item)
	case "run " + s.item + " " + testProject:
		if openState(state) {
			return nil // the run joins the open run
		}

		return hintRun(t, s, s.item)
	}

	return fmt.Errorf("%w: beehest %s", errHint, command)
}

func TestAcceptHint_RefusesACommandThatDoesNotFitTheRun(t *testing.T) {
	t.Parallel()

	s, _ := hintItem(t, bodyFlow(`fail("boom")`), 0)

	for _, command := range []string{"resume 99", "retry 12", "resume 12 now", "run 12", "run 12 " + testProject + " now", "cancel --run item-99-r1"} {
		require.ErrorIs(t, acceptHint(t, s, "failed", command), errHint, command)
	}

	require.NoError(t, acceptHint(t, s, "failed", "resume 12"))
}

// hintTexts holds the whole refusal of a run id, for an open run and for a failed run.
var hintTexts = map[string]string{
	"open/resume run id":   "item-12-r1 is a run id, not an item id: that run of item 12 is running. Give the item id 12 in place of the run id",
	"failed/resume run id": "item-12-r1 is a run id, not an item id: that run of item 12 is failed. Run beehest resume 12 to continue it from its last finished step",
}

// checkHints runs one command in one state, and each command that its refusal names.
func checkHints(t *testing.T, state, command string, s hintState, err error) {
	t.Helper()

	if want, pinned := hintTexts[state+"/"+command]; pinned {
		require.EqualError(t, err, want)
	}

	if state == "stopped" {
		assert.NotContains(t, err.Error(), " is done", "a stopped run is not done")
	}

	if openState(state) {
		assert.NotContains(t, err.Error(), "to start again", "a run of the item joins an open run and starts nothing")
	}

	named := wholeCommands(err.Error())
	if len(named) == 0 {
		hintNamesStep(t, s, state, err)
	}

	for _, command := range named {
		require.NoError(t, acceptHint(t, s, state, command), "beehest %s", command)
	}
}

// Each command that a hint names is accepted, in the order that the hint gives them.
func TestHints_EveryNamedCommandIsAccepted(t *testing.T) {
	t.Parallel()

	for _, state := range hintStates {
		for _, command := range hintCommands {
			if command.name == "run" && openState(state.name) {
				continue // beehest run joins an open run and prints no hint
			}

			t.Run(state.name+"/"+command.name, func(t *testing.T) {
				t.Parallel()

				s := state.build(t)
				if s.end != nil {
					defer s.end()
				}

				if err := command.run(t, s); err != nil {
					t.Logf("%s: %v", command.name, err)
					checkHints(t, state.name, command.name, s, err)
				}
			})
		}
	}
}

func TestChangedStep_NamesACommandThatWorksOnTheRunAsItIsNow(t *testing.T) {
	t.Parallel()

	row := func(status dbos.WorkflowStatusType, change func(row *dbos.WorkflowStatus)) run {
		one := dbos.WorkflowStatus{ID: testRun, Name: itemName, Status: status, ApplicationVersion: testVersion, Input: `{"item":"` + testItem + `"}`}
		if change != nil {
			change(&one)
		}

		return run{Status: one}
	}

	const status = "Run beehest status to see the run"

	for name, c := range map[string]struct {
		now  run
		want string
	}{
		"it is done":   {row(dbos.WorkflowStatusSuccess, nil), "Run beehest run " + testItem + " to start again"},
		"it failed":    {row(dbos.WorkflowStatusError, nil), "Run beehest resume " + testItem + " to continue it from its last finished step"},
		"it is open":   {row(dbos.WorkflowStatusPending, nil), status},
		"it is queued": {row(dbos.WorkflowStatusEnqueued, nil), status},
		"it failed under another build": {
			row(dbos.WorkflowStatusError, func(row *dbos.WorkflowStatus) { row.ApplicationVersion = otherBuild }),
			"Run beehest resume " + testItem + " --on-this-build to continue it from its last finished step",
		},
		"another run started it": {row(dbos.WorkflowStatusError, func(row *dbos.WorkflowStatus) { row.ParentWorkflowID = "item-11-r1" }), status},
		"it is a gate":           {row(dbos.WorkflowStatusError, func(row *dbos.WorkflowStatus) { row.Name = exclusiveName }), status},
		"its input is not read":  {row(dbos.WorkflowStatusError, func(row *dbos.WorkflowStatus) { row.Input = "not json" }), status},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, c.want, changedStep(c.now, testVersion))
		})
	}
}
