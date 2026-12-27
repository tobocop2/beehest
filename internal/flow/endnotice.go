package flow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/ledger"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	// noticeWindow is how long the notice of a failure waits for other failures with the same cause.
	noticeWindow = time.Minute
	// noticeStop is the time that a stop of beehest serve gives to the notices. The next engine sends the rest.
	noticeStop = 5 * time.Second
	// noticeSlack is what a stop of beehest run adds to the notify_timeout, so a program that hangs reaches its own limit first and is not run again.
	noticeSlack = time.Second
	// noticeCauseLimit is the most characters of a cause that a notice shows.
	noticeCauseLimit = 200
)

// urlLogin matches the user and the password of an address, up to the last at sign that can end them. A password can hold an at sign and a slash, so after a colon the match goes to the last at sign of the word.
var urlLogin = regexp.MustCompile(`(://)(?:[^\s:/]*:\S*|[^\s/]*)@`)

// runEnd is a run that ended, with what its notice says.
type runEnd struct {
	row   ledger.Notice
	run   run
	state RunState
	cause string
}

// queueNotice records in the ledger that a run ended in a way that the project can hear about: a failure, a stop, or a run of a round.
// It records no step. The sender reads the state of the run, so a row of a run that is still open, that a person canceled or that handed over to the next pass sends nothing.
func (e *Engine) queueNotice(ctx dbos.Context, in ItemInput, result ItemResult, runErr error) {
	ended := runErr != nil || result.Stopped != nil || model.IsRoundItem(in.Item)
	if !ended || e.walksOneRun || len(e.facts(in.Project).Notify) == 0 {
		return
	}

	id, err := dbos.GetWorkflowID(ctx)
	if err == nil {
		err = e.recordNotice(ctx, id, in)
	}

	if err != nil {
		e.logger.WarnContext(ctx, "cannot record the notice of a run that ended", "item", in.Item, "error", err)
	}
}

// recordNotice writes the row of the run id, also when ctx was canceled. A round whose number cannot be read still gets its row.
func (e *Engine) recordNotice(ctx context.Context, id string, in ItemInput) error {
	free := context.WithoutCancel(ctx)
	round, err := e.openRoundOf(free, in.Item)

	return errors.Join(err, e.ledger.AddNotice(free, ledger.Notice{Run: id, Project: in.Project, Item: in.Item, Round: round, At: e.deps.Clock.wall()}))
}

// openRoundOf is the number of the open round of a round item. It is 0 for any other item and for a round that spawned nothing.
func (e *Engine) openRoundOf(ctx context.Context, item string) (int, error) {
	key, isRound := model.RoundKey(item)
	if !isRound {
		return 0, nil
	}

	round, err := e.ledger.OpenRound(ctx, key)
	if errors.Is(err, ledger.ErrNoRound) {
		return 0, nil
	}

	return round, err
}

// startNotices sends the due notices beside the tick, so a slow notify command holds no tick. A turn that still runs is not joined by a second one.
func (e *Engine) startNotices() {
	if !e.noticing.CompareAndSwap(false, true) {
		return
	}

	e.tickRun.Go(func() {
		defer e.noticing.Store(false)

		e.sendNotices(noticeWindow)
	})
}

// limitNotices bounds all notices of an engine that stops together, and returns the function that ends them. The next engine sends the rest.
func (e *Engine) limitNotices() func() {
	timer := time.AfterFunc(e.noticeLimit(), e.endNotices)

	return func() {
		timer.Stop()
		e.endNotices()
	}
}

// noticeLimit is the time that a stop gives to all notices together: noticeStop for beehest serve, and for beehest run the longest notify_timeout of the projects whose notices wait.
func (e *Engine) noticeLimit() time.Duration {
	if e.serving {
		return noticeStop
	}

	rows, err := e.ledger.Notices(e.noticeCtx)
	e.warnNotices(err)

	var longest time.Duration
	for _, row := range rows {
		longest = max(longest, notifyLimit(e.facts(row.Project)))
	}

	return cmp.Or(longest, config.DefaultNotifyTimeout) + noticeSlack
}

// sendNotices sends the notices whose oldest run ended wait ago or earlier. A notice goes out before its row is deleted, so a crash between the two sends it again.
func (e *Engine) sendNotices(wait time.Duration) {
	rows, err := e.ledger.Notices(e.noticeCtx)
	if err != nil || len(rows) == 0 {
		e.warnNotices(err)

		return
	}

	groups, err := e.noticeGroups(rows)
	e.warnNotices(err)

	due := e.deps.Clock.wall().Add(-wait)

	for _, group := range groups {
		if !group[0].row.At.After(due) {
			e.sendGroup(group)
		}
	}
}

// warnNotices logs an error of the notices. A stop that ends them is no error.
func (e *Engine) warnNotices(err error) {
	if err != nil && e.noticeCtx.Err() == nil {
		e.logger.Warn("cannot send the notices of the runs that ended", "error", err)
	}
}

// sendGroup runs the notify command once for the runs of the group and deletes their rows, whatever the command did. A stop that cuts the command keeps the rows.
func (e *Engine) sendGroup(group []runEnd) {
	first := group[0]
	text := e.noticeText(group)

	if e.noticeCtx.Err() != nil {
		return
	}

	e.runNotify(e.noticeCtx, first.row.Project, first.row.Item, text, "the result of the run stays")

	if e.noticeCtx.Err() != nil {
		return
	}

	for _, one := range group {
		e.told[one.row.Run] = one.row.At
		e.dropNotice(one.row)
	}
}

// dropNotice deletes the row of a notice. A row that stays is in told, so this engine does not send it again.
func (e *Engine) dropNotice(row ledger.Notice) {
	if err := e.ledger.DropNotice(e.noticeCtx, row); err != nil {
		e.warnNotices(err)

		return
	}

	delete(e.told, row.Run)
}

// noticeGroups reads the runs of the rows, drops the rows that need no notice, and groups the rest.
func (e *Engine) noticeGroups(rows []ledger.Notice) ([][]runEnd, error) {
	runs, err := e.runsByID(rows)
	if err != nil {
		return nil, err
	}

	var ends []runEnd

	for _, row := range rows {
		one, open := e.runEndOf(row, runs[row.Run])

		switch {
		case open:
		case one.state == "" || e.told[row.Run].Equal(row.At):
			e.dropNotice(row)
		default:
			ends = append(ends, one)
		}
	}

	return groupEnds(ends), nil
}

// groupEnds puts the ends that one notice names in one group. The groups and the ends in each keep their order.
func groupEnds(ends []runEnd) [][]runEnd {
	var groups [][]runEnd

	at := map[string]int{}

	for _, one := range ends {
		key := one.groupKey()
		if _, known := at[key]; !known {
			at[key], groups = len(groups), append(groups, nil)
		}

		groups[at[key]] = append(groups[at[key]], one)
	}

	return groups
}

// runsByID reads the runs of the rows with their results.
func (e *Engine) runsByID(rows []ledger.Notice) (map[string]dbos.WorkflowStatus, error) {
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.Run)
	}

	return e.statusByID(ids)
}

// statusByID reads the runs with these ids, each under its id. A run that is gone has no entry.
func (e *Engine) statusByID(ids []string) (map[string]dbos.WorkflowStatus, error) {
	found := map[string]dbos.WorkflowStatus{}
	if len(ids) == 0 {
		return found, nil
	}

	rows, err := e.store().List(dbos.WithFilterWorkflowIDs(ids...), dbos.WithFilterLoadOutput(true))
	if err != nil {
		return nil, fmt.Errorf("read the runs of the notices: %w", err)
	}

	for _, row := range rows {
		found[row.ID] = row
	}

	return found, nil
}

// runEndOf reads how the run of a row ended. open is true for a run that has not ended. The state is empty for a run that needs no notice: a canceled one, one that is gone, one that is done and ends no round, and a pass that handed over to the next one.
func (e *Engine) runEndOf(row ledger.Notice, status dbos.WorkflowStatus) (one runEnd, open bool) {
	one = runEnd{row: row, run: run{Status: status}}
	if status.ID == "" {
		return one, false
	}

	switch state := settledState(one.run); state {
	case runRunning, runQueued:
		return one, true
	case runCancelled:
	case runFailed:
		one.state, one.cause = state, plainCause(e.redact(failureOf(status)))
	case runDone, runStopped:
		one.state, one.cause = e.settledEnd(row.Item, status)
	}

	return one, false
}

// settledEnd is the state and the cause of a run that ended with no error. The state is empty for a run that is done and ends no round, and for a pass that handed over to the next one.
func (e *Engine) settledEnd(item string, status dbos.WorkflowStatus) (RunState, string) {
	state, result, err := settledOf(status)
	e.warnNotices(err)

	switch {
	case result.NextPass != "":
		return "", ""
	case state == runStopped:
		return state, plainCause(e.redact(stopCause(*result.Stopped)))
	case model.IsRoundItem(item):
		return state, ""
	}

	return "", ""
}

// stopCause names the step that stopped a run, its exit code and what it printed, if it printed anything.
func stopCause(stopped Stopped) string {
	text := fmt.Sprintf("the step %s ended with %d", stopped.Step, stopped.RC)
	if strings.TrimSpace(stopped.Output) == "" {
		return text
	}

	return text + ": " + stopped.Output
}

// plainCause puts a cause on one line with no control or format character, no login of an address and no double quote, so it cannot leave the quotes of the notice.
func plainCause(text string) string {
	text = strings.Map(func(r rune) rune {
		switch {
		case r == '"':
			return '\''
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return ' '
		}

		return r
	}, urlLogin.ReplaceAllString(text, "$1"))

	return cmp.Or(model.OneLine(text), "no cause was recorded")
}

// groupKey is the same for the runs that one notice names: one project, one state and one cause, whole and with only the ids of the run itself taken out. A round has a notice of its own.
func (n runEnd) groupKey() string {
	if model.IsRoundItem(n.row.Item) {
		return n.row.Run
	}

	own := regexp.MustCompile(`\b(item|resume|run|cancel|answer) ` + regexp.QuoteMeta(n.row.Item) + `\b`)
	cause := own.ReplaceAllString(strings.ReplaceAll(n.cause, n.row.Run, "#"), "$1 #")

	return strings.Join([]string{n.row.Project, string(n.state), cause}, "\n")
}

// noticeText is the text of the notice of a group, on one line: who, what happened, the cause and the next command.
func (e *Engine) noticeText(group []runEnd) string {
	first := group[0]
	happened := "failed"

	if first.state == runStopped {
		happened = "stopped before it was done"
	}

	cause := `: "` + model.Clip(first.cause, noticeCauseLimit, "…") + `"`

	switch {
	case first.state == runDone:
		return fmt.Sprintf("Round %s ended: %s. Run beehest status to see each item.", first.row.Item, e.roundCounts(first.row))
	case model.IsRoundItem(first.row.Item):
		return fmt.Sprintf("Round %s %s%s. Its items: %s. %s.", first.row.Item, happened, cause, e.roundCounts(first.row), e.noticeStep(first))
	case len(group) > 1:
		return fmt.Sprintf("Item %s and %d more %s with the same cause%s. %s. Run beehest status to see the others.", first.row.Item, len(group)-1, happened, cause, e.noticeStep(first))
	}

	return fmt.Sprintf("Item %s %s%s. %s.", first.row.Item, happened, cause, e.noticeStep(first))
}

// noticeStep is the command that goes on after the run of the notice. A failed run whose file changed or that another build started needs a flag on its resume.
func (e *Engine) noticeStep(n runEnd) string {
	resume := "beehest resume " + n.row.Item
	onFile := strings.Contains(n.cause, resume+" --on-this-file")
	onBuild := n.run.Status.ApplicationVersion != e.version

	if n.state != runFailed || isPassRun(n.run) || (!onFile && !onBuild) {
		return nextStep(n.run, n.row.Item)
	}

	if onBuild {
		resume += " --on-this-build"
	}

	if onFile {
		return fmt.Sprintf("Look at the workflow file, then run %s --on-this-file to continue it", resume)
	}

	return fmt.Sprintf("Run %s to continue it from its last finished step", resume)
}

// roundCounts counts the items of the round of a notice by the state of their runs. It always names done, failed and waiting, and any other state only when an item is in it.
func (e *Engine) roundCounts(row ledger.Notice) string {
	counts, err := e.countItems(row)
	if err != nil {
		e.warnNotices(err)

		return "the items could not be counted"
	}

	parts := []string{fmt.Sprintf("%d done, %d failed, %d waiting", counts[string(runDone)], counts[string(runFailed)], counts[waitingWord])}

	for _, state := range []RunState{runStopped, runRunning, runQueued, runCancelled} {
		if count := counts[string(state)]; count > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", count, state))
		}
	}

	return strings.Join(parts, ", ")
}

// waitingWord is the word for an item whose open run asks a question.
const waitingWord = "waiting"

// countItems counts the items of the round of a notice under the word for the state of each.
func (e *Engine) countItems(row ledger.Notice) (map[string]int, error) {
	ids, err := e.itemRuns(row)
	if err != nil {
		return nil, err
	}

	runs, err := e.statusByID(ids)
	if err != nil {
		return nil, err
	}

	return e.countWords(ids, runs)
}

// countWords counts the runs with these ids under the word for the state of each.
func (e *Engine) countWords(ids []string, runs map[string]dbos.WorkflowStatus) (map[string]int, error) {
	counts := map[string]int{}

	for _, id := range ids {
		word, err := e.itemWord(runs[id])
		if err != nil {
			return nil, err
		}

		counts[word]++
	}

	return counts, nil
}

// itemRuns is the run id of each item of the round of a notice.
func (e *Engine) itemRuns(row ledger.Notice) ([]string, error) {
	key, _ := model.RoundKey(row.Item) // only a round item is counted

	items, err := e.ledger.RoundItems(e.noticeCtx, key, row.Round)
	if err != nil {
		return nil, err
	}

	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.Run)
	}

	return ids, nil
}

// itemWord is the word for the state of the run of an item. The retention deletes only runs that are done, so a run that is gone is done.
func (e *Engine) itemWord(status dbos.WorkflowStatus) (string, error) {
	if status.ID == "" {
		return string(runDone), nil
	}

	last := run{Status: status}
	if last.terminal() {
		return string(settledState(last)), nil
	}

	question, _, err := e.asClient().waitOf(status.ID)
	if question != "" {
		return waitingWord, err
	}

	return string(stateOf(status.Status)), err
}
