package flow

import (
	"cmp"
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/tobocop2/beehest/internal/agent"
)

// LimitWait is a provider limit that holds an agent step until it resets. The step sleeps until WaitUntil, then runs the agent call again with the same login.
// The view shows it on the run and on the line of the held step.
type LimitWait struct {
	// Limit is the limit that the agent reported: its kind, its window and its reset time.
	Limit agent.Limit `json:"limit"`
	// Login is the login whose limit stopped the run. The rerun keeps it, because the session of the run lives in its config folder.
	Login string `json:"login"`
	// WaitUntil is the end of the sleep, fixed when the limit was recorded, so a replay sleeps until the same time.
	WaitUntil time.Time `json:"wait_until"`
}

// text is the note of the wait for the human view of the status.
func (w LimitWait) text() string {
	return "waits for the " + w.Limit.Name() + " of login " + w.Login + " until " + w.WaitUntil.Format(time.RFC3339) + w.Limit.Words()
}

// note is the paragraph that a fresh rerun after the limit gets, with what the view lets the engine say about the changes since the step started.
func (w LimitWait) note(view lostView, stat string) string {
	return "This step ran before, and the " + w.Limit.Name() + " of login " + w.Login + " stopped it. " + treeNote(view, stat)
}

// limitRecord is what the limit step of an agent call records after a run that a provider limit stopped: the wait, the session and the cost of the run.
// Passed is true when the reset time had passed when the step ran, so the wait is the least wait.
type limitRecord struct {
	LimitWait

	// Session is the session of the step: the one that the limited run named, else the one that it was given to resume (ResumeOf).
	Session string `json:"session,omitempty"`
	// Note is the note of a fresh rerun after the reset.
	Note string `json:"note,omitempty"`
	agent.Spend

	Passed bool `json:"reset_passed,omitempty"`
}

// continued is the prompt of the resumed session of the rerun. The brief and the output file are in the session already.
func (r limitRecord) continued() string {
	return "The " + r.Limit.Name() + " of login " + r.Login + " stopped you while you worked on this step, and it has reset. " + continueStep
}

// rerun returns the limited run for the rerun after the reset, or nil when the step has no session: the note then goes into the prompt.
func (r limitRecord) rerun() *LostRun {
	if r.Session == "" {
		return nil
	}

	return &LostRun{Session: r.Session, Note: r.Note, Continue: r.continued()}
}

// afterLimit returns the input of the rerun after the limit that record holds. in is the input of the try, so the notes of two limits never stack.
func (in PhaseInput) afterLimit(record limitRecord) PhaseInput {
	in.ResetPassed, in.Rerun = record.Passed, true

	if in.Limited = record.rerun(); in.Limited == nil {
		in.Prompt += "\n\n" + record.Note
	}

	return in
}

const (
	// overloadFirstWait is the wait after the first overload of a try. Each overload in a row doubles the wait.
	overloadFirstWait = time.Minute
	// overloadWaits is the ceiling of the backoff: the number of waits that an overload gets before the step fails. The waits are 1, 2, 4, 8 and 16 minutes.
	overloadWaits = 5
)

// overloadWait is the wait that overload number n of a row gets, counted from 0.
func (c clock) overloadWait(n int) time.Duration {
	return cmp.Or(c.Overload, overloadFirstWait) << n
}

// limitCounts counts the limits that stopped the runs of one try.
type limitCounts struct {
	// runs is the number of limits so far, which numbers the limit records. overloads is the number of limits in a row that back off (Limit.BacksOff).
	runs, overloads int
}

// add counts the limit that stopped the next run. It returns the number of that limit among all, and, for a limit that backs off, the number of such limits in a row before it.
func (c *limitCounts) add(limit agent.Limit) (run, overloads int) {
	run = c.runs
	c.runs++

	if !limit.BacksOff() {
		c.overloads = 0

		return run, 0
	}

	c.overloads++

	return run, c.overloads - 1
}

// waitOutLimit records the limit that stopped a run of a try, with the cost of that run that the caps read, and sleeps until the limit resets.
// A limit that backs off has no reset time, so it waits the backoff.
// It returns the input of the rerun, built from base, the input of the try. Its ResetPassed is true when the reset time had passed, so the rerun fails its phase when its limit has a past reset time too.
// Its BackoffOver is true after the last wait of the backoff, so the rerun fails its phase when a limit that backs off stops it too.
// A limit that moves the call to its fallback does not sleep: the next start runs at once, and chooseRunner gives it the fallback.
func (s *script) waitOutLimit(name string, a agentArgs, base, in PhaseInput, ended PhaseOutput, try int, counts *limitCounts) (PhaseInput, error) {
	run, overloads := counts.add(*ended.Limit)

	record, err := s.recordLimit(name, in, ended, try, run, overloads)
	if err != nil {
		return PhaseInput{}, err
	}

	rerun := base.afterLimit(record)
	rerun.Login, rerun.Model, rerun.OnFallback, rerun.BackoffOver = in.Login, in.Model, in.OnFallback, overloads >= overloadWaits-1

	moves, err := s.movesOn(a, in, rerun, *ended.Limit)
	if moves {
		rerun.limited = ended.run
	}

	if moves || err != nil {
		return rerun, err
	}

	return rerun, s.waitForReset(record.WaitUntil)
}

// recordLimit records limit number run of a try. When the record fails, the cost of the limited run still counts.
func (s *script) recordLimit(name string, in PhaseInput, ended PhaseOutput, try, run, overloads int) (limitRecord, error) {
	record, err := runStep(s.e, s.ctx, name+"/limit"+strconv.Itoa(try)+"."+strconv.Itoa(run), func(ctx context.Context) (limitRecord, error) {
		return keptOr(s.keptAgents[ended.run].Record, func() (limitRecord, error) {
			record := s.limitRecordOf(ctx, in, ended, overloads)
			s.sayLimitWait(ctx, in, record, overloads)

			return record, nil
		})
	})
	if err != nil && s.running() {
		s.countFailedRun(name, try, ended.Spend)
	}

	return record, err
}

// sayLimitWait writes the log line of a wait for a provider limit. A limit that moves the call to its fallback waits for nothing,
// and the later waits of one backoff write no line.
func (s *script) sayLimitWait(ctx context.Context, in PhaseInput, record limitRecord, overloads int) {
	if overloads > 0 || in.movesToFallback(record.Limit) {
		return
	}

	attrs := []any{"item", s.in.Item, "run", workflowID(s.ctx), "login", record.Login, "limit", record.Limit.Name(), "until", record.WaitUntil.Format(time.RFC3339)}
	if record.Limit.BacksOff() {
		attrs = append(attrs, "tries", overloadWaits)
	}

	s.e.logger.WarnContext(ctx, "the run waits for a provider limit", attrs...)
}

// turnedTo is the input of a start on login. A start on another runner than the last one cannot go on with its session.
func (in PhaseInput) turnedTo(login string) PhaseInput {
	if in.Login == "" || in.Login == login {
		return in
	}

	return in.onAnotherRunner()
}

// onAnotherRunner is the input of the rerun on another runner than the limited one. The session of the limited run belongs to another CLI, so the rerun starts fresh with the note of the limit in its prompt.
// The reset time of the limited runner says nothing about the other one, so the rerun starts with none passed.
func (in PhaseInput) onAnotherRunner() PhaseInput {
	if in.Limited != nil {
		in.Prompt += "\n\n" + in.Limited.Note
		in.Limited = nil
	}

	if in.Refused != nil {
		in.Prompt += "\n\n" + in.Refused.Note
		in.Refused = nil
	}

	in.ResetPassed = false

	return in
}

// limitRecordOf is the record of the run that ended at a limit. Only the note uses the diff summary, so a diff that cannot be read changes the note and keeps the record.
// A limit that backs off ends its wait at the backoff for number overloads of its row, counted from 0, and its wait is never a past reset.
func (s *script) limitRecordOf(ctx context.Context, in PhaseInput, ended PhaseOutput, overloads int) limitRecord {
	limit, now := *ended.Limit, s.e.deps.Clock.wall()
	wait := LimitWait{Limit: limit, Login: in.Login, WaitUntil: limit.ResetsAt}

	if limit.BacksOff() {
		wait.WaitUntil = now.Add(s.e.deps.Clock.overloadWait(overloads))
	}

	stat, view, unread := s.e.lostDiff(ctx, in)
	if unread != nil {
		s.e.logger.WarnContext(ctx, "cannot read the diff summary of the limited agent run", "item", in.Item, "error", unread)
	}

	return limitRecord{
		LimitWait: wait, Session: cmp.Or(ended.Session, ended.ResumeOf), Note: wait.note(view, stat), Spend: ended.Spend,
		Passed: !limit.BacksOff() && !limit.ResetsAt.After(now),
	}
}

// dateLimit gives a limit that carries no reset time the reset time that the usage read of the pool gives for the login of the run, so the wait goes on as if the agent had given it.
// A limit that backs off is not dated: the usage windows of the login say nothing about when the provider takes work again. The step records the dated limit, so a replay never reads the usage again. A read that knows no time leaves the limit undated, and the end of the phase fails it (see limitEnd).
func (e *Engine) dateLimit(ctx context.Context, in PhaseInput, out *PhaseOutput) error {
	if out.Outcome != agent.OutcomeLimited || out.Limit == nil || !out.Limit.ResetsAt.IsZero() || out.Limit.BacksOff() || in.movesToFallback(*out.Limit) {
		return nil
	}

	reset, known, err := e.deps.Logins.Reset(ctx, in.Project, in.Login)
	if err != nil {
		return fmt.Errorf("read the usage of login %s for the reset of the %s: %w. %s", in.Login, out.Limit.Name(), err, resumeStep(in.Run, in.Item, in.Project, "when the usage read works"))
	}

	if known {
		limit := *out.Limit
		limit.ResetsAt = reset
		out.Limit = &limit
	}

	return nil
}

// whenLimitGone ends the sentence that names the command which works after a limit that no wait ends.
const whenLimitGone = "when the limit is gone"

// undated is the error of a limit that no reset time ends: the agent gives none, and the usage read of the pool gives none or is not asked. A limit after the last wait of the backoff ends here too.
func undated(in PhaseInput, limit agent.Limit) error {
	why := ", and neither the agent nor the usage read gives a reset time"
	if limit.Said != "" {
		why = limit.Words() + ". It gives no reset time"
	}

	return fmt.Errorf("the agent step of item %s stopped at the %s of login %s%s. %s", in.Item, limit.Name(), in.Login, why, resumeStep(in.Run, in.Item, in.Project, whenLimitGone))
}

// limitEnd fails the phase of a run that a provider limit stopped when no wait has an end: the limit gives no reset time, it is the second limit
// in a row whose reset time has passed, or it backs off and the backoff is over. The failed phase is the failed step, so beehest resume runs the agent again in a new phase.
// A failure in the limit step has no such rerun: a resume reads the limited run from its record and fails again.
func limitEnd(in PhaseInput, limit agent.Limit, now time.Time) error {
	switch {
	case in.movesToFallback(limit), limit.BacksOff() && !in.BackoffOver:
		return nil
	case limit.BacksOff() || limit.ResetsAt.IsZero():
		return undated(in, limit)
	case in.ResetPassed && !limit.ResetsAt.After(now):
		return fmt.Errorf("the agent step of item %s stopped at the %s of login %s twice in a row with a reset time that has passed (%s), so the reset time is wrong. "+
			"%s", in.Item, limit.Name(), in.Login, limit.ResetsAt.Format(time.RFC3339), resumeStep(in.Run, in.Item, in.Project, whenLimitGone))
	}

	return nil
}
