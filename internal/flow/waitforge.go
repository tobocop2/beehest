package flow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/workflow"
)

const (
	// waitPeoplePatch is the patch under which a wait that names people reads its answers from the forge. A run that passed the wait before the patch keeps the inbox.
	waitPeoplePatch = "wait-people-by-forge"
	// waitMarkStep records the newest comment of the item of a wait and the login that the engine posts as, when the wait opens.
	waitMarkStep = "wait:mark"
	// waitPollStep records one read of the comments of the item of a wait.
	waitPollStep = "wait:poll"
	// commentsFirst is the time before the first read of the comments of a wait. The time doubles after each read, up to commentsCap.
	commentsFirst = time.Minute
	// commentsCap is the longest time between two reads of the comments of a wait.
	commentsCap = 15 * time.Minute
	// commentsGrowth is the factor of the time between two reads of the comments of a wait.
	commentsGrowth = 2
)

// errWaitNoForge is returned when a wait with people runs where no forge can read comments.
var errWaitNoForge = errors.New("a wait with people reads its answers from the forge, and this project has no forge. Set forge in the project file, or leave `to` and `via` out of the call")

// forgeMark is what a wait with people records when it opens: the newest comment of its item, 0 when the item has none, and the login that the engine posts as.
type forgeMark struct {
	Comment int64  `json:"comment"`
	Runner  string `json:"runner"`
}

// forgeVoice is a comment that counts for a wait: the name that `to` lists, the login that the forge gave, the id of the comment and its redacted text.
type forgeVoice struct {
	Name    string `json:"name"`
	Login   string `json:"login"`
	Comment int64  `json:"comment"`
	Text    string `json:"text"`
}

// forgeProof is what the result of a wait records for an answer that the engine read from the forge: the login that wrote it, its comment, and the item that holds it.
type forgeProof struct {
	Login   string `json:"login"`
	Comment int64  `json:"comment"`
	Via     int    `json:"via"`
}

// forgeRead is one recorded read of the comments of a wait: the moment of the read in milliseconds, the comment that counts for each name, and whether the forge gave no answer.
type forgeRead struct {
	At      int64        `json:"at"`
	Counted []forgeVoice `json:"counted"`
	Failed  bool         `json:"failed"`
}

// routeOf says where a wait that names people or a forge item takes its answers from: true is the forge, false is the inbox of the run.
// next is the sentence that starts the item again. patched is false for a run that recorded this point before the patch. That run keeps the inbox, and a file that names a forge item cannot move onto its record.
func routeOf(plan waitPlan, patched bool, next string) (bool, error) {
	if patched {
		if err := workflow.CheckVia(len(plan.asked.From) > 0, plan.via != 0); err != nil {
			return false, fmt.Errorf("wait: %w", err)
		}

		return true, nil
	}

	if plan.via != 0 {
		return false, fmt.Errorf("wait: this run recorded its wait before `via` was a keyword, so it cannot read comments. %s", next)
	}

	return false, nil
}

// hearPeople takes the answer of a wait on a real build. A wait that names no people and no forge item keeps the inbox and records no patch.
func (s *script) hearPeople(plan waitPlan) (heard, error) {
	if len(plan.asked.From) == 0 && plan.via == 0 {
		return s.listen(plan)
	}

	patched, err := dbos.Patch(s.ctx, waitPeoplePatch)
	if err != nil {
		return heard{}, err
	}

	forged, err := routeOf(plan, patched, startOverStep(workflowID(s.ctx), s.in.Item, s.in.Project))

	switch {
	case err != nil:
		return heard{}, err
	case forged:
		return s.waitForge(plan)
	}

	return s.listen(plan)
}

// waitForge asks the people that a wait names, and counts the comments that they write on the item of the wait, until the quorum or the deadline.
// The wait reads no inbox voice. Each read of the forge is a durable sleep and a recorded step, so a replay counts what the first run counted.
func (s *script) waitForge(plan waitPlan) (heard, error) {
	mark, err := s.openMark(&plan)
	if err != nil {
		return heard{}, err
	}

	count := newTally()

	timedOut, err := s.askForge(plan, mark, count)
	if err == nil {
		err = dbos.SetEvent(s.ctx, askKey, Asked{})
	}

	if err != nil {
		return heard{}, fmt.Errorf("item %s waits for people: %w. Answer with a comment on #%d", s.in.Item, err, plan.via)
	}

	return count.outcome(timedOut), nil
}

// openMark records the id of the wait and the mark of its item, and refuses a `to` that lists the login that the engine posts as.
// The mark is read before the ask event shows: a comment written after the mark counts, and one at or below it never does.
func (s *script) openMark(plan *waitPlan) (int64, error) {
	id, err := s.waitID()
	if err != nil {
		return 0, err
	}

	plan.id = id

	mark, err := runStep(s.e, s.ctx, waitMarkStep, func(c context.Context) (forgeMark, error) {
		return s.e.readMark(c, s.in.Project, plan.via)
	}, dbos.WithStepMaxRetries(stepRetries))
	if err != nil {
		return 0, fmt.Errorf("item %s cannot open its wait: %w", s.in.Item, err)
	}

	return mark.Comment, plan.refuseRunner(mark.Runner)
}

// readMark reads the newest comment of the item and the login that the engine posts as. A build with no forge is an error.
func (e *Engine) readMark(ctx context.Context, project string, via int) (forgeMark, error) {
	if e.deps.Forge == nil {
		return forgeMark{}, errWaitNoForge
	}

	rows, err := e.deps.Forge.Comments(ctx, project, via)
	if err != nil {
		return forgeMark{}, fmt.Errorf("read the comments of #%d: %w", via, err)
	}

	runner, err := e.deps.Forge.Login(ctx, project)
	if err != nil {
		return forgeMark{}, fmt.Errorf("read the login that beehest posts as: %w", err)
	}

	return forgeMark{Comment: newestComment(rows), Runner: runner}, nil
}

// newestComment is the highest comment id of the rows, or 0 for none.
func newestComment(rows []model.Comment) int64 {
	var newest int64

	for _, row := range rows {
		newest = max(newest, row.ID)
	}

	return newest
}

// refuseRunner refuses a wait whose `to` lists the login that the engine posts as: a comment of the engine could answer for a person.
func (p waitPlan) refuseRunner(runner string) error {
	if name, listed := listedAs(p.asked.From, runner); listed {
		return fmt.Errorf("wait: `to` lists %q, the login that beehest posts as, so a comment of beehest could answer for a person. List only the people who answer, and run beehest with an account of its own", name)
	}

	return nil
}

// listedAs returns the name in the list that equals the login, with the case ignored.
func listedAs(from []string, login string) (string, bool) {
	at := slices.IndexFunc(from, func(name string) bool { return strings.EqualFold(name, login) })
	if at < 0 {
		return "", false
	}

	return from[at], true
}

// askForge opens the wait and reads the comments of its item until the quorum or the deadline. It reports whether the deadline passed first.
// The first ask event shows the question. The event shows again after the deadline is recorded, so status reads the end of the wait from the event.
func (s *script) askForge(plan waitPlan, mark int64, count *tally) (bool, error) {
	asked := plan.asked
	asked.Question, asked.Wait, asked.Via = s.e.redact(plan.question), plan.id, plan.via
	asked.Codes = choiceCodes(plan.question, asked.Choices)

	var times schedule

	err := s.openWait(plan, asked)
	if err == nil {
		times, err = s.endAsk(plan, &asked)
	}

	if err != nil {
		return false, err
	}

	return s.pollForge(plan, mark, times, &asked, count)
}

// endAsk records the end of the deadline, puts it and the reminders that the wait owes into the ask event, and shows the event again.
func (s *script) endAsk(plan waitPlan, asked *Asked) (schedule, error) {
	end, err := s.endOf(plan.deadline)
	if err != nil {
		return schedule{}, err
	}

	times := remindersOf(end, plan.deadline, plan.remind)

	asked.End = end
	if len(plan.remind) > 0 {
		asked.Reminders, asked.NextRemind = len(times.dues), times.next(0)
	}

	return times, show(s.ctx, s.in.Item, askKey, *asked, "who it asks")
}

// pollForge reads the comments in rounds: a durable sleep, then one recorded read. The sleep doubles from commentsFirst to commentsCap.
// A reminder or the deadline shortens one sleep. The last read happens at the deadline and counts what the forge shows then.
func (s *script) pollForge(plan waitPlan, mark int64, times schedule, asked *Asked, count *tally) (bool, error) {
	gap := s.e.firstGap()

	for !count.enough(*asked) {
		read, err := s.readAfter(*asked, mark, times, gap)
		if err == nil {
			err = s.takeRead(read, plan, times, asked, count)
		}

		if err != nil {
			return false, err
		}

		if endedAt(asked.End, read.At) && !count.enough(*asked) {
			return true, nil
		}

		gap = s.e.nextGap(gap)
	}

	return false, nil
}

// firstGap is the time from the open of a wait to its first read of the comments.
func (e *Engine) firstGap() time.Duration { return cmp.Or(e.deps.Clock.CommentsFirst, commentsFirst) }

// nextGap is the time to the read after one that followed a gap: the gap doubles, up to the cap.
func (e *Engine) nextGap(gap time.Duration) time.Duration {
	return min(gap*commentsGrowth, cmp.Or(e.deps.Clock.CommentsCap, commentsCap))
}

// endedAt reports whether a read at the moment, in milliseconds, is at or after the end of a wait. A wait with no timeout never ends.
func endedAt(end time.Time, at int64) bool {
	return !end.IsZero() && at >= end.UnixMilli()
}

// readAfter sleeps until the next read of the comments is due, then records the read.
func (s *script) readAfter(asked Asked, mark int64, times schedule, gap time.Duration) (forgeRead, error) {
	if _, err := s.e.sleep(s.ctx, s.e.pollGap(gap, times, asked)); err != nil {
		return forgeRead{}, fmt.Errorf("wait for the next read of the comments of #%d: %w", asked.Via, err)
	}

	return runStep(s.e, s.ctx, waitPollStep, func(c context.Context) (forgeRead, error) {
		return s.e.readForge(c, s.in.Project, asked, mark), nil
	})
}

// pollGap is the time to the next read: the gap, or less when the next reminder or the end of the wait comes first. It is at least a millisecond.
func (e *Engine) pollGap(gap time.Duration, times schedule, asked Asked) time.Duration {
	now := e.deps.Clock.reading()

	if !asked.End.IsZero() {
		gap = min(gap, asked.End.Sub(now))
	}

	if next := times.next(asked.Reminded); !next.IsZero() {
		gap = min(gap, next.Sub(now))
	}

	return max(gap, time.Millisecond)
}

// readForge reads the comments of the item of a wait and keeps the ones that count. A read that fails counts nothing: the wait stays open and reads again.
func (e *Engine) readForge(ctx context.Context, project string, asked Asked, mark int64) forgeRead {
	read := forgeRead{At: e.deps.Clock.reading().UnixMilli()}

	rows, err := e.deps.Forge.Comments(ctx, project, asked.Via)
	if err != nil {
		e.logger.WarnContext(ctx, "cannot read the comments that answer a wait, so the wait stays open", "via", asked.Via, "error", e.scrub(err))

		read.Failed = true

		return read
	}

	read.Counted = e.voicesOf(rows, asked, mark)

	return read
}

// voicesOf keeps, for each listed name, the comment with the highest id that counts. The text is redacted after it is matched, so the record never holds a raw text.
func (e *Engine) voicesOf(rows []model.Comment, asked Asked, mark int64) []forgeVoice {
	latest := map[string]forgeVoice{}

	for _, row := range rows {
		name, text, fits := fitting(row, asked, mark)
		if fits && row.ID > latest[name].Comment {
			latest[name] = forgeVoice{Name: name, Login: row.User.Login, Comment: row.ID, Text: e.redact(text)}
		}
	}

	return slices.SortedFunc(maps.Values(latest), func(a, b forgeVoice) int { return cmp.Compare(a.Comment, b.Comment) })
}

// fitting says whether a comment counts for a wait: it is above the mark, a login that `to` lists wrote it, and its trimmed text fits the choices and the schema.
// It returns the listed name and the trimmed text.
func fitting(row model.Comment, asked Asked, mark int64) (name, text string, fits bool) {
	var listed bool

	name, listed = listedAs(asked.From, row.User.Login)
	text = strings.TrimSpace(row.Body)
	fits = row.ID > mark && listed && asked.refuses(name, text) == nil

	return name, text, fits
}

// takeForge counts the comment that a read gave for a name, and reports whether the tally changed.
// A comment at or below the id that the tally holds for the name is counted already, so an edit of a counted comment changes nothing.
func (t *tally) takeForge(a *Asked, v forgeVoice, via int) bool {
	if known, counted := t.verified[v.Name]; counted && known.Comment >= v.Comment {
		return false
	}

	t.take(a, voice{From: v.Name, Text: v.Text})
	t.verified[v.Name] = forgeProof{Login: v.Login, Comment: v.Comment, Via: via}

	return true
}

// takeRead counts what one read gave, shows who was heard, and sends the reminders that the moment of the read owes.
func (s *script) takeRead(read forgeRead, plan waitPlan, times schedule, asked *Asked, count *tally) error {
	changed := false

	for _, v := range read.Counted {
		changed = count.takeForge(asked, v, plan.via) || changed
	}

	if changed {
		if err := show(s.ctx, s.in.Item, askKey, *asked, "who it asks"); err != nil {
			return err
		}
	}

	if len(plan.remind) == 0 || count.enough(*asked) {
		return nil
	}

	return s.remindOwed(read.At, times, asked)
}

// remindOwed sends, in order, each reminder that has fallen due at the moment of a read and is not sent.
func (s *script) remindOwed(at int64, times schedule, asked *Asked) error {
	for number := asked.Reminded + 1; number <= times.owedAt(time.UnixMilli(at)); number++ {
		if err := s.e.remind(s.ctx, s.in.Item, times, asked, number); err != nil {
			return err
		}
	}

	return nil
}
