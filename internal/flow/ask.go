package flow

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/schema"
	"github.com/tobocop2/beehest/internal/workflow"
)

const (
	// askKey is the event in which an open wait shows who it asks. A wait that names no one and sets no choices sets nothing.
	askKey = "ask"
	// deadlineStep records the moment a wait with a timeout ends, so each receive of the wait reads the time that is left.
	deadlineStep = "wait:deadline"
	// waitIDStep records the id of a wait with people, so a replay and the voices it counts name the same wait.
	waitIDStep = "wait:id"
	// remindStepPrefix starts the name of the step of each reminder: wait:remind-1, wait:remind-2 and so on.
	remindStepPrefix = "wait:remind-"
	// dueStep records, each time a receive of a wait with reminders ends with no voice, which reminders are owed and whether the deadline passed.
	// A replay reads the record, so it takes the same steps the first run took.
	dueStep = "wait:due"
)

// errRefusedAnswer is returned when an answer does not fit the open wait.
var errRefusedAnswer = errors.New("the wait refuses this answer")

// Asked is what an open wait asks of people. It is shown by status and read by beehest answer.
// From names the people who answer, and Quorum is how many of them must. Choices is the closed set of texts an answer may be, and Codes holds the short code of each, in the same order.
// Schema is the JSON Schema that an answer must fit, as its text.
// Heard lists the people who answered so far, in the order of their first answer.
type Asked struct {
	Wait     string   `json:"wait,omitempty"`
	Question string   `json:"question,omitempty"`
	From     []string `json:"from,omitempty"`
	Quorum   int      `json:"quorum,omitempty"`
	Choices  []string `json:"choices,omitempty"`
	Codes    []string `json:"codes,omitempty"`
	// Schema is left out of the event of a wait that sets none.
	Schema json.RawMessage `json:"schema,omitempty"`
	Heard  []string        `json:"heard,omitempty"`
	// Reminders is how many reminders the wait declares, and Reminded how many it sent. NextRemind is the moment of the next one, and is zero once all are sent.
	Reminders  int       `json:"reminders,omitempty"`
	Reminded   int       `json:"reminded,omitempty"`
	NextRemind time.Time `json:"next_remind,omitzero"`
	// Via is the number of the pull request or issue whose comments answer the wait, and zero for a wait that takes answers from the inbox.
	// End is the moment the wait ends, and zero for a wait with no timeout. Only a wait with Via sets it: status reads the end of the other waits from their receive.
	Via int       `json:"via,omitempty"`
	End time.Time `json:"end,omitzero"`
}

// voice is the value of one answer on the inbox. Wait is empty for an answer to a plain wait, and From is empty when the wait names no people.
type voice struct {
	Wait string `json:"wait,omitempty"`
	From string `json:"from"`
	Text string `json:"text"`
}

// waitPlan is the reading of the arguments of one wait.
type waitPlan struct {
	question string
	id       string
	label    string
	holds    string
	deadline time.Duration
	remind   []float64
	asked    Asked
	// via is the number of the item whose comments answer the wait, or zero when the call sets none.
	via int
}

// addressed is true when the wait names people or sets choices or a schema. Such a wait receives voices; any other wait receives plain text.
func (p waitPlan) addressed() bool { return p.asked.restricts() }

// restricts is true when the wait names people, or sets choices or a schema.
func (a Asked) restricts() bool { return len(a.From) > 0 || len(a.Choices) > 0 || len(a.Schema) > 0 }

// accepts reports whether a voice fits the wait: a named person, a text in the choices when the wait sets them, and a text that fits the schema when it sets one.
func (a Asked) accepts(v voice) bool {
	return a.refuses(v.From, v.Text) == nil
}

// refuses returns the reason that an answer of a person does not fit the wait, or nil.
func (a Asked) refuses(from, text string) error {
	switch {
	case len(a.From) == 0 && from != "":
		return fmt.Errorf("%w: this wait names no people, so leave out --as", errRefusedAnswer)
	case len(a.From) > 0 && from == "":
		return fmt.Errorf("%w: name yourself with --as: %s", errRefusedAnswer, strings.Join(a.From, ", "))
	case len(a.From) > 0 && !slices.Contains(a.From, from):
		return fmt.Errorf("%w: %q is not one of the people this wait asks: %s", errRefusedAnswer, from, strings.Join(a.From, ", "))
	case len(a.Choices) > 0 && !slices.Contains(a.Choices, text):
		return fmt.Errorf("%w: %q is not one of the choices. %s", errRefusedAnswer, text, a.howToAnswer())
	}

	return a.refusesText(text)
}

// refusesText returns the reason that the text of an answer does not fit the schema of the wait, or nil. The text fits when it fits as one JSON document,
// or as the JSON string of the text, so 500 fits an integer and a string. A text that is JSON gives the reason of its first reading.
func (a Asked) refusesText(text string) error {
	if len(a.Schema) == 0 {
		return nil
	}

	compiled, err := schema.Compile(a.Schema)
	if err != nil {
		return fmt.Errorf("%w: the schema of the wait is not valid: %w", errRefusedAnswer, err)
	}

	if misfit := misfitOf(compiled, text); misfit != nil {
		return fmt.Errorf("%w: %q does not fit the schema of the wait: %w", errRefusedAnswer, text, misfit)
	}

	return nil
}

// misfitOf reads the text as one JSON document and as the JSON string of the text. It returns nil when either fits, else the misfit of the reading that the text suits:
// the document reading for a text that is JSON, the string reading for any other text.
func misfitOf(compiled *schema.Schema, text string) error {
	asDocument := compiled.Check([]byte(text))
	asString := compiled.CheckText(text)

	if asDocument == nil || asString == nil {
		return nil
	}

	if json.Valid([]byte(text)) {
		return asDocument
	}

	return asString
}

// tally holds the counted answers of a wait with people. A second answer of one person replaces the first and counts once.
// verified holds the proof of each answer that the engine read from the forge. It stays empty for an answer from the inbox.
type tally struct {
	answers  map[string]string
	verified map[string]forgeProof
	last     string
}

// newTally is a tally that has counted nothing.
func newTally() *tally {
	return &tally{answers: map[string]string{}, verified: map[string]forgeProof{}}
}

// take counts one voice. A wait that names no people counts the first voice as the whole quorum.
func (t *tally) take(a *Asked, v voice) {
	t.last = v.Text

	if v.From == "" {
		return
	}

	if _, again := t.answers[v.From]; !again {
		a.Heard = append(a.Heard, v.From)
	}

	t.answers[v.From] = v.Text
}

// enough is true once the answers reach the quorum.
func (t *tally) enough(a Asked) bool {
	if len(a.From) == 0 {
		return t.last != ""
	}

	return len(t.answers) >= a.Quorum
}

// waitVoices asks the people a wait names and counts their answers until the quorum is reached or the deadline passes.
// Each answer is one recorded receive, and each receive that follows reads the deadline from one recorded step, so a replay counts the same answers.
func (s *script) waitVoices(plan waitPlan) (heard, error) {
	item := s.in.Item
	asked, count := plan.asked, newTally()
	asked.Question, asked.Wait, asked.Codes = s.e.redact(plan.question), plan.id, choiceCodes(plan.question, asked.Choices)

	if err := s.openWait(plan, asked); err != nil {
		return heard{}, err
	}

	timedOut, err := s.within(plan.deadline, plan.remind, &asked, count)
	if err == nil {
		err = dbos.SetEvent(s.ctx, askKey, Asked{})
	}

	if err != nil {
		return heard{}, fmt.Errorf("item %s waits for people: %w. Answer with beehest answer %s <text>", item, err, item)
	}

	return count.outcome(timedOut), nil
}

// openWait opens a wait that asks people. The ask event is the only event of the wait. It holds the question, the people and the id of the wait, so beehest answer decides from one read,
// and the wait opens and ends with one write each. The question event stays unset: a plain wait owns it.
// The status hold comes after the ask event: status shows the question and the choices, and the wait takes an answer, as soon as an owner reads the hold.
func (s *script) openWait(plan waitPlan, asked Asked) error {
	if err := show(s.ctx, s.in.Item, askKey, asked, "who it asks"); err != nil {
		return err
	}

	if err := s.holdWhileOpen(plan); err != nil {
		return err
	}

	s.e.announce(s.ctx, s.in.Project, s.in.Item, plan.question)

	return nil
}

// within records the end of the deadline and counts voices until the quorum or that end. A wait with reminders sends each one when it falls due.
func (s *script) within(deadline time.Duration, shares []float64, asked *Asked, count *tally) (bool, error) {
	end, err := s.endOf(deadline)
	if err != nil {
		return false, err
	}

	if len(shares) == 0 {
		return s.collect(end, asked, count)
	}

	plan := remindersOf(end, deadline, shares)
	asked.Reminders, asked.NextRemind = len(plan.dues), plan.next(0)

	if err := show(s.ctx, s.in.Item, askKey, *asked, "who it asks"); err != nil {
		return false, err
	}

	return s.collectReminding(plan, asked, count)
}

// schedule is the moments at which the reminders of a wait fall due, in order, and the moment the wait ends.
type schedule struct {
	dues []time.Time
	end  time.Time
}

// remindersOf places each share of the window, which starts deadline before end, on the clock.
func remindersOf(end time.Time, deadline time.Duration, shares []float64) schedule {
	start, dues := end.Add(-deadline), make([]time.Time, len(shares))

	for i, share := range shares {
		dues[i] = start.Add(time.Duration(float64(deadline) * share))
	}

	return schedule{dues: dues, end: end}
}

// next is the moment of the reminder after the sent ones, or the zero time when all are sent.
func (s schedule) next(sent int) time.Time {
	if sent >= len(s.dues) {
		return time.Time{}
	}

	return s.dues[sent]
}

// due is what one look at the clock found: how many reminders have fallen due since the start, and whether the deadline has passed.
type due struct {
	Owed  int  `json:"owed"`
	Ended bool `json:"ended"`
}

// collectReminding counts voices like collect, and each time a receive ends with no voice it sends the reminders that are owed.
// A receive lasts until the next reminder, the deadline or one wait window, whichever comes first, so the clock is read often enough.
func (s *script) collectReminding(plan schedule, asked *Asked, count *tally) (bool, error) {
	for !count.enough(*asked) {
		v, timedOut, err := s.hear(s.e.deps.Clock.reading().Add(s.e.reminderWindow(plan, asked.Reminded)))

		switch {
		case err != nil:
			return false, err
		case timedOut:
			if ended, sendErr := s.e.remindDue(s.ctx, s.in.Item, plan, asked); sendErr != nil || ended {
				return ended, sendErr
			}
		case v.Wait == asked.Wait && asked.accepts(v):
			count.take(asked, v)

			if shown := show(s.ctx, s.in.Item, askKey, *asked, "who it asks"); shown != nil {
				return false, shown
			}
		}
	}

	return false, nil
}

// reminderWindow is the time of one receive: until the next reminder, the deadline or one wait window, whichever comes first.
func (e *Engine) reminderWindow(plan schedule, sent int) time.Duration {
	now := e.deps.Clock.reading()

	window := min(plan.end.Sub(now), e.waitWindow())
	if next := plan.next(sent); !next.IsZero() {
		window = min(window, next.Sub(now))
	}

	return max(window, time.Millisecond)
}

// owedAt counts the reminders that have fallen due at a moment.
func (s schedule) owedAt(now time.Time) int {
	owed := 0

	for _, at := range s.dues {
		if !at.After(now) {
			owed++
		}
	}

	return owed
}

// remindDue reads the clock once, in a recorded step, and sends every reminder that is owed and not sent, in order. It reports whether the deadline passed.
// The reading is recorded, so a replay sends the same reminders and a restart never sends one twice.
func (e *Engine) remindDue(ctx dbos.Context, item string, plan schedule, asked *Asked) (bool, error) {
	look, err := runStep(e, ctx, dueStep, func(context.Context) (due, error) {
		now := e.deps.Clock.reading()

		return due{Owed: plan.owedAt(now), Ended: !now.Before(plan.end)}, nil
	})
	if err != nil {
		return false, err
	}

	for number := asked.Reminded + 1; number <= look.Owed; number++ {
		if err := e.remind(ctx, item, plan, asked, number); err != nil {
			return false, err
		}
	}

	return look.Ended, nil
}

// remind sends one reminder to the people of the wait. The notice is the ask event that beehest status and beehest answer read: it moves the count of sent
// reminders and the moment of the next one. The log line is written inside the recorded step, so a replay does not write it again.
func (e *Engine) remind(ctx dbos.Context, item string, plan schedule, asked *Asked, number int) error {
	_, err := runStep(e, ctx, remindStepPrefix+strconv.Itoa(number), func(c context.Context) (struct{}, error) {
		e.logger.InfoContext(c, fmt.Sprintf("reminder %d of %d to %s", number, len(plan.dues), strings.Join(asked.From, ", ")), "item", item)

		return struct{}{}, nil
	})
	if err != nil {
		return err
	}

	asked.Reminded, asked.NextRemind = number, plan.next(number)

	return show(ctx, item, askKey, *asked, "who it asks")
}

// heard is what a wait got: the answer that completed it, the answers by name, the proof of each answer that the forge gave, and whether the deadline passed first.
type heard struct {
	answer   string
	answers  map[string]string
	verified map[string]forgeProof
	timedOut bool
}

// outcome is what the tally holds. A wait that timed out has no answer, and keeps the answers that came.
func (t *tally) outcome(timedOut bool) heard {
	if timedOut {
		return heard{answers: t.answers, verified: t.verified, timedOut: true}
	}

	return heard{answer: t.last, answers: t.answers, verified: t.verified}
}

// listen waits for the owner. A wait that names people or choices counts their answers; any other wait takes the first plain answer.
func (s *script) listen(plan waitPlan) (heard, error) {
	if plan.addressed() {
		id, err := s.waitID()
		if err != nil {
			return heard{}, err
		}

		plan.id = id

		return s.waitVoices(plan)
	}

	answer, timedOut, err := s.waitOwnerUntil(plan.question, plan.deadline)

	return heard{answer: answer, timedOut: timedOut}, err
}

// waitID records the id of a wait with people, so a replay and the voices it counts name the same wait.
func (s *script) waitID() (string, error) {
	return runStep(s.e, s.ctx, waitIDStep, func(context.Context) (string, error) {
		return strconv.FormatInt(time.Now().UnixNano(), 36), nil
	})
}

// collect counts voices until the quorum is reached or the deadline passes, and reports whether the deadline passed.
// A voice that the wait refuses is dropped. Each counted voice updates who the wait shows as heard.
func (s *script) collect(end time.Time, asked *Asked, count *tally) (bool, error) {
	var shown error

	for shown == nil && !count.enough(*asked) {
		v, got, late, err := s.nextVoice(end)

		switch {
		case err != nil:
			return false, err
		case late:
			return true, nil
		case got && v.Wait == asked.Wait && asked.accepts(v):
			count.take(asked, v)
			shown = show(s.ctx, s.in.Item, askKey, *asked, "who it asks")
		}
	}

	return false, shown
}

// nextVoice receives one voice. late is true when the deadline passed with no voice. A window of a wait with no deadline that ends with no voice
// gives got false, and the caller receives again.
func (s *script) nextVoice(end time.Time) (v voice, got, late bool, err error) {
	v, timedOut, err := s.hear(end)
	if timedOut {
		return voice{}, false, !end.IsZero(), nil
	}

	return v, err == nil, false, err
}

// endOf records the moment that a deadline from now ends. It is the zero time for a wait with no deadline.
func (s *script) endOf(deadline time.Duration) (time.Time, error) {
	if deadline <= 0 {
		return time.Time{}, nil
	}

	millis, err := runStep(s.e, s.ctx, deadlineStep, func(context.Context) (int64, error) {
		return s.reading().Add(deadline).UnixMilli(), nil
	})
	if err != nil {
		return time.Time{}, err
	}

	return time.UnixMilli(millis), nil
}

// hear takes the next answer from the inbox of the run: the oldest one that the run did not take, or one that arrives before end.
// A zero end is one wait window, so a wait with no deadline receives again when the window ends. timedOut is true when end passed with no answer.
func (s *script) hear(end time.Time) (v voice, timedOut bool, err error) {
	if end.IsZero() {
		end = s.e.deps.Clock.reading().Add(s.e.waitWindow())
	}

	got, timedOut, err := s.take([]string{answerTopic}, end)
	if err != nil || timedOut {
		return voice{}, timedOut, err
	}

	if err = json.Unmarshal(got.Value, &v); err != nil {
		return voice{}, false, fmt.Errorf("item %s got an answer from %s that holds no text: %w", s.in.Item, got.Sender, err)
	}

	return v, false, nil
}

// waitWindow is the time of one receive of a wait with no deadline.
func (e *Engine) waitWindow() time.Duration {
	return cmp.Or(e.deps.Clock.OwnerWait, receiveWindow)
}

// withZeros adds the fields of a result that a record from before a change does not hold, each as its zero value.
func withZeros(outputs, zeros map[string]any) map[string]any {
	if len(zeros) == 0 {
		return outputs
	}

	out := make(map[string]any, len(outputs)+len(zeros))

	for name, zero := range zeros {
		out[name] = zero
	}

	for name, value := range outputs {
		out[name] = value
	}

	return out
}

// waitZeros are the fields that the result of a wait gained after the first records: no one answered by name, and the forge proved no answer.
func waitZeros() map[string]any {
	return map[string]any{"answers": map[string]string{}, "verified": map[string]forgeProof{}}
}

// Reply is an answer to the open wait of a run: the text, the person who gives it, and the key that makes a repeat of it count once. An empty Key gets a fresh one.
type Reply struct {
	From string
	Text string
	Key  string
	// Note is a text for the agent that goes with the answer. The wait does not receive it. The text after the code of a choice is a Note too.
	Note string
}

// check refuses an answer with no text, and a key that the rules of a message refuse.
func (r Reply) check() error {
	if r.Text == "" {
		return fmt.Errorf("%w: write the answer after the item", errEmptyAnswer)
	}

	if r.Key == "" {
		return nil
	}

	return workflow.MessageName("key", r.Key)
}

// Reply sends an answer to the open run of an item. A wait that names people accepts only them, and a wait with choices only those texts.
// The name is not proved: beehest has no key store, and anyone who can run beehest answer on the run can give any name that the wait asks.
// A wait with via takes no Reply: its answers are comments on the forge, and Reply refuses it.
// A second Reply with the same key inserts nothing.
func (c *Client) Reply(item string, reply Reply) error {
	_, err := c.Answer(item, reply)

	return err
}

// Answer is Reply that also returns the choice that it sent, or an empty text when the wait sets no choices.
func (c *Client) Answer(item string, reply Reply) (string, error) {
	if err := reply.check(); err != nil {
		return "", err
	}

	last, err := reachOf(c.store(), c.version, item)
	if err != nil {
		return "", err
	}

	info, err := c.requireQuestion(item, last)
	if err != nil {
		return "", err
	}

	return c.deliver(info, reply)
}

// AnswerWithin is Answer that also ends when ctx ends. The client stays open, so a caller that gives up on one run can go on with the next.
func (c *Client) AnswerWithin(ctx context.Context, item string, reply Reply) (string, error) {
	limited, cancel := dbos.WithCancelCause(c.flow.(dbos.Context)) //nolint:errcheck,forcetypeassert // NewClient of the library returns its context
	defer cancel(nil)
	defer context.AfterFunc(ctx, func() { cancel(context.Cause(ctx)) })()

	one := *c
	one.flow = limited

	return one.Answer(item, reply) //nolint:contextcheck // the copy of the client holds the context
}

// deliver sends an answer to the inbox of the run, after the open wait accepts it. The key of the message is the key of the answer under the reserved topic, so it cannot equal the key of a beehest send: that key may not start with the reserved prefix.
func (c *Client) deliver(info RunInfo, reply Reply) (string, error) {
	text, reason, err := info.Asked.takes(reply)
	if err != nil {
		return "", err
	}

	reply.Key = cmp.Or(reply.Key, NewKey())
	reply.Text, reply.Note = c.redact(text), cmp.Or(reply.Note, reason)

	return info.Asked.picked(reply.Text), c.send(info, reply)
}

// answerRepeat is the command that repeats an answer and its note.
const answerRepeat = "beehest answer"

// send stores the note of an answer and then sends the answer.
func (c *Client) send(info RunInfo, reply Reply) error {
	if err := c.sayNote(info.ID, reply); err != nil {
		var unsure *UnsureSendError
		if errors.As(err, &unsure) {
			return &UnsureSendError{Command: answerRepeat, Key: reply.Key, Cause: unsure.Cause} // the key of the answer also repeats its note
		}

		return err
	}

	return c.put(answerRepeat, reply.Key, func() error {
		return putMessage(c.flow, c.inbox, info.ID, answerTopic+"."+reply.Key, reply.envelope(info.Asked))
	})
}

// picked returns the text when the wait sets choices, or an empty text when it sets none.
func (a *Asked) picked(text string) string {
	if a == nil || len(a.Choices) == 0 {
		return ""
	}

	return text
}

// takes returns the text that the open wait takes from an answer and the reason that the answer gives after a code, or why it refuses the answer.
// A nil wait names no people and sets no choices.
func (a *Asked) takes(reply Reply) (text, reason string, err error) {
	switch {
	case a == nil && reply.From != "":
		return "", "", fmt.Errorf("%w: this wait names no people, so leave out --as", errRefusedAnswer)
	case a == nil:
		return reply.Text, "", nil
	case a.Via != 0:
		return "", "", fmt.Errorf("%w: this wait takes answers as comments on #%d by: %s", errRefusedAnswer, a.Via, strings.Join(a.From, ", "))
	}

	text, reason, err = a.pick(reply.Text)

	switch {
	case err != nil:
		return "", "", err
	case reason != "" && reply.Note != "":
		return "", "", fmt.Errorf("%w: give the reason after the code or with --note, not both", errRefusedAnswer)
	}

	return text, reason, a.refuses(reply.From, text)
}

// chosenBy returns the choice that the text of an answer names by its number, counted from 1 in the order of the choices.
// A text that is a choice stands for itself, also when it reads as a number. Any other text returns unchanged.
func (a Asked) chosenBy(text string) string {
	number, err := strconv.Atoi(text)
	if err != nil || strconv.Itoa(number) != text || number < 1 || number > len(a.Choices) || slices.Contains(a.Choices, text) {
		return text
	}

	return a.Choices[number-1]
}

// sayNote stores the note of an answer for the agent of the run, before the answer is sent, so the step that the answer starts finds it.
// A run that takes no message refuses the note, and the answer is then not sent.
func (c *Client) sayNote(run string, reply Reply) error {
	if reply.Note == "" {
		return nil
	}

	text := fmt.Sprintf("The answer to the question of this run is %q. The note with the answer is:\n%s", reply.Text, reply.Note)
	_, err := c.Say(run, TalkMessage{Key: noteKey(reply.Key), Sender: cmp.Or(reply.From, answerSender), Text: text})

	return err
}

// noteKey is the key of the note of an answer. It is the same for a repeat of the answer, and it fits the length of a key however long the key of the answer is.
func noteKey(answer string) string {
	sum := sha256.Sum256([]byte(answer))

	return "note." + hex.EncodeToString(sum[:16])
}

// envelope is the message that carries the answer on the inbox. It names the wait that the answer is for, when the wait asks people.
func (r Reply) envelope(asked *Asked) envelope {
	value := voice{From: r.From, Text: r.Text}
	if asked != nil {
		value.Wait = asked.Wait
	}

	raw, _ := json.Marshal(value) //nolint:errcheck // three strings always encode

	return envelope{Topic: answerTopic, Sender: cmp.Or(r.From, answerSender), ID: r.Key, Value: json.RawMessage(agent.Redactor()(string(raw)))}
}

// questionText is the question that the ask event holds. A wait that asks people sets that event and no other, and clears it with one write, so it alone shows which kind of wait is open.
func (a *Asked) questionText() string {
	if a == nil {
		return ""
	}

	return a.Question
}

// askedOf reads who an open run asks. It is nil for a run that asks no named people and sets no choices.
func (c *Client) askedOf(id string) (*Asked, error) {
	asked, err := dbos.GetEvent[Asked](c.flow, id, askKey, questionReadLimit)
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return nil, fmt.Errorf("read who %s asks: %w", id, err)
	}

	if !asked.restricts() {
		return nil, nil //nolint:nilnil // nil is the answer for a wait that asks no one by name
	}

	return &asked, nil
}
