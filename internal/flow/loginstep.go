package flow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/workflow"
)

const (
	// loginStepName is the builtin name of the step that picks the login of a run. Its records are `login#<n>`.
	loginStepName = "login"
	// capWaitFloor is the least time of the sleep that waits for a usage cap: a reset time in the past still waits this long before the next read.
	capWaitFloor = time.Minute
	// usageWaitSub ends the name of the sub-step of an agent call that records a wait for a usage cap before the sleep: the choice of a call with a fallback is no step.
	usageWaitSub = "/usage-wait"
)

// loginChoice is the record of one pick of a login. A pick that found a runner holds its Login.
// OverCap is true when the runner was over a usage cap and the owner allowed that. A pick that found none holds the Reset time to wait for, and in Wait what the wait depends on.
// The choice of a call with a fallback is no step, see chooseRunner. Fallback says that it chose the free fallback, and Model is the model there.
type loginChoice struct {
	Login   string    `json:"login,omitempty"`
	OverCap bool      `json:"over_cap,omitempty"`
	Reset   time.Time `json:"reset,omitempty"`
	// Wait is what the status shows while the run sleeps until Reset.
	Wait     *model.UsageWait `json:"usage_wait,omitempty"`
	Fallback bool             `json:"-"`
	Model    string           `json:"-"`
}

// loginFor returns the login of an agent call. A call that names a runner never reads the pool.
// A run that has no login yet picks one at its first agent call. When no runner has room under the usage caps, the run sleeps until the earliest
// reset the pool knows and picks again. When the pool knows no reset time, the call fails with the refusal of the pool.
// Each pick is a recorded step, so a resumed run replays the same picks and the same sleeps, and keeps the login that owns its session.
// A call that resumes a session of a call with a fallback runs on the runner that made the session.
func (s *script) loginFor(a *agentArgs) (string, error) {
	owner, held := s.sessions[a.resume]

	switch {
	case owner.free:
		a.fallback, a.model, a.onFallback = workflow.Fallback{Runner: owner.login, Model: owner.model}, owner.model, true

		return owner.login, nil
	case a.runner != "" && !a.fallbackActive():
		return a.runner, nil
	case held:
		return owner.login, nil
	}

	picks, err := s.picksNow(*a)
	if err != nil || !picks {
		return "", err
	}

	return s.poolLogin()
}

// poolLogin returns the login of the run, and picks it from the pool at the first call of the run.
func (s *script) poolLogin() (string, error) {
	for s.login == "" {
		choice, err := countedStep(s, loginStepName, "", s.pickAndSay)
		if err != nil {
			return "", err
		}

		s.noteWait(choice)

		if s.login = choice.Login; s.login == "" {
			err = s.waitForReset(choice.Reset)
		}

		if err != nil {
			return "", err
		}
	}

	return s.login, nil
}

// pickAndSay is the step of a pick: a pick that finds no room says so in the log.
func (s *script) pickAndSay(ctx context.Context) (loginChoice, error) {
	choice, err := s.pickOnce(ctx)
	if err == nil {
		s.sayWait(ctx, choice)
	}

	return choice, err
}

// sayWait writes the log line of a wait for a usage cap. A choice that goes on with the last wait writes none.
// Only the body of a step calls it, so a replay writes no line again.
func (s *script) sayWait(ctx context.Context, choice loginChoice) {
	wait := choice.Wait
	if wait == nil || wait.Same(s.waited) {
		return
	}

	s.e.logger.WarnContext(ctx, "the run waits for a usage limit", "item", s.in.Item, "run", workflowID(s.ctx),
		"login", wait.Login, "window", wait.Window, "use_percent", wait.Use, "limit_percent", wait.Limit, "resets_at", wait.ResetsAt.Format(time.RFC3339))
}

// noteWait keeps the wait that the log names, so the next choice of the run knows whether it waits for the same one.
// A choice that goes on with that wait does not replace it, so a reset time that creeps gives a new line once it moved by a minute.
// A choice that names no wait ends the last one.
func (s *script) noteWait(choice loginChoice) {
	switch {
	case choice.Wait == nil:
		s.waited = model.UsageWait{}
	case !choice.Wait.Same(s.waited):
		s.waited = *choice.Wait
	}
}

// waitForRoom records what the wait of a choice with no runner depends on, then sleeps until its reset time.
func (s *script) waitForRoom(name string, choice loginChoice) error {
	recorded, err := runStep(s.e, s.ctx, name, func(ctx context.Context) (loginChoice, error) {
		s.sayWait(ctx, choice)

		return choice, nil
	})
	if err != nil {
		return err
	}

	s.noteWait(recorded)

	return s.waitForReset(recorded.Reset)
}

// stillNames reports whether the call names the runner and the model of the agent run was, as its own or as its fallback.
func (a agentArgs) stillNames(was startedPhase) bool {
	if was.OnFallback {
		return was.Login == a.fallback.Runner && was.Model == a.fallback.Model
	}

	return was.Model == a.model && (a.runner == "" || was.Login == a.runner)
}

// choice is the choice that the agent run started on.
func (p startedPhase) choice() loginChoice {
	return loginChoice{Login: p.Login, Fallback: p.OnFallback, Model: p.Model}
}

// fallbackPick is the choice of the fallback of the call.
func (a agentArgs) fallbackPick() loginChoice {
	return loginChoice{Login: a.fallback.Runner, Fallback: true, Model: a.fallback.Model}
}

// chooseOrFallback judges the runner of a call that names a fallback. The runner of the call is spent when its pool refuses with a known reset time,
// or when its standing says so; a refusal with no reset time and a standing that is unknown fail the call. The fallback is judged by its standing.
func (s *script) chooseOrFallback(ctx context.Context, a agentArgs) (loginChoice, error) {
	own, err := s.ownChoice(ctx, a)
	if err != nil || own.Login != "" {
		return own, err
	}

	return s.fallbackChoice(ctx, a, own)
}

// fallbackChoice judges the fallback of a call whose own runner is spent until the reset time of own, which is zero when the runner reports no time.
func (s *script) fallbackChoice(ctx context.Context, a agentArgs, own loginChoice) (loginChoice, error) {
	standing, err := s.standing(ctx, a.fallback.Runner)
	if err != nil {
		return loginChoice{}, err
	}

	if standing.State == StandingRoom {
		return a.fallbackPick(), nil
	}

	if standing.State != StandingSpent {
		return loginChoice{}, fmt.Errorf("the usage of the fallback runner %s is unknown%s, so the call cannot move to it. Add a usage_window for an agent that reports no usage, or name another fallback", a.fallback.Runner, because(standing.Reason))
	}

	reset := earlier(own.Reset, standing.Reset)
	if reset.IsZero() {
		return loginChoice{}, fmt.Errorf("the runner %s and its fallback %s are spent, and neither reports when it gets room again. Resume the run when one has room, or name another fallback", a.runner, a.fallback.Runner)
	}

	return loginChoice{Reset: reset, Wait: waitNamedAt(reset, own, standing)}, nil
}

// waitNamedAt is what a call with two spent runners waits for until reset: its own runner when that one gets room at reset, and else the fallback.
func waitNamedAt(reset time.Time, own loginChoice, fallback Standing) *model.UsageWait {
	if reset.Equal(own.Reset) {
		return own.Wait
	}

	return waitOfStanding(fallback)
}

// waitOfStanding is what the wait for a spent login depends on, or nil when the standing names nothing.
func waitOfStanding(standing Standing) *model.UsageWait {
	if standing.Wait.Login == "" {
		return nil
	}

	return &standing.Wait
}

// because puts the reason of an unknown usage after a colon, and is empty for no reason.
func because(reason string) string {
	if reason == "" {
		return ""
	}

	return ": " + reason
}

// ownChoice reads the runner of a call that names a fallback. It returns the login when the runner has room, and else a choice that holds the reset time of the spent runner.
func (s *script) ownChoice(ctx context.Context, a agentArgs) (loginChoice, error) {
	if a.runner == "" {
		return s.pickOnce(ctx)
	}

	standing, err := s.standing(ctx, a.runner)
	if err != nil {
		return loginChoice{}, err
	}

	if standing.State == StandingRoom {
		return loginChoice{Login: a.runner}, nil
	}

	if standing.State == StandingSpent {
		return loginChoice{Reset: standing.Reset, Wait: waitOfStanding(standing)}, nil
	}

	return loginChoice{}, fmt.Errorf("the usage of the runner %s is unknown%s, so its fallback can never take over. Add a usage_window for an agent that reports no usage, or remove the fallback of the call", a.runner, because(standing.Reason))
}

// standing reads how a login stands against the usage caps of its pool.
func (s *script) standing(ctx context.Context, login string) (Standing, error) {
	standing, err := s.e.deps.Logins.Standing(ctx, s.in.Project, login)
	if err != nil {
		return Standing{}, fmt.Errorf("read the usage of the runner %s for item %s: %w", login, s.in.Item, err)
	}

	return standing, nil
}

// earlier returns the earlier of two reset times, and the other one when one is not known.
func earlier(a, b time.Time) time.Time {
	if a.IsZero() || !b.IsZero() && b.Before(a) {
		return b
	}

	return a
}

// pickOnce reads the pool once. A refusal with a known reset time is a result to wait on, not an error.
func (s *script) pickOnce(ctx context.Context) (loginChoice, error) {
	login, err := s.e.pickLogin(ctx, s.in, false)

	if refused(err) && s.e.overCap {
		login, err = s.e.pickLogin(ctx, s.in, true)

		return choiceOf(login, true, err)
	}

	return choiceOf(login, false, err)
}

// refused reports whether err is the refusal of a pool with no runner under the usage caps.
func refused(err error) bool {
	var refusal resetter

	return errors.As(err, &refusal)
}

// choiceOf turns the answer of a pick into its record. A refusal with a known reset time is a result to wait on; any other error stays an error.
func choiceOf(login string, overCap bool, err error) (loginChoice, error) {
	if err == nil {
		return loginChoice{Login: login, OverCap: overCap}, nil
	}

	var refusal resetter

	if errors.As(err, &refusal) {
		if reset, known := refusal.ResetAt(); known {
			return loginChoice{Reset: reset, Wait: waitOfRefusal(err)}, nil
		}
	}

	return loginChoice{}, err
}

// waitOfRefusal is what the refusal says the wait depends on, or nil when it says nothing.
func waitOfRefusal(err error) *model.UsageWait {
	var refusal usageWaiter

	if errors.As(err, &refusal) {
		if wait, known := refusal.UsageWait(); known {
			return &wait
		}
	}

	return nil
}

// waitForReset is the durable sleep until the reset time of a usage cap of the pool or of a provider limit that stopped a run. A sleep survives a restart of the process, and a resume sleeps only the time that is left.
func (s *script) waitForReset(reset time.Time) error {
	clock := s.e.deps.Clock

	wait := reset.Sub(clock.wall())
	if wait <= 0 {
		wait = cmp.Or(clock.CapWait, capWaitFloor)
	}

	if _, err := s.e.sleep(s.ctx, wait); err != nil {
		return fmt.Errorf("wait for a usage cap or a provider limit of item %s to reset: %w", s.in.Item, err)
	}

	return nil
}
