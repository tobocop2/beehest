package flow

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tobocop2/dbos-transact-golang/dbos"
	"github.com/google/uuid"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/workflow"
)

const (
	// talkTopic is the reserved topic of the messages from the people who follow a run. No recv or wait reads it and no workflow file can send on it.
	talkTopic = "beehest.talk"
	// talkQuery lists the messages of one run on one topic. The workflow library has no call that reads a message and leaves it there, so this read is raw.
	// The table is named by the caller, because on Postgres it is in the schema of the workflow library.
	talkQuery = `SELECT message, created_at_epoch_ms FROM %s WHERE destination_uuid = $1 AND topic = $2`
	// talkText is what the agent reads: who speaks, then the words. The words never start the text, so a word such as /clear is no command of the CLI.
	talkText = "A person who follows this run (%s) says:\n\n%s"
)

// errNoTalk is returned for a message with no text.
var errNoTalk = errors.New("the message is empty. Give the text of the message")

// errNoOwnAgent is returned for a message to a run that only starts other runs.
var errNoOwnAgent = errors.New("the text was not sent")

// TalkMessage is what a person says to the agent of an open run. A second message with the same Key to the same run stores nothing. An empty Key gets a fresh one.
type TalkMessage struct {
	Key    string
	Sender string
	Text   string
}

// TalkRun is an open run that takes messages, and its item.
type TalkRun struct {
	ID   string
	Item string
}

// TalkNote is the message that an entry of the agent stream is about: who sent it and when, the agent call that the entry comes from, and the session of the agent.
// Reason is why the agent did not get it.
type TalkNote struct {
	ID      string    `json:"id"`
	Sender  string    `json:"sender"`
	Sent    time.Time `json:"sent"`
	Call    string    `json:"call,omitempty"`
	Session string    `json:"session,omitempty"`
	Reason  string    `json:"reason,omitempty"`
}

// storedTalk is one message as the store holds it. Sent is the time that the store took it, in milliseconds.
// Order is an id that rises with the time of the send, so it orders the messages of one millisecond, whatever their keys are.
type storedTalk struct {
	ID     string    `json:"id"`
	Order  string    `json:"order"`
	Sender string    `json:"sender"`
	Text   string    `json:"text"`
	Sent   time.Time `json:"-"`
}

// Listening returns the open run that takes the messages for a target, which is a run id or an item id. It returns why no run does when none does.
func (c *Client) Listening(target string) (TalkRun, error) {
	row, err := c.runRow(target)
	if err != nil {
		last, err := openRunOf(c.store(), c.version, target)

		return TalkRun{ID: last.Status.ID, Item: target}, err
	}

	item, found := itemOfRun(target)
	if !found {
		item = target
	}

	if (run{Status: row}).terminal() {
		return TalkRun{}, &noOpenRunError{item: item}
	}

	_, err = notStranded(run{Status: row}, c.version)

	return TalkRun{ID: target, Item: item}, err
}

// Say stores a message for the agent of the open run of a target, which is a run id or an item id, and returns the id of the message.
// The message passes the redactor. It is no answer: a run that waits for one goes on waiting.
func (c *Client) Say(target string, msg TalkMessage) (string, error) {
	if err := checkTalk(msg); err != nil {
		return "", err
	}

	open, err := c.Listening(target)
	if err != nil {
		return "", err
	}

	if err := c.checkOwnAgent(open.ID); err != nil {
		return "", err
	}

	order := uuid.Must(uuid.NewV7()).String()
	id := cmp.Or(msg.Key, order)
	stored := storedTalk{ID: id, Order: order, Sender: msg.Sender, Text: c.redact(msg.Text)}

	return id, failed("store the message", dbos.Send(c.flow, open.ID, stored, talkTopic, dbos.WithIdempotencyKey(talkTopic+"."+id), dbos.WithPortableSend()))
}

// checkOwnAgent refuses a run whose agents all work in the runs that it started, such as a round, and names the open ones: no agent of the run itself would read the message.
func (c *Client) checkOwnAgent(id string) error {
	phases, err := phasesOf(c.store(), id)
	if err != nil || len(phases) > 0 {
		return err
	}

	children, err := openBelow(c.store(), id)
	if err != nil || len(children) == 0 {
		return err
	}

	return fmt.Errorf("%w: run %s has started no agent step of its own. Its agents work in the runs that it started. Send the text to one of these open runs: %s", errNoOwnAgent, id, strings.Join(children, ", "))
}

// openBelow lists the ids of the open runs that a run started. For the run of a round it lists the open runs that any pass of the round started, because a pass waits for them too.
func openBelow(c storeView, id string) ([]string, error) {
	rows, err := itemRuns(c, dbos.WithFilterStatus(dbos.WorkflowStatusPending, dbos.WorkflowStatusEnqueued))

	var ids []string

	for _, row := range rows {
		if row.ParentWorkflowID == id || row.ParentWorkflowID != "" && sameRound(row.ParentWorkflowID, id) {
			ids = append(ids, row.ID)
		}
	}

	slices.Sort(ids)

	return ids, err
}

// sameRound reports whether two runs belong to the round of one key: the run of the round item, or a pass of it.
func sameRound(one, other string) bool {
	key := roundKeyOf(one)

	return key != "" && key == roundKeyOf(other)
}

// roundKeyOf returns the round key of the run of a round item or of a pass. It is empty for any other run.
func roundKeyOf(id string) string {
	if round, pass, isPass := passOfRun(id); isPass {
		return strings.TrimSuffix(strings.TrimPrefix(id, passPrefix), attemptMarker+strconv.Itoa(round)+passMarker+strconv.Itoa(pass))
	}

	item, _ := itemOfRun(id)
	key, _ := model.RoundKey(item)

	return key
}

// checkTalk refuses a message with no text, with a text over the cap of a message, or with a key that is no key.
func checkTalk(msg TalkMessage) error {
	if strings.TrimSpace(msg.Text) == "" {
		return errNoTalk
	}

	if len(msg.Text) > workflow.MaxMessageBytes {
		return fmt.Errorf("the message is %d bytes, and the cap is %d. Send less text, or send the name of a file", len(msg.Text), workflow.MaxMessageBytes)
	}

	if msg.Key == "" {
		return nil
	}

	return workflow.MessageName("key", msg.Key)
}

// inboxTable is the table of the messages to the runs. On Postgres it is in the schema of the workflow library.
func inboxTable(database config.Database) string {
	if database.Postgres() {
		return dbosSchema + ".notifications"
	}

	return "notifications"
}

// talk returns every message to the agent of a run, the oldest first, and leaves them in the store.
func (p *placeStore) talk(ctx context.Context, runID string) ([]storedTalk, error) {
	db, err := p.handle(ctx)
	if err != nil {
		return nil, failed("open the store to read the messages", err)
	}

	rows, err := db.QueryContext(ctx, fmt.Sprintf(talkQuery, inboxTable(p.database)), runID, talkTopic)
	if err != nil {
		return nil, failed("read the messages", err)
	}

	defer rows.Close()

	return scanTalk(rows)
}

// scanTalk reads the messages of rows, the oldest first.
func scanTalk(rows *sql.Rows) ([]storedTalk, error) {
	var all []storedTalk

	for rows.Next() {
		one, err := scanMessage(rows)
		if err != nil {
			return nil, failed("read a message", err)
		}

		all = append(all, one)
	}

	slices.SortFunc(all, func(a, b storedTalk) int { return cmp.Or(a.Sent.Compare(b.Sent), cmp.Compare(a.Order, b.Order)) })

	return all, failed("read the messages", rows.Err())
}

// scanMessage reads the message of one row: the text that the store holds, and the time that it took it.
func scanMessage(rows *sql.Rows) (storedTalk, error) {
	var (
		raw  []byte
		sent int64
		one  storedTalk
	)

	err := rows.Scan(&raw, &sent)
	if err == nil {
		err = json.Unmarshal(raw, &one)
	}

	one.Sent = time.UnixMilli(sent).UTC()

	return one, err
}

// note is the message as an entry of the agent stream names it.
func (t storedTalk) note() TalkNote {
	return TalkNote{ID: t.ID, Sender: t.Sender, Sent: t.Sent}
}

// listener gives the messages of the followers of a run to one start of an agent, and writes in the stream of the phase what became of each one.
type listener struct {
	in     PhaseInput
	stored func(ctx context.Context) ([]storedTalk, error)
	// earlier returns the entries about messages in the streams of the run.
	earlier func() ([]AgentEntry, error)
	write   func(kind EntryKind, text string, note TalkNote)
	warn    func(error)

	mu      sync.Mutex
	session string
	// byUUID holds the messages that the runner got, by the id that the agent CLI sees.
	byUUID map[string]storedTalk
	// told holds the ids of the messages that the agent has. It is nil until the first message.
	told map[string]bool
	// early holds the messages that the agent got before it named its session.
	early  []storedTalk
	warned bool
}

// listen returns the listener of the agent start of a phase, which writes to the stream of that start.
func (e *Engine) listen(ctx context.Context, in PhaseInput, stream *streamer) *listener {
	return &listener{
		in:     in,
		stored: func(ctx context.Context) ([]storedTalk, error) { return e.places.talk(ctx, in.Run) },
		earlier: func() ([]AgentEntry, error) {
			return talkEntries(viewOf(dbos.WithoutCancel(e.ctx), e.dir), in.Run)
		},
		write: stream.note,
		warn: func(err error) {
			e.logger.WarnContext(ctx, "cannot read the messages for the agent; the agent goes on without them", "item", in.Item, "step", in.Call, "error", err)
		},
		byUUID: map[string]storedTalk{},
	}
}

// talkEntries returns the entries about messages in the agent streams of a run.
func talkEntries(c storeView, runID string) ([]AgentEntry, error) {
	var about, entries []AgentEntry

	phases, err := phasesOf(c, runID)

	for i := 0; err == nil && i < len(phases); i++ {
		entries, err = readSnapshot(c, phases[i])
		about = append(about, slices.DeleteFunc(entries, func(entry AgentEntry) bool { return entry.Message == nil })...)
	}

	return about, err
}

// talk is what the runner needs to give the messages to the agent. every is the time between two looks.
func (l *listener) talk(every time.Duration) *agent.Talk {
	return &agent.Talk{Due: l.due, Told: l.got, Held: l.because(EntryHeld), Cut: l.because(EntryCut), Every: every}
}

// due returns the messages that the agent does not have, the oldest first. A failed read is logged once and returns none, because a message whose earlier
// delivery cannot be read could arrive twice.
func (l *listener) due(ctx context.Context, session string) []agent.Message {
	stored, err := l.stored(ctx)

	l.mu.Lock()
	defer l.mu.Unlock()

	if err == nil && len(stored) > 0 && l.told == nil {
		err = l.recall(session)
	}

	if err != nil {
		l.warnOnce(ctx, err)

		return nil
	}

	return l.missing(stored)
}

// missing returns the stored messages that the agent does not have. The id of each one comes from the run and the message, so a second delivery to a session has the same id.
// The caller holds the lock.
func (l *listener) missing(stored []storedTalk) []agent.Message {
	var due []agent.Message

	for _, one := range stored {
		if l.told[one.ID] {
			continue
		}

		id := uuid.NewSHA1(uuid.NameSpaceOID, []byte(l.in.Run+"\n"+one.ID)).String()
		l.byUUID[id] = one
		due = append(due, agent.Message{ID: id, Text: fmt.Sprintf(talkText, one.Sender, one.Text)})
	}

	return due
}

// recall reads which messages the agent has. An agent call takes each message of the run once. The start of a lost call also takes a message
// that the call gave to another session, because the session that it resumes, or starts, does not hold it. The caller holds the lock.
func (l *listener) recall(session string) error {
	entries, err := l.earlier()
	if err != nil {
		return err
	}

	l.told = map[string]bool{}

	for _, entry := range entries {
		if note := entry.Message; entry.Kind == EntryTold && (note.Call != l.in.Call || session != "" && note.Session == session) {
			l.told[note.ID] = true
		}
	}

	return nil
}

// warnOnce logs the first failed read of a start. A read that the end of the agent cut is no failure. The caller holds the lock.
func (l *listener) warnOnce(ctx context.Context, err error) {
	if !l.warned && ctx.Err() == nil {
		l.warned = true
		l.warn(err)
	}
}

// got writes that the agent has the message with this id. An id that is no message of the run, or a second report, writes nothing.
// The entry names the session, so a message that comes before the agent named it waits for the name.
func (l *listener) got(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	one, found := l.byUUID[id]
	if !found || l.told[one.ID] {
		return
	}

	l.told[one.ID] = true
	l.early = append(l.early, one)

	if l.session != "" {
		l.flush()
	}
}

// named takes the session of the agent.
func (l *listener) named(session string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.session = session
	l.flush()
}

// finish writes what waits for the name of a session that never came. The agent has ended.
func (l *listener) finish() {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.flush()
}

// flush writes the entries of the messages that the agent got. The caller holds the lock.
func (l *listener) flush() {
	for _, one := range l.early {
		note := one.note()
		note.Call, note.Session = l.in.Call, l.session
		l.write(EntryTold, one.Text, note)
	}

	l.early = nil
}

// because returns a function that writes an entry of the kind about the message with an id, and why.
func (l *listener) because(kind EntryKind) func(id, reason string) {
	return func(id, reason string) {
		l.mu.Lock()
		defer l.mu.Unlock()

		one := l.byUUID[id]
		note := one.note()
		note.Call, note.Reason = l.in.Call, reason
		l.write(kind, one.Text, note)
	}
}

// unread gives emit one entry for each message of an ended run that no agent got. told holds the ids of the messages that an agent got.
func (c *Client) unread(ctx context.Context, runID string, told map[string]bool, emit func(FollowedEntry)) error {
	stored, err := c.places.talk(ctx, runID)

	for _, one := range stored {
		if !told[one.ID] {
			note := one.note()
			emit(FollowedEntry{AgentEntry: AgentEntry{Kind: EntryUnread, Text: one.Text, Message: &note}})
		}
	}

	return err
}
