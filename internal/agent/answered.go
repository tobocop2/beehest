package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tobocop2/beehest/internal/fstree"
)

// errAnswered ends a run whose agent gave its answer and left a command in the background.
var errAnswered = errors.New("answered")

// answeredNote is the note of a run that errAnswered ended.
const answeredNote = "the agent gave its answer, so the step ended and beehest stopped its commands in the background"

// quietAfterAnswer is the time in which a command in the background can still end and wake the agent after its answer. The output of a CLI does not tell an
// early answer from the last one.
const quietAfterAnswer = 5 * time.Minute

// askLimit is the longest time that the server of the run gets to say which work is open.
const askLimit = 30 * time.Second

// errAskLimit ends an ask that passes askLimit.
var errAskLimit = fmt.Errorf("it gave no answer in %s", askLimit)

// secondAsk is the time between the two asks that must both find no other work. Work that ends wakes its session a moment later, and for that moment the
// server can name neither of them.
const secondAsk = 5 * time.Second

// answerWatch passes whole output lines on, then cancels the run with errAnswered when the CLI stays open only for commands that the agent did not wait for.
// All of these must hold for quietAfterAnswer with no new line, and in any other case the run goes on:
//   - The last turn is over with no error, and no model call or tool call came after it.
//   - The agent put a shell command in the background.
//   - Each output file holds a JSON object that is newer than the last command that went to the background. A file that is missing, older or not whole
//     means that the agent still needs the command, which wakes it.
//
// Then the server of the run must name its open work, and all of it must be commands that this agent put in the background. The output cannot tell this: a
// CLI prints nothing while a model that a command woke is silent, or while a subagent works. A second ask after secondAsk must say the same. After any other
// answer, or none, the quiet time starts again, and the log says once why there was no answer.
type answerWatch struct {
	out     io.Writer
	adapter Adapter
	// writing keeps the lines of the CLI and the line of tell apart.
	writing sync.Mutex
	files   []string
	after   func(d time.Duration, fire func()) Timer
	cancel  context.CancelCauseFunc
	asks    sync.WaitGroup

	mu    sync.Mutex
	timer Timer
	// quiet counts the stops of the quiet time, so the end of an old one does nothing.
	quiet int
	// open asks the server of the run for the ids of its open work. It is nil for a run with no server, which never ends early.
	open func(ctx context.Context) ([]string, error)
	// stopAsk ends the ask that runs.
	stopAsk context.CancelFunc
	// behind is the time at which each command went to the background.
	behind map[string]time.Time
	// over: the last turn ended with no error. clear: the first of the two asks found no other work. told: the log says why an ask had no answer.
	// stopped: the run is over.
	over, clear, told, stopped bool
}

// newAnswerWatch returns the watch of a run. It does nothing until lines come through the writer of before.
func newAnswerWatch(spec Spec, after func(time.Duration, func()) Timer, cancel context.CancelCauseFunc) *answerWatch {
	return &answerWatch{adapter: spec.Adapter, files: spec.Write, after: after, cancel: cancel, stopAsk: func() {}, behind: map[string]time.Time{}}
}

// before puts the watch in front of out for a run that has output files, and returns out itself for any other run.
func (w *answerWatch) before(out io.Writer) io.Writer {
	if len(w.files) == 0 {
		return out
	}

	w.out = out

	return w
}

// served gives the watch the ask of the server that the run started.
func (w *answerWatch) served(open func(ctx context.Context) ([]string, error)) {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.open = open
}

func (w *answerWatch) Write(data []byte) (int, error) {
	n, err := w.pass(data)

	w.mu.Lock()
	defer w.mu.Unlock()

	w.clear = false

	for line := range strings.Lines(string(data)) {
		w.see(w.adapter.Calls(strings.TrimSuffix(line, "\n")))
		w.stopTimer()

		if w.answered() {
			w.startTimer()
		}
	}

	return n, err
}

func (w *answerWatch) pass(data []byte) (int, error) {
	w.writing.Lock()
	defer w.writing.Unlock()

	return w.out.Write(data)
}

// see keeps what one output line says of the turn and of a command that went to the background.
func (w *answerWatch) see(seen Seen) {
	if seen.Behind != nil {
		w.behind[seen.Behind.ID] = seen.Behind.At
	}

	switch {
	case seen.Result || seen.Failed != "":
		w.over = seen.Failed == ""
	case seen.Begins || slices.ContainsFunc(seen.Said, func(s Said) bool { return s.Call }):
		w.over = false
	}
}

// answered reports whether the run can end once it was quiet for long enough.
func (w *answerWatch) answered() bool {
	if w.stopped || w.open == nil || !w.over || len(w.behind) == 0 {
		return false
	}

	last := slices.MaxFunc(slices.Collect(maps.Values(w.behind)), time.Time.Compare)

	return !slices.ContainsFunc(w.files, func(file string) bool { return !holdsObjectSince(file, last) })
}

// end asks the server at the end of the quiet time with this number, and cancels the run at the second ask that finds only its commands open.
func (w *answerWatch) end(quiet int) {
	ctx, ok := w.ask(quiet)
	if !ok {
		return
	}

	defer w.asks.Done()

	ids, err := w.open(ctx)
	if err != nil {
		w.tell(cmp.Or(context.Cause(ctx), err))
	}

	w.decide(quiet, err == nil && w.onlyBehind(ids))
}

// tell writes the reason of the first ask with no answer to the log. An ask that the end of the run stopped is not one.
func (w *answerWatch) tell(reason error) {
	w.mu.Lock()
	say := !w.stopped && !w.told
	w.told = w.told || say
	w.mu.Unlock()

	if say {
		_, _ = w.pass(fmt.Appendf(nil, "beehest: the step has its answer, but the server of the CLI did not say which work is open, so the step goes on: %v\n", reason)) //nolint:errcheck // the next line of the CLI reports a log that fails
	}
}

// decide ends the run, or starts the time to the next ask, after the ask at the end of the quiet time with this number. It looks at the run
// again, because a line can come at any time, and a command can change the file.
func (w *answerWatch) decide(quiet int, done bool) {
	w.mu.Lock()
	defer w.mu.Unlock()

	switch {
	case quiet != w.quiet || !w.answered():
	case done && w.clear:
		w.cancel(errAnswered)
	default:
		w.clear = done
		w.startTimer()
	}
}

// onlyBehind reports whether each id is a command that the agent put in the background.
func (w *answerWatch) onlyBehind(ids []string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()

	return !slices.ContainsFunc(ids, func(id string) bool { return w.behind[id].IsZero() })
}

// ask returns the context of the ask at the end of the quiet time with this number, or false when the run no longer waits for that time.
func (w *answerWatch) ask(quiet int) (context.Context, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if quiet != w.quiet {
		return nil, false
	}

	ctx, cancel := context.WithCancelCause(context.Background())
	limit := w.after(askLimit, func() { cancel(errAskLimit) })
	w.stopAsk = func() { limit.Stop(); cancel(nil) }

	w.asks.Add(1)

	return ctx, true
}

// stop ends the watch with its run and waits for the end of an ask.
func (w *answerWatch) stop() {
	w.mu.Lock()
	w.stopped = true
	w.stopTimer()
	w.stopAsk()
	w.mu.Unlock()

	w.asks.Wait()
}

// startTimer starts the quiet time, or the time to the second ask after a first one that found no other work.
func (w *answerWatch) startTimer() {
	quiet, wait := w.quiet, quietAfterAnswer
	if w.clear {
		wait = secondAsk
	}

	w.timer = w.after(wait, func() { w.end(quiet) })
}

func (w *answerWatch) stopTimer() {
	w.quiet++

	if w.timer != nil {
		w.timer.Stop()
	}
}

// holdsObjectSince reports whether the file holds one JSON object that was written after at.
func holdsObjectSince(file string, at time.Time) bool {
	raw, err := fstree.ReadRegular(file, maxLineBytes)
	if err != nil {
		return false
	}

	info, err := os.Lstat(file)

	return err == nil && info.ModTime().After(at) && isObject(strings.TrimSpace(string(raw)))
}
