package agent_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/exectest"
)

// waitingAdapter is a CLI that stays open for its commands: "behind <id>" puts a command in the background one hour ago, "begin" starts a model call, "call" is
// a tool call, "end" and "failed" end a turn, and any other line says nothing.
type waitingAdapter struct{ agent.Adapter }

func (waitingAdapter) Calls(line string) agent.Seen {
	word, id, _ := strings.Cut(line, " ")

	switch word {
	case "behind":
		return agent.Seen{Behind: &agent.Behind{ID: id, At: time.Now().Add(-time.Hour)}}
	case "begin":
		return agent.Seen{Begins: true}
	case "call":
		return agent.Seen{Said: []agent.Said{{Call: true, Text: "Bash: ls"}}}
	case "end":
		return agent.Seen{Result: true}
	case "failed":
		return agent.Seen{Result: true, Failed: "the turn failed"}
	}

	return agent.Seen{}
}

// quietTime is the time after an answer in which the run must stay quiet, askTime the longest time of an ask, and againTime the time to the second ask.
const (
	quietTime = 5 * time.Minute
	askTime   = 30 * time.Second
	againTime = 5 * time.Second
)

// quietClock stands in for the timers of a run. It keeps each timer of the quiet time and gives it to started, which decides what the time does.
type quietClock struct {
	mu      sync.Mutex
	timers  []*quietTimer
	total   func()
	started func(*quietTimer)
	// again gets the timer of the second ask. With no again its time passes at once.
	again func(*quietTimer)
	// late makes the time of the first ask pass as soon as late returns. It is nil for asks that are in time.
	late func()
}

// quietTimer is one timer of the quiet time. stopped is true once the run stopped it.
type quietTimer struct {
	fire    func()
	stopped atomic.Bool
}

func (t *quietTimer) Reset(time.Duration) bool { return true }
func (t *quietTimer) Stop() bool               { return !t.stopped.Swap(true) }

func (c *quietClock) AfterFunc(limit time.Duration, fire func()) agent.Timer {
	timer := &quietTimer{fire: fire}

	if limit == quietTime {
		c.keep(timer)

		return timer
	}

	if limit == againTime {
		if c.again == nil {
			go fire()
		} else {
			c.again(timer)
		}

		return timer
	}

	if limit != askTime {
		c.total = fire

		return timer
	}

	if late := c.late; late != nil {
		c.late = nil

		go func() { late(); fire() }()
	}

	return timer
}

func (c *quietClock) keep(timer *quietTimer) {
	c.mu.Lock()
	c.timers = append(c.timers, timer)
	c.mu.Unlock()

	if c.started != nil {
		c.started(timer)
	}
}

func (c *quietClock) all() []*quietTimer {
	c.mu.Lock()
	defer c.mu.Unlock()

	return slices.Clone(c.timers)
}

// run runs the fixture with the clock.
func (c *quietClock) run(f *fixture) agent.Result {
	return agent.Runner{AfterFunc: c.AfterFunc, Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)
}

// logHook is a log that calls at when it gets the line, before the runner reads that line and after it read each earlier one.
type logHook struct {
	line string
	at   func()
}

func (h logHook) Write(data []byte) (int, error) {
	if string(data) == h.line {
		h.at()
	}

	return len(data), nil
}

// logHooks is a log that calls the function of a line when it gets that line (see logHook).
type logHooks map[string]func()

func (h logHooks) Write(data []byte) (int, error) {
	if at := h[string(data)]; at != nil {
		at()
	}

	return len(data), nil
}

// waitingScript is a fake CLI with a server (see servedScript). The step prints the file stream, and stays open in the mode stream. "jobs <url>" and
// "active <url>" are the two calls that ask for the open work. The first prints the file work, and the second says that no session works. The file ask<n>
// runs first on the n-th call when there is one.
const waitingScript = `#!/bin/bash
here=$(dirname "$0")
case "$1" in
serve) exec "$(cat "$here/server")" ` + serveArg + ` "$2" "" "$here" ;;
jobs|active)
  echo "$*" >> "$here/asks"
  n=$(($(wc -l < "$here/asks")))
  if [ -e "$here/ask$n" ]; then . "$here/ask$n"; fi
  if [ "$1" = jobs ]; then cat "$here/work"; else echo idle; fi
  exit 0 ;;
config) exit 0 ;;
esac
cat > "$here/stdin"
cat "$here/stream"
if [ "$(cat "$here/mode")" = stream ]; then exec sleep 30; fi
`

// waitingFixture is a run of waitingAdapter with a server that prints the lines, with an output file that holds the answer, or none for an empty answer.
func waitingFixture(t *testing.T, mode, lines, answer string) (*fixture, string) {
	t.Helper()

	f := newFixture(t, "claude", claude.Name, mode)

	return f, waiting(t, f, lines, answer)
}

// waiting makes the fixture a run of waitingAdapter (see waitingFixture) and returns its output file.
func waiting(t *testing.T, f *fixture, lines, answer string) string {
	t.Helper()

	f.spec.Adapter = waitingAdapter{f.spec.Adapter}
	withServer(t, f, map[string]string{"stream": lines, "work": "open a\n"})
	require.NoError(t, exectest.Write(filepath.Join(f.records, "claude"), waitingScript))

	output := filepath.Join(t.TempDir(), "output.json")
	f.spec.Write = []string{output}

	if answer != "" {
		require.NoError(t, os.WriteFile(output, []byte(answer), 0o600))
	}

	return output
}

const answeredNote = "the agent gave its answer, so the step ended"

func TestRunner_ARunThatWaitsForItsCommandsEndsOnlyWithItsAnswer(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	for name, row := range map[string]struct { //nolint:paralleltest // t.Setenv changes PATH for the process
		lines  string
		answer string
		ended  bool
	}{
		"an answer":                         {lines: "behind a\nend\n", answer: `{}`, ended: true},
		"two commands":                      {lines: "behind a\nbehind b\nend\n", answer: `{}`, ended: true},
		"a later turn":                      {lines: "behind a\nbegin\nbehind b\ncall\nbegin\nend\n", answer: `{}`, ended: true},
		"no answer":                         {lines: "behind a\nend\n"},
		"an answer that is no object":       {lines: "behind a\nend\n", answer: `[]`},
		"a last turn that failed":           {lines: "behind a\nfailed\n", answer: `{}`},
		"a turn that is not over":           {lines: "behind a\ncall\n", answer: `{}`},
		"no command went to the background": {lines: "end\n", answer: `{}`},
	} {
		t.Run(name, func(t *testing.T) {
			mode := "streamend"
			if row.ended {
				mode = "stream"
			}

			f, _ := waitingFixture(t, mode, row.lines, row.answer)
			clock := &quietClock{started: func(timer *quietTimer) { go timer.fire() }}

			got := clock.run(f)

			assert.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
			assert.Zero(t, got.ExitCode)
			assert.Equal(t, row.ended, strings.Contains(got.Note, answeredNote), got.Note)
			assert.Len(t, clock.all(), map[bool]int{true: 1}[row.ended], "the quiet time starts only when the run can end")
			assert.True(t, strings.HasSuffix(f.log.String(), row.lines), "the log holds each line: %s", f.log.String())
		})
	}
}

func TestRunner_AnAnswerBehindALinkIsNoAnswer(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, output := waitingFixture(t, "streamend", heldLines, "")
	require.NoError(t, os.WriteFile(output+".real", []byte(`{}`), 0o600))
	require.NoError(t, os.Symlink(output+".real", output))

	clock := &quietClock{}
	got := clock.run(f)

	assert.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Empty(t, clock.all())
}

func TestRunner_EachOutputFileMustHoldItsAnswer(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	for name, both := range map[string]bool{"two answers": true, "the second file is missing": false} { //nolint:paralleltest // t.Setenv changes PATH for the process
		t.Run(name, func(t *testing.T) {
			f, output := waitingFixture(t, map[bool]string{true: "stream", false: "streamend"}[both], heldLines, `{}`)
			f.spec.Write = append(f.spec.Write, output+".second")

			if both {
				require.NoError(t, os.WriteFile(output+".second", []byte(`{}`), 0o600))
			}

			clock := &quietClock{started: func(timer *quietTimer) { go timer.fire() }}
			got := clock.run(f)

			assert.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
			assert.Equal(t, both, strings.Contains(got.Note, answeredNote), got.Note)
			assert.Equal(t, both, len(clock.all()) > 0, "the quiet time starts only when each file holds its answer")
		})
	}
}

// The time passes only after the run read the line that ends the quiet, so each timer fires too late, as a timer does that fires while the line comes.
func TestRunner_AnEventInTheQuietTimeKeepsTheRunOpen(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	for name, event := range map[string]string{ //nolint:paralleltest // t.Setenv changes PATH for the process
		"a model call":  "begin\n",
		"a tool call":   "call\n",
		"a failed turn": "failed\n",
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := waitingFixture(t, "streamend", heldLines+event+"last\n", `{}`)
			clock := &quietClock{}
			f.spec.Log = logHook{line: "last\n", at: func() {
				for _, timer := range clock.all() {
					assert.True(t, timer.stopped.Load(), "the event stops the quiet time")
					timer.fire()
				}
			}}

			got := clock.run(f)

			assert.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
			assert.Empty(t, got.Note)
			assert.Len(t, clock.all(), 1)
			assert.NoFileExists(t, filepath.Join(f.records, "asks"), "a quiet time that a line stopped asks nothing")
		})
	}
}

func TestRunner_EachLineStartsTheQuietTimeAgain(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, _ := waitingFixture(t, "stream", heldLines+"text\n", `{}`)
	clock := &quietClock{}
	clock.started = func(timer *quietTimer) {
		if timers := clock.all(); len(timers) == 2 {
			assert.True(t, timers[0].stopped.Load(), "the line stops the first quiet time")

			go timer.fire()
		}
	}

	got := clock.run(f)

	assert.Contains(t, got.Note, answeredNote)
	assert.Len(t, clock.all(), 2)
}

func TestRunner_AnAnswerThatIsGoneBeforeAnAskEndsNothing(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	for name, first := range map[string]bool{"before the first ask": true, "before the second ask": false} { //nolint:paralleltest // t.Setenv changes PATH for the process
		t.Run(name, func(t *testing.T) {
			f, output := waitingFixture(t, "streamend", heldLines+"last\n", `{}`)

			var second *quietTimer

			remove := func() {
				if err := os.Remove(output); err != nil {
					t.Error(err)
				}
			}

			clock := &quietClock{again: func(timer *quietTimer) { second = timer }}
			f.spec.Log = logHook{line: "last\n", at: func() {
				if first {
					remove()
				}

				clock.all()[0].fire()
				assert.Equal(t, first, second == nil, "only an answer that is still there gets a second ask")

				if second != nil {
					remove()
					second.fire()
				}
			}}

			got := clock.run(f)

			assert.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
			assert.Empty(t, got.Note)
			assert.Len(t, clock.all(), 1)
		})
	}
}

func TestRunner_ALimitThatComesInTheQuietTimeWins(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, _ := waitingFixture(t, "stream", heldLines, `{}`)
	f.spec.Timeout = time.Hour
	clock := &quietClock{}
	clock.started = func(*quietTimer) { go clock.total() }

	got := clock.run(f)

	assert.Equal(t, agent.OutcomeTimedOut, got.Outcome, got.Note)
	assert.True(t, clock.all()[0].stopped.Load(), "the end of the run stops the quiet time")
}

// awaitFile waits until the file is there. It can run beside the test, so it does not stop it.
func awaitFile(t *testing.T, file string) {
	t.Helper()

	assert.Eventually(t, func() bool { _, err := os.Stat(file); return err == nil }, 20*time.Second, 5*time.Millisecond, "the file %s", file)
}

// heldLines are the lines of a run that has its answer and stays open for its command.
const heldLines = "behind a\nend\n"

// noAnswerText starts the line that the log of a run gets for an ask with no answer.
const noAnswerText = "beehest: the step has its answer, but the server of the CLI did not say which work is open, so the step goes on: "

// writeAsks writes the scripts of the calls that ask for the open work: the n-th call runs asks[n].
func writeAsks(t *testing.T, f *fixture, asks map[int]string) {
	t.Helper()

	for n, script := range asks {
		require.NoError(t, os.WriteFile(filepath.Join(f.records, "ask"+strconv.Itoa(n)), []byte(script), 0o600))
	}
}

// Each full ask is two calls, for the jobs and then for the sessions, and two full asks must find no other work.
func TestRunner_ARunWhoseServerNamesOtherWorkOrDoesNotAnswerGoesOn(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	for name, row := range map[string]struct { //nolint:paralleltest // t.Setenv changes PATH for the process
		asks   map[int]string
		late   bool
		quiet  int
		reason string
	}{
		"a session works":                       {asks: map[int]string{2: "echo open s; exit 0"}},
		"a job of a subagent runs":              {asks: map[int]string{1: "echo open a b; exit 0"}},
		"the second ask finds a session":        {asks: map[int]string{4: "echo open s; exit 0"}},
		"the second ask finds a job":            {asks: map[int]string{3: "echo open b; exit 0"}},
		"the second ask has no answer":          {asks: map[int]string{3: "exit 0"}, reason: "the answer cannot be read"},
		"a list of jobs of another form":        {asks: map[int]string{1: "echo '<html>'; exit 0"}, reason: "the answer cannot be read"},
		"an answer on sessions of another form": {asks: map[int]string{2: "echo '<html>'; exit 0"}, reason: "the answer cannot be read"},
		"an ask that fails":                     {asks: map[int]string{1: "echo idle; exit 1"}, reason: "exit status 1"},
		"two asks that fail give one line":      {asks: map[int]string{1: "exit 1", 2: "exit 1"}, quiet: 3, reason: "exit status 1"},
		"an ask that takes too long":            {asks: map[int]string{1: "exec sleep 300"}, late: true, reason: "it gave no answer in 30s"},
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := waitingFixture(t, "stream", heldLines, `{}`)
			writeAsks(t, f, row.asks)

			clock := &quietClock{started: func(timer *quietTimer) { go timer.fire() }}
			if row.late {
				clock.late = func() { awaitFile(t, filepath.Join(f.records, "asks")) }
			}

			got := clock.run(f)

			assert.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
			assert.Contains(t, got.Note, answeredNote, "a later ask ends the run")
			assert.Len(t, clock.all(), max(row.quiet, 2), "the quiet time starts again after the ask")

			_, said, found := strings.Cut(f.log.String(), noAnswerText)
			assert.Equal(t, row.reason != "", found, "the log: %s", f.log.String())
			assert.True(t, strings.HasSuffix(said, row.reason+"\n") || !found, "the log: %s", f.log.String())
			assert.NotContains(t, said, noAnswerText, "the log says it once")
		})
	}
}

func TestRunner_ALineBetweenTheTwoAsksStartsTheQuietTimeAgain(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, _ := waitingFixture(t, "streamend", heldLines+"text\nlast\n", `{}`)

	var second *quietTimer

	clock := &quietClock{again: func(timer *quietTimer) { second = timer }}
	f.spec.Log = logHooks{
		"text\n": func() { clock.all()[0].fire() },
		"last\n": func() {
			assert.Len(t, clock.all(), 2, "the line starts the whole quiet time")

			if assert.NotNil(t, second, "the first ask found no other work") {
				assert.True(t, second.stopped.Load())
				second.fire()
			}
		},
	}

	got := clock.run(f)

	assert.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Empty(t, got.Note)
	assert.Equal(t, 2, strings.Count(record(t, f.records, "asks"), "http"), "the time that the line stopped asks nothing")
}

func TestRunner_ALineThatComesDuringTheAskKeepsTheRunOpen(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	// The hook of the line "last" runs before the run reads that line, so timers counts the quiet times up to the line before it.
	for line, timers := range map[string]int{"begin\n": 1, "text\n": 2} { //nolint:paralleltest // t.Setenv changes PATH for the process
		t.Run(strings.TrimSpace(line), func(t *testing.T) {
			f, _ := waitingFixture(t, "streamend", heldLines+line+"last\n", `{}`)
			require.NoError(t, os.WriteFile(filepath.Join(f.records, "ask1"), []byte(exectest.LoopUntil(`[ -e "$here/release" ]`)), 0o600))

			clock, done := &quietClock{again: func(*quietTimer) { t.Error("an ask that a line overtook gives no second ask") }}, make(chan struct{})
			f.spec.Log = logHooks{
				line: func() {
					go func() { clock.all()[0].fire(); close(done) }()

					awaitFile(t, filepath.Join(f.records, "asks"))
				},
				"last\n": func() {
					if err := os.WriteFile(filepath.Join(f.records, "release"), nil, 0o600); err != nil {
						t.Error(err)
					}

					<-done
					assert.Len(t, clock.all(), timers, "only the line starts a quiet time")
				},
			}

			got := clock.run(f)

			assert.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
			assert.Empty(t, got.Note)
		})
	}
}

func TestRunner_ALastLineWithNoEndStartsNoQuietTime(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, _ := waitingFixture(t, "streamend", strings.TrimSuffix(heldLines, "\n"), `{}`)

	clock := &quietClock{}
	got := clock.run(f)

	assert.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Empty(t, clock.all(), "the run reads this line after its CLI ended")
}

func TestRunner_ARunThatEndsDuringTheAskStopsTheAsk(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, _ := waitingFixture(t, "stream", heldLines, `{}`)
	f.spec.Timeout = time.Hour
	pid := filepath.Join(f.records, "askpid")
	require.NoError(t, os.WriteFile(filepath.Join(f.records, "ask1"), []byte("echo $$ > \"$here/askpid.tmp\"; mv \"$here/askpid.tmp\" \"$here/askpid\"; exec sleep 300"), 0o600))

	clock := &quietClock{}
	clock.started = func(timer *quietTimer) {
		go timer.fire()
		go func() {
			awaitFile(t, pid)
			clock.total()
		}()
	}

	got := clock.run(f)

	assert.Equal(t, agent.OutcomeTimedOut, got.Outcome, got.Note)

	asker, err := strconv.Atoi(record(t, f.records, "askpid"))
	require.NoError(t, err)
	require.ErrorIs(t, syscall.Kill(asker, 0), syscall.ESRCH, "the ask ended with the run")
	assert.Len(t, clock.all(), 1, "no quiet time starts after the run")
	assert.NotContains(t, f.log.String(), noAnswerText, "the end of the run stopped the ask")
}

func TestRunner_ARunWithNoServerToAskDoesNotEndEarly(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "streamend")
	f.spec.Adapter = waitingAdapter{f.spec.Adapter}
	output := filepath.Join(t.TempDir(), "output.json")
	f.spec.Write = []string{output}
	require.NoError(t, os.WriteFile(output, []byte(`{}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(f.records, "stream"), []byte(heldLines), 0o600))

	clock := &quietClock{}
	got := clock.run(f)

	assert.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Empty(t, clock.all())
}

func TestRunner_TheAskOfAConfinedRunReachesOnlyItsServer(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confined(t, "stream")
	waiting(t, f, heldLines, `{}`)

	got := (&quietClock{started: func(timer *quietTimer) { go timer.fire() }}).run(f)
	require.Contains(t, got.Note, answeredNote)

	asks := plansOf(enforcer, func(argv []string) bool { return slices.Contains(argv, "jobs") || slices.Contains(argv, "active") })
	require.Len(t, asks, 4)

	started := serverPorts(enforcer)
	require.Len(t, started, 2, "the server that reads the config, then the server of the step")

	servers := started[1:]
	for _, ask := range asks {
		assert.Equal(t, servers, ask.Loopback, "the ask connects to the port of the server of the step")
		assert.False(t, ask.Network, "and has no network")
	}

	url := " http://127.0.0.1:" + strconv.Itoa(servers[0])
	assert.Equal(t, strings.TrimSpace(strings.Repeat("jobs"+url+"\nactive"+url+"\n", 2)), record(t, f.records, "asks"), "each ask reads the jobs before the sessions")
}
