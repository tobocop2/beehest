package flow

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/workflow"
)

const (
	// answerTopic is the reserved topic of an answer to a wait. beehest answer sends it, and wait receives it, so no workflow file sends or receives it.
	answerTopic = "beehest.answer"
	// answerSender is the sender of an answer that names no person.
	answerSender = "cli"
	// recvKind and sendKind are the step kinds of the inbox builtins.
	recvKind = "recv"
	sendKind = "send"
	// topicKeyword is the keyword of recv and send that names the topic of a message.
	topicKeyword = "topic"
	// topicsKeyword is the keyword of first_of that lists the topics to wait for.
	topicsKeyword = "topics"
	// targetSuffix ends the name of the step that records the run that a send to an item names, after the name of its send step.
	targetSuffix = ".to"
	// deadlineSuffix ends the name of the step that records the deadline of one recv call or one gather call, after the name of its step.
	deadlineSuffix = ".deadline"
	// shortestReceive is the least time between two looks at the inbox.
	shortestReceive = time.Millisecond
	// sendRetries is how many times a send that meets a store error is tried again. The waits double from one poll up to longestSendWait polls.
	// With the poll of one second they last five minutes in all, so a send outlives a restart of the database, as a take does.
	sendRetries     = 14
	longestSendWait = 30
)

// inboxDefs lists the builtins of the inbox.
func inboxDefs() []builtinDef {
	return []builtinDef{
		{name: recvKind, call: (*script).recv},
		{name: sendKind, call: (*script).send},
	}
}

// envelope is one message on the inbox of a run: its topic, the run or person that sent it, its id, and its value as JSON.
type envelope struct {
	Topic  string          `json:"topic"`
	Sender string          `json:"sender"`
	ID     string          `json:"id"`
	Value  json.RawMessage `json:"value,omitempty"`
}

// recv waits for the next message of a topic on the inbox of the run, up to the timeout. It returns the value, the sender, the id and timed_out.
func (s *script) recv(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	var topic, timeout, label string

	if err := unpack(b, args, kwargs, map[string]any{topicKeyword: &topic, timeoutKeyword: &timeout, nameKeyword: &label}); err != nil {
		return nil, err
	}

	wait, err := recvLimits(topic, timeout)
	if err != nil {
		return nil, err
	}

	got, timedOut, err := s.receive(topic, label, wait)
	if err != nil {
		return nil, err
	}

	return s.durable(recvKind, label, func(context.Context, string) (stepResult, error) {
		return stepResult{Outputs: recvOutputs(got, timedOut)}, nil
	})
}

// recvWindow is the record of the deadline step of one recv call: the time the wait ends and the topic it waits on. Status reads it while the call waits.
type recvWindow struct {
	Until time.Time `json:"until"`
	Topic string    `json:"topic"`
}

// recvLimits checks the topic and the timeout of a recv call.
func recvLimits(topic, timeout string) (time.Duration, error) {
	if err := workflow.MessageName(topicKeyword, topic); err != nil {
		return 0, fmt.Errorf("recv: %w", err)
	}

	wait, err := workflow.Deadline(timeoutKeyword, timeout)
	if err != nil {
		return 0, fmt.Errorf("recv: %w", err)
	}

	return wait, nil
}

// recvOutputs are the fields of the result of recv. A recv that timed out has no value, sender or id.
func recvOutputs(got envelope, timedOut bool) map[string]any {
	var value any
	if len(got.Value) > 0 {
		value = got.Value
	}

	return map[string]any{valueField: value, "sender": got.Sender, "id": got.ID, "timed_out": timedOut}
}

// receive returns the oldest message of the topic that the run did not take. A message of another topic stays on the inbox for a later recv.
// The deadline is a recorded step, so a resumed run waits only the time left.
func (s *script) receive(topic, label string, wait time.Duration) (envelope, bool, error) {
	window, err := runStep(s.e, s.ctx, s.nextName(recvKind, label)+deadlineSuffix, func(context.Context) (recvWindow, error) {
		return recvWindow{Until: s.reading().Add(wait), Topic: topic}, nil
	})

	got, timedOut := envelope{}, false
	if err == nil {
		got, timedOut, err = s.arrive(topic, label, window.Until)
	}

	if timedOut {
		s.reached(window.Until)
	}

	return got, timedOut, err
}

// arrive takes the next message of the topic. A build with Waits asks it for the message of the call and waits for none.
func (s *script) arrive(topic, label string, deadline time.Time) (envelope, bool, error) {
	if s.e.deps.Waits != nil {
		return s.e.deps.Waits.Recv(label)
	}

	return s.take([]string{topic}, deadline)
}

// send puts a message on the inbox of the parent run, of a run that this run spawned, or of the open run of an item of the project, and returns its id.
// The id is the run and the step name. The send is one recorded step, and a repeat of it stores nothing, so a resumed run sends the message once.
func (s *script) send(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	var to, value starlark.Value

	var topic, label string
	if err := unpack(b, args, kwargs, map[string]any{"to": &to, topicKeyword: &topic, valueField: &value, nameKeyword: &label}); err != nil {
		return nil, err
	}

	env, dest, err := s.outgoing(to, topic, value, label)
	if err != nil {
		return nil, fmt.Errorf("send: %w", err)
	}

	outputs, err := s.durableOutputs(sendKind, label, nil, func(ctx context.Context, _ string) (stepResult, error) { return s.e.sendStep(ctx, env, dest) }, s.e.sendOptions()...)
	if err != nil {
		return nil, err
	}

	return result(outputs)
}

// refusedSend is a send that no other try can cure, because of the run that it goes to or comes from.
type refusedSend struct{ reason string }

func (r *refusedSend) Error() string { return r.reason }

// sendOptions let the step of a send try again after each error but a refusal. A cancel of the run ends the wait for the next try.
func (e *Engine) sendOptions() []dbos.StepOption {
	return []dbos.StepOption{
		dbos.WithStepMaxRetries(sendRetries), dbos.WithStepBackoffFactor(backoffFactor),
		dbos.WithStepBaseInterval(e.inboxPoll()), dbos.WithStepMaxInterval(longestSendWait * e.inboxPoll()),
		dbos.WithStepRetryPredicate(func(err error) bool {
			var refused *refusedSend

			return !errors.As(err, &refused)
		}),
	}
}

// sendStep is the recorded step of a send: it refuses a child with no open attempt, stores the message on the inbox of the run, and records the id of the message.
// A crash after the store took the message runs the step again, and the key of the message makes the second one store nothing.
func (e *Engine) sendStep(ctx context.Context, env envelope, dest spawnedRun) (stepResult, error) {
	if err := e.putSent(ctx, env, dest); err != nil {
		return stepResult{}, fmt.Errorf("send: %w", err)
	}

	return stepResult{Outputs: sendOutputs(env.ID)}, nil
}

// putSent stores the message of a send on the inbox of a run that is open.
// A message that is there already is sent, also when its run took it and ended before a restart repeated the step.
func (e *Engine) putSent(ctx context.Context, env envelope, dest spawnedRun) error {
	key, err := e.sendKey(env)
	if err != nil {
		return err
	}

	if sent, err := e.inbox.Has(ctx, dest.Run, key); sent || err != nil {
		return err
	}

	if err := e.checkOpen(env.Topic, dest); err != nil {
		return err
	}

	return putMessage(ctx, e.inbox, dest.Run, key, env)
}

// checkOpen refuses a send to a run that the store does not have, and to a child whose latest attempt ended, since nothing reads the message.
// The end of another run is not checked: a parent waits for this run.
// It runs inside the send step, so a replay gives the answer that the first run recorded.
func (e *Engine) checkOpen(topic string, dest spawnedRun) error {
	byID, err := e.rowsOf([]spawnedRun{dest})
	if err != nil {
		return err
	}

	row, found := byID[dest.Run]

	switch {
	case !found:
		return &refusedSend{reason: fmt.Sprintf("cannot send on topic %s to run %s: the store has no such run", topic, dest.Run)}
	case dest.Item != "" && (run{Status: row}).terminal():
		return &refusedSend{reason: fmt.Sprintf("item %s has no open run: its last attempt %s ended. Send to a child before it ends", dest.Item, dest.Run)}
	}

	return nil
}

// sendOutputs are the fields of the result of send.
func sendOutputs(id string) map[string]any {
	return map[string]any{"id": id}
}

// outgoing checks the arguments of a send call and returns the envelope and the run it goes to. The value passes the redactor.
// The id is the run and the name of the send step that comes next.
func (s *script) outgoing(to starlark.Value, topic string, value starlark.Value, label string) (envelope, spawnedRun, error) {
	if err := workflow.MessageName(topicKeyword, topic); err != nil {
		return envelope{}, spawnedRun{}, err
	}

	raw, err := workflow.MessageValue(value)
	if err != nil {
		return envelope{}, spawnedRun{}, err
	}

	dest, err := s.destination(to, label)
	if err != nil {
		return envelope{}, spawnedRun{}, err
	}

	sender := workflowID(s.ctx)

	return envelope{Topic: topic, Sender: sender, ID: sender + ":" + s.nextName(sendKind, label), Value: json.RawMessage(s.e.redact(string(raw)))}, dest, nil
}

// destination is the run that the to keyword of send names, with no item: the parent of this run, or the open run of an item of the project.
// It is the latest attempt of a run that a spawn call of this run returned, when to is such a run.
func (s *script) destination(to starlark.Value, label string) (spawnedRun, error) {
	text, isText := starlark.AsString(to)
	if !isText {
		return s.childDestination(to)
	}

	if item, found := strings.CutPrefix(text, workflow.ItemTarget); found {
		return s.itemDestination(item, label)
	}

	parent, err := s.parentRun(text)

	return spawnedRun{Run: parent}, err
}

// sendTarget is the record of the step that resolves the item of a send: the run that the message goes to.
type sendTarget struct {
	Run string `json:"run"`
}

// itemDestination is the open run of an item of the project, which the send step records before it sends. A replay reads the record and looks nothing up.
func (s *script) itemDestination(item, label string) (spawnedRun, error) {
	target, err := runStep(s.e, s.ctx, s.nextName(sendKind, label)+targetSuffix, func(context.Context) (sendTarget, error) {
		return s.e.openRunInProject(item, s.in.Project)
	})

	return spawnedRun{Run: target.Run}, err
}

// noOpenRunError is the error of an item that has no open run. first is what the owner does before a new run can start.
type noOpenRunError struct{ item, project, first string }

func (e *noOpenRunError) Error() string {
	return fmt.Sprintf("item %s has no open run. %sRun beehest status to see the runs, or %s to start one", e.item, e.first, runCommand(e.item, e.project))
}

// openRunInProject finds the open run of an item and refuses a run of another project. A dry run has no other item, so it ends clean where the run is absent.
func (e *Engine) openRunInProject(item, project string) (sendTarget, error) {
	open, err := openRunOf(e.store(), e.version, item)

	var none *noOpenRunError
	if project == dryProject && errors.As(err, &none) {
		return sendTarget{}, &absentError{message: err.Error(), step: "send a message to an item"}
	}

	if err != nil {
		return sendTarget{}, err
	}

	if err := sameProject(open, item, project); err != nil {
		return sendTarget{}, err
	}

	return sendTarget{Run: open.Status.ID}, nil
}

// sameProject refuses an open run that is under another project than the sender.
func sameProject(open run, item, project string) error {
	held, err := open.project()
	if err != nil {
		return err
	}

	if held != project {
		return fmt.Errorf("%w: item %s has an open run under project %s, and this run is under project %s. A send reaches only an item of its own project", errProjectConflict, item, held, project)
	}

	return nil
}

// childDestination is the latest attempt of the run that spawn returned, which the to keyword of send names.
func (s *script) childDestination(to starlark.Value) (spawnedRun, error) {
	var ref spawnedRun

	if holder, isStruct := to.(starlark.HasAttrs); isStruct {
		ref = spawnedRun{Item: textAttr(holder, itemName), Run: textAttr(holder, "run")}
	}

	if ref.Run == "" {
		return spawnedRun{}, fmt.Errorf("to is %s. %s", to, workflow.SendTargetHint)
	}

	live, err := s.liveRuns([]spawnedRun{ref})
	if err != nil {
		return spawnedRun{}, err
	}

	return live[0], nil
}

// parentRun is the run id of the parent when the to keyword of send is "parent".
func (s *script) parentRun(text string) (string, error) {
	if text != workflow.ParentTarget {
		return "", fmt.Errorf("to is %q. %s", text, workflow.SendTargetHint)
	}

	if s.in.Parent == "" {
		return "", fmt.Errorf("item %s has no parent run, because a user started it. Send to \"parent\" only from a run that spawn started", s.in.Item)
	}

	return s.in.Parent, nil
}

// Outgoing is a message that beehest send puts on the inbox of the open run of an item. An empty Key gets a fresh one.
type Outgoing struct {
	Topic  string
	Key    string
	Sender string
	Value  json.RawMessage
}

// Send puts a message on the inbox of the open run of an item and returns its id. The id is the key of the message, so a second send with the same key stores nothing.
func (c *Client) Send(item string, msg Outgoing) (string, error) {
	if err := checkOutgoing(msg); err != nil {
		return "", err
	}

	last, err := openRunOf(c.store(), c.version, item)
	if err != nil {
		return "", err
	}

	id := cmp.Or(msg.Key, NewKey())
	env := envelope{Topic: msg.Topic, Sender: msg.Sender, ID: id, Value: json.RawMessage(c.redact(string(msg.Value)))}

	return id, c.put("beehest send", id, func() error { return putMessage(c.flow, c.inbox, last.Status.ID, id, env) })
}

// NewKey returns a fresh key for a message that a person sends.
func NewKey() string { return strings.ToLower(rand.Text()) }

// UnsureSendError is the error of a write that began, so the store can have the message already. A repeat of the command with the key stores the message once.
type UnsureSendError struct {
	// Command is the command that repeats the message, such as beehest send.
	Command string
	Key     string
	Cause   error
}

// Error names the place of the flag: after a text that follows --, a flag is a part of the text.
func (u *UnsureSendError) Error() string {
	return fmt.Sprintf("%s. The database can have the message already. To repeat the command, put --key %s directly after %s, so the message is not stored twice", u.Cause, u.Key, u.Command)
}

func (u *UnsureSendError) Unwrap() error { return u.Cause }

// put runs the write of a message with a key. The inbox opens first and an open stores nothing, so only an error of the write itself is unsure.
func (c *Client) put(command, key string, write func() error) error {
	if err := c.inbox.Ready(c.flow); err != nil {
		return err
	}

	if err := write(); err != nil {
		return &UnsureSendError{Command: command, Key: key, Cause: err}
	}

	return nil
}

// openRunOf returns the open run of an item that a build of this version can finish. beehest send and the to keyword of send share it.
func openRunOf(client storeView, version, item string) (run, error) {
	last, err := reachOf(client, version, item)

	var byRunID *runAsItemError

	switch {
	case errors.As(err, &byRunID):
	case errors.Is(err, errNoRun):
		return run{}, &noOpenRunError{item: item}
	case err == nil && last.terminal():
		return run{}, &noOpenRunError{item: item, project: projectOf(last), first: endFailedFirst(last, item)}
	}

	return last, err
}

// checkOutgoing applies the rules of a message to the topic, the key and the value that beehest send got.
func checkOutgoing(msg Outgoing) error {
	if err := workflow.MessageName(topicKeyword, msg.Topic); err != nil {
		return err
	}

	if msg.Key != "" {
		if err := workflow.MessageName("key", msg.Key); err != nil {
			return err
		}
	}

	_, err := workflow.MessageJSON(msg.Value)

	return err
}
