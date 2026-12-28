package flow

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/workflow"
)

const (
	// loginStepName is the builtin name of the step that picks the login of a run. Its records are `login#<n>`.
	loginStepName = "login"
	// capWaitFloor is the least time of the sleep that waits for a usage cap: a reset time in the past still waits this long before the next read.
	capWaitFloor = time.Minute
	// getResultStep is the step of the library that holds the result of a phase.
	getResultStep = dbosStepPrefix + "getResult"
)

// loginChoice is the record of one pick of a login. A pick that found a runner holds its Login.
// OverCap is true when the runner was over a usage cap and the owner allowed that. A pick that found none holds the Reset time to wait for.
// A pick of a call with a fallback that found room only on the fallback sets Fallback, and holds the Model of the fallback.
type loginChoice struct {
	Login    string    `json:"login,omitempty"`
	OverCap  bool      `json:"over_cap,omitempty"`
	Reset    time.Time `json:"reset,omitempty"`
	Fallback bool      `json:"fallback,omitempty"`
	Model    string    `json:"model,omitempty"`
	// OfCall is true for a pick that judged the runners of one call. The run keeps no login for such a call.
	OfCall bool `json:"of_call,omitempty"`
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
	case a.fallbackActive():
		return s.loginOrFallback(a)
	case a.runner != "":
		return a.runner, nil
	case held:
		return owner.login, nil
	}

	return s.poolLogin()
}

// poolLogin returns the login of the run, and picks it from the pool at the first call of the run.
func (s *script) poolLogin() (string, error) {
	for s.login == "" {
		choice, err := countedStep(s, loginStepName, "", s.pickOnce)
		if err != nil {
			return "", err
		}

		if s.login = choice.Login; s.login == "" {
			err = s.waitForReset(choice.Reset)
		}

		if err != nil {
			return "", err
		}
	}

	return s.login, nil
}

// loginOrFallback returns the login of a call that names a fallback, and gives the call the model of the fallback when it runs there. The call picks at its own start:
// the run keeps no login for such a call, so the call after a reset goes back to its own runner. Each pick is a recorded step that holds the login and the model.
// A pick that finds no room on either runner sleeps until the earlier reset and picks again. A call with a run that a resume kept picks the runner of that run.
func (s *script) loginOrFallback(a *agentArgs) (string, error) {
	for {
		choice, err := s.recordedCallPick(*a)
		if err == nil && choice.Login != "" {
			if choice.Fallback {
				a.model, a.onFallback = choice.Model, true
			}

			return choice.Login, nil
		}

		if err == nil {
			err = s.waitForReset(choice.Reset)
		}

		if err != nil {
			return "", err
		}
	}
}

// recordedCallPick is one pick of loginOrFallback as a step of the run, marked as the pick of a call.
func (s *script) recordedCallPick(a agentArgs) (loginChoice, error) {
	return countedStep(s, loginStepName, "", func(ctx context.Context) (loginChoice, error) {
		choice, err := s.keptOrChosen(ctx, a)
		choice.OfCall = true

		return choice, err
	})
}

// keptOrChosen is the runner and the model of the first run that a resume kept of the call, so its result, its session and its cost stay on that runner.
// With no such run, or one on a runner or a model that the call names no more, it judges the runners now.
func (s *script) keptOrChosen(ctx context.Context, a agentArgs) (loginChoice, error) {
	kept := s.keptAgents.endedRuns(workflowID(s.ctx), a.place, s.takenAgents)
	if len(kept) == 0 {
		return s.chooseOrFallback(ctx, a)
	}

	phases, err := startedPhases(s.e.store(), dbos.WithFilterWorkflowIDs(kept[0]))
	if choice, found := a.pickedBy(phases); found || err != nil {
		return choice, err
	}

	return s.chooseOrFallback(ctx, a)
}

// pickedBy is the pick that started one of phases, when the call still names its runner and its model.
func (a agentArgs) pickedBy(phases []startedPhase) (loginChoice, bool) {
	for _, was := range phases {
		switch {
		case was.OnFallback && was.Login == a.fallback.Runner && was.Model == a.fallback.Model:
			return loginChoice{Login: was.Login, Fallback: true, Model: was.Model}, true
		case !was.OnFallback && was.Model == a.model && cmp.Or(a.runner, was.Login) == was.Login:
			return loginChoice{Login: was.Login}, true
		}
	}

	return loginChoice{}, false
}

// chooseOrFallback judges the runner of a call that names a fallback. The runner of the call is spent when its pool refuses with a known reset time,
// or when its standing says so; a refusal with no reset time and a standing that is unknown fail the call. The fallback is judged by its standing.
func (s *script) chooseOrFallback(ctx context.Context, a agentArgs) (loginChoice, error) {
	own, err := s.ownChoice(ctx, a)
	if err != nil || own.Login != "" {
		return own, err
	}

	return s.fallbackChoice(ctx, a, own.Reset)
}

// fallbackChoice judges the fallback of a call whose own runner is spent until ownReset, which is zero when the runner reports no time.
func (s *script) fallbackChoice(ctx context.Context, a agentArgs, ownReset time.Time) (loginChoice, error) {
	standing, err := s.standing(ctx, a.fallback.Runner)
	if err != nil {
		return loginChoice{}, err
	}

	if standing.State == StandingRoom {
		return loginChoice{Login: a.fallback.Runner, Fallback: true, Model: a.fallback.Model}, nil
	}

	if standing.State != StandingSpent {
		return loginChoice{}, fmt.Errorf("the usage of the fallback runner %s is unknown%s, so the call cannot move to it. Add a usage_window for an agent that reports no usage, or name another fallback", a.fallback.Runner, because(standing.Reason))
	}

	reset := earlier(ownReset, standing.Reset)
	if reset.IsZero() {
		return loginChoice{}, fmt.Errorf("the runner %s and its fallback %s are spent, and neither reports when it gets room again. Resume the run when one has room, or name another fallback", a.runner, a.fallback.Runner)
	}

	return loginChoice{Reset: reset}, nil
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
		return loginChoice{Reset: standing.Reset}, nil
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
			return loginChoice{Reset: reset}, nil
		}
	}

	return loginChoice{}, err
}

// waitForReset is the durable sleep until the reset time of a usage cap of the pool or of a provider limit that stopped a run. A sleep survives a restart of the process, and a resume sleeps only the time that is left.
func (s *script) waitForReset(reset time.Time) error {
	clock := s.e.deps.Clock

	wait := reset.Sub(clock.wall())
	if wait <= 0 {
		wait = cmp.Or(clock.CapWait, capWaitFloor)
	}

	if _, err := dbos.Sleep(s.ctx, wait); err != nil {
		return fmt.Errorf("wait for a usage cap or a provider limit of item %s to reset: %w", s.in.Item, err)
	}

	return nil
}

// unfinishedPick returns the step that picked the runner of the call that a rewind to from goes on with, or from when from is in no such call.
// A changed file can name another runner for the call, so a resume on one records the pick anew, and keptOrChosen judges it. A finished call keeps its pick,
// and so does a call with a run that broke the free promise: its record refuses the run again.
func unfinishedPick(steps []dbos.StepInfo, from int) int {
	call := ""

	for i := len(steps) - 1; i >= 0; i-- {
		step := steps[i]
		if step.StepID >= from {
			continue
		}

		if isCallPick(step) {
			return step.StepID
		}

		var ofCall bool
		if call, ofCall = stepOfCall(step, call); !ofCall || brokeThePromise(step) {
			return from
		}
	}

	return from
}

// stepOfCall reports whether the step can stand between the pick of a call and the point of the rewind: a step of that agent call that is no commit, a phase,
// the look at the caps or a step of DBOS. call is the name of the agent step read so far, and the result holds it.
func stepOfCall(step dbos.StepInfo, call string) (string, bool) {
	name, _, _ := strings.Cut(step.StepName, "/")
	if strings.HasPrefix(name, agentStepName+":") && !isCommitOfAgent(step.StepName) {
		return name, call == "" || call == name
	}

	return call, step.StepName == phaseName || step.StepName == capLookStepName || strings.HasPrefix(step.StepName, dbosStepPrefix)
}

// isCallPick reports whether the step holds a pick of loginOrFallback.
func isCallPick(step dbos.StepInfo) bool {
	text, ok := step.Output.(string)

	var choice loginChoice

	return ok && strings.HasPrefix(step.StepName, loginStepName+"#") && json.Unmarshal([]byte(text), &choice) == nil && choice.OfCall
}

// brokeThePromise reports whether the step holds the result of a run on a free fallback that reported a cost.
func brokeThePromise(step dbos.StepInfo) bool {
	text, ok := step.Output.(string)

	var out PhaseOutput

	return ok && step.StepName == getResultStep && json.Unmarshal([]byte(text), &out) == nil && out.PaidOnFree != nil
}
