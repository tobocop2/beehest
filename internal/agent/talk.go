package agent

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Message is one text for the agent of a run from a person who follows it. ID is a UUID, so a CLI that gets a message a second time can drop it.
type Message struct {
	ID   string
	Text string
}

// Talk connects one run with the people who follow it. The runner calls Due and Held from one goroutine, and Told also from the goroutine that reads the output.
type Talk struct {
	// Due returns the messages that wait for the run, the oldest first. session is the session that the run resumes, or empty.
	// The runner asks again while the run goes on, and skips a message that it handled already.
	Due func(ctx context.Context, session string) []Message
	// Told says that the message with this id is in the session of the agent. It also gets the ids that the CLI made itself, which the caller ignores.
	Told func(id string)
	// Held says that this run does not take the message with this id, and why.
	Held func(id, reason string)
	// Cut says that the turn for the message with this id, which came after the work of the run ended well, did not end well, and how it ended.
	// The runner calls it after the run ended.
	Cut func(id, reason string)
	// Every is the time between two calls of Due.
	Every time.Duration
}

// Input is how a CLI takes messages on standard input while it runs. Args are the arguments that turn it on.
// Line returns the line that holds the text. The line of the prompt has an empty id.
type Input struct {
	Args []string
	Line func(id, text string) string
}

// noEditsReason is why a step with edits = False takes no message.
const noEditsReason = "a step with edits = False takes no message, so that a review stays independent"

// talksLive reports whether the run takes messages on its standard input while it goes on. The prompt is then the first line of that input.
func talksLive(spec Spec, p Profile, mode PromptMode) bool {
	return spec.Talk != nil && !spec.NoEdits && p.Input != nil && mode == PromptStdin
}

// inputArgs returns the arguments that turn on the messages of a live run, or none for any other run.
func inputArgs(spec Spec, p Profile, mode PromptMode) []string {
	if !talksLive(spec, p, mode) {
		return nil
	}

	return p.Input.Args
}

// talker gives the messages of the followers to one run. A run that is not live takes the messages that wait at its start in its prompt, and holds the later ones.
// A nil talker belongs to a run that nobody can talk to, and does nothing.
type talker struct {
	talk    *Talk
	adapter Adapter
	session string
	prompt  string
	// input is set for a live run. Its standard input is the pipe from in to child.
	input     *Input
	in, child *os.File
	reason    string
	// briefed are the ids of the messages that the prompt holds, and handled the ids that need no second look.
	briefed []string
	handled map[string]bool
	// result gets one value at the first result line of a live run: whether the run can take one more message.
	result chan bool
	stop   context.CancelFunc
	done   chan struct{}
	// mu guards handled and late, which the goroutine that reads the output shares with the one that writes the input.
	mu   sync.Mutex
	late lateTurn
}

// lateTurn is what a live run did after its first result line. ended is true after that line, and well is true when it reported no cap and no error.
// extra is true when a message went to the run after it ended well, and told holds the ids of the messages that the agent got since then.
// open is true while such a message has no result line, and trouble is how the first turn that did not end well ended.
type lateTurn struct {
	ended, well, extra, open bool
	told                     []string
	trouble                  string
}

// newTalker returns the talker of a run, and the spec with the messages that wait in its prompt when the run is not live and may edit.
// The talker of a live run writes the prompt, so it also takes the end of the prompt that the launch names.
func newTalker(ctx context.Context, spec Spec, p Profile, launch Launch) (*talker, Spec) {
	if spec.Talk == nil {
		return nil, spec
	}

	t := &talker{talk: spec.Talk, adapter: spec.Adapter, session: spec.Resume, prompt: spec.Prompt, handled: map[string]bool{}, result: make(chan bool, 1), done: make(chan struct{})}

	switch {
	case spec.NoEdits:
		t.reason = noEditsReason
	case !talksLive(spec, p, launch.Prompt):
		t.reason = p.Binary + " takes no message while it runs"
		spec.Prompt = t.brief(ctx)
	default:
		t.input, t.prompt = p.Input, spec.Prompt+launch.PromptEnd
	}

	return t, spec
}

// brief returns the prompt with the messages that wait at the start after it.
func (t *talker) brief(ctx context.Context) string {
	parts := []string{t.prompt}

	for _, message := range t.talk.Due(ctx, t.session) {
		t.handled[message.ID] = true
		t.briefed = append(t.briefed, message.ID)
		parts = append(parts, message.Text)
	}

	return strings.Join(parts, "\n\n")
}

// attach gives the command of a live run a pipe that open makes as its standard input. It returns why it cannot, or "".
// The StdinPipe of the command does not fit: an enforcer starts another command with this input, and nothing would then close the end of the child.
func (t *talker) attach(cmd *exec.Cmd, open func() (*os.File, *os.File, error)) string {
	if t == nil || t.input == nil {
		return ""
	}

	child, in, err := open()
	if err != nil {
		return fmt.Sprintf("cannot open the input of the agent, so the run does not start: %v", err)
	}

	t.child, t.in, cmd.Stdin = child, in, child

	return ""
}

// begin starts to talk to a run that started. The child holds its own copy of the pipe end, so the end of this process closes here.
func (t *talker) begin(ctx context.Context, started bool) {
	if t == nil {
		return
	}

	// A run that is not live has no pipe, and its nil file gives an error that needs nothing.
	_ = t.child.Close()
	ctx, t.stop = context.WithCancel(ctx)

	if !started {
		t.stop()
		close(t.done)

		return
	}

	for _, id := range t.briefed {
		t.talk.Told(id)
	}

	go t.run(ctx)
}

// end stops the talk after the run ended, and waits until nothing uses the functions of Talk. The close of the pipe ends a write that the run never read.
func (t *talker) end() {
	if t == nil {
		return
	}

	t.stop()
	t.hangUp()
	<-t.done
}

// hangUp closes the standard input of a live run, which ends the run after its turn.
func (t *talker) hangUp() {
	// A second close, or a run with no pipe, gives an error that needs nothing.
	_ = t.in.Close()
}

// run writes the prompt of a live run, then looks for messages until the first result line. It looks once more there, so a message that arrived during
// the last turn gets a turn of its own, and closes the input: the CLI waits for more input until then.
func (t *talker) run(ctx context.Context) {
	defer close(t.done)
	defer t.hangUp()

	if t.input != nil && !t.write("", t.prompt) {
		return
	}

	tick := time.NewTicker(t.talk.Every)
	defer tick.Stop()

	for t.look(ctx) && t.wait(ctx, tick.C) {
	}
}

// wait waits for the next look, and reports false when the run needs no later one: its context ended, or its turn did.
func (t *talker) wait(ctx context.Context, tick <-chan time.Time) bool {
	select {
	case <-ctx.Done():
		return false
	case more := <-t.result:
		if more {
			t.look(ctx)
		}

		return false
	case <-tick:
		return true
	}
}

// look handles each message that waits and is new. It reports false when the run reads its input no more.
func (t *talker) look(ctx context.Context) bool {
	for _, message := range t.talk.Due(ctx, t.session) {
		if !t.take(message.ID) {
			continue
		}

		if t.input == nil {
			t.talk.Held(message.ID, t.reason)
		} else if !t.write(message.ID, message.Text) {
			return false
		}
	}

	return true
}

// take marks a message as handled, and reports whether it is new.
func (t *talker) take(id string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.handled[id] {
		return false
	}

	t.handled[id] = true
	t.late.extra = t.late.extra || t.late.well

	return true
}

// write writes one line to the input of a live run, and reports whether the pipe took it.
func (t *talker) write(id, text string) bool {
	_, err := io.WriteString(t.in, t.input.Line(id, text)+"\n")

	return err == nil
}

// watch returns the writer that reads the output lines of a live run after out got them.
func (t *talker) watch(out io.Writer) io.Writer {
	if t == nil || t.input == nil {
		return out
	}

	return &talkWatch{out: out, talker: t}
}

// talkWatch passes whole output lines to out, then tells the talker which messages the CLI took and when a turn ended.
type talkWatch struct {
	out    io.Writer
	talker *talker
}

func (w *talkWatch) Write(data []byte) (int, error) {
	n, err := w.out.Write(data)

	for line := range strings.SplitSeq(string(data), "\n") {
		w.talker.see(w.talker.adapter.Calls(line))
	}

	return n, err
}

// see handles one output line. A result that reports a cap or an error closes the input with no further message: the message waits for the next step.
func (t *talker) see(seen Seen) {
	for _, id := range seen.Told {
		t.talk.Told(id)
		t.toldLate(id)
	}

	if !seen.Result {
		return
	}

	if trouble := troubleOf(seen); t.turnEnded(trouble) {
		t.result <- trouble == ""
	}
}

// troubleOf says how a turn ended that did not end well, or "". It holds no text of the CLI, because that text did not pass each redactor.
func troubleOf(seen Seen) string {
	switch {
	case seen.Stop != "":
		return "reached a cap"
	case seen.Failed != "":
		return "ended with an error"
	}

	return ""
}

// toldLate notes a message that the agent got after its work ended well. An id that the CLI made itself is no message.
func (t *talker) toldLate(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.late.well && t.handled[id] {
		t.late.extra, t.late.open = true, true
		t.late.told = append(t.late.told, id)
	}
}

// turnEnded notes the result line of a turn, and reports whether it is the first one of the run.
func (t *talker) turnEnded(trouble string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	if !t.late.ended {
		t.late.ended, t.late.well = true, trouble == ""

		return true
	}

	t.late.open, t.late.trouble = false, cmp.Or(t.late.trouble, trouble)

	return false
}

// settle keeps the good end of a run whose work ended well, when the turn of a later message did not: a message of a person fails no finished step.
// A canceled run stays canceled. The dollars of the turn stay in the result.
func (t *talker) settle(result Result) Result {
	if t == nil {
		return result
	}

	told, trouble := t.lateEnd(result)
	if trouble == "" {
		return result
	}

	for _, id := range told {
		t.talk.Cut(id, trouble)
	}

	result.Outcome, result.ExitCode, result.KeptFirst = OutcomeExited, 0, true

	return result.AddNote("the work of the step ended well, and the turn for a later message " + trouble)
}

// lateEnd returns the messages that the agent got after its work ended well, and how the turn for them ended when it did not end well, or "".
func (t *talker) lateEnd(result Result) ([]string, string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if !t.late.extra || result.Outcome == OutcomeCancelled {
		return nil, ""
	}

	trouble := cmp.Or(t.late.trouble, badEnd(result))
	if trouble == "" && t.late.open {
		trouble = "gave no result"
	}

	return t.late.told, trouble
}

// badEnd says how a run ended that did not exit with code 0, or "".
func badEnd(result Result) string {
	switch {
	case result.Outcome != OutcomeExited:
		return "ended as " + string(result.Outcome)
	case result.ExitCode != 0:
		return fmt.Sprintf("ended with exit code %d", result.ExitCode)
	}

	return ""
}
