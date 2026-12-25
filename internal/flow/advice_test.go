package flow

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"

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

const hintPassFails = `def main(item):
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
		_, err := s.engine.RunFile(testRound, testProject, writeFlow(t, hintPassFails), modeOff())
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
	{"send", func(t *testing.T, s hintState) error { return hintSend(t, s.client, s.item) }},
	{"say", func(_ *testing.T, s hintState) error { return hintSay(s.client, s.item) }},
	{"resume run id", func(_ *testing.T, s hintState) error { return s.client.Resume(s.run) }},
	{"cancel run id", func(_ *testing.T, s hintState) error { return s.client.Cancel(s.run) }},
	{"answer run id", func(_ *testing.T, s hintState) error { return s.client.Reply(s.run, Reply{Text: "x"}) }},
	{"send run id", func(t *testing.T, s hintState) error { return hintSend(t, s.client, s.run) }},
	{"say run id", func(_ *testing.T, s hintState) error { return hintSay(s.client, s.run) }},
	{"run", func(t *testing.T, s hintState) error {
		t.Helper()

		return hintRun(t, s, s.item)
	}},
}

var namedCommand = regexp.MustCompile(`beehest (cancel --run|cancel|resume|run) ([A-Za-z0-9/_-]*[A-Za-z0-9])`)

// Each command that a hint names is accepted, in the order that the hint gives them.
func TestHints_EveryNamedCommandIsAccepted(t *testing.T) {
	t.Parallel()

	for _, state := range hintStates {
		for _, command := range hintCommands {
			if command.name == "run" && strings.HasPrefix(state.name, "open") {
				continue // beehest run joins an open run and prints no hint
			}

			t.Run(state.name+"/"+command.name, func(t *testing.T) {
				t.Parallel()

				s := state.build(t)
				if s.end != nil {
					defer s.end()
				}

				err := command.run(t, s)
				if err == nil {
					return
				}

				t.Logf("%s: %v", command.name, err)

				if state.name == "stopped" {
					assert.NotContains(t, err.Error(), " is done", "a stopped run is not done")
				}

				named := namedCommand.FindAllStringSubmatch(err.Error(), -1)
				if len(named) == 0 {
					guided := strings.Contains(err.Error(), "Give the item id "+s.item) || strings.Contains(err.Error(), "beehest status")
					// A run that ended with no pass to end needs no next step after a cancel.
					guided = guided || (state.name != "open pass" && state.name != "failed pass" && strings.HasSuffix(err.Error(), "has nothing to cancel"))
					assert.True(t, guided, "the refusal names no next step: %v", err)
				}

				for _, call := range named {
					hint, id := call[1], call[2]

					var refused error

					switch hint {
					case "cancel --run":
						refused = s.client.CancelRun(id)
					case "cancel":
						refused = s.client.Cancel(id)
					case "resume":
						refused = s.client.Resume(id)
					case "run":
						if strings.HasPrefix(state.name, "open") {
							continue // the run joins the open run
						}

						refused = hintRun(t, s, id)
					}

					require.NoError(t, refused, "beehest %s %s", hint, id)
				}
			})
		}
	}
}
