package flow

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/roundcut"
	"github.com/tobocop2/beehest/internal/roundintegration"
	"github.com/tobocop2/beehest/internal/roundsync"
	"github.com/tobocop2/beehest/internal/takeover"
	"github.com/tobocop2/beehest/internal/workflow"
)

// The step kinds and keywords of the builtins that write the forge for a round.
const (
	roundSyncKind        = "round_sync"
	roundLandKind        = "round_land"
	roundCutKind         = "round_cut"
	roundIntegrationKind = "integration_pull"
	prTakeKind           = "pr_take"

	trunkKeyword   = "trunk"
	prKeyword      = "pr"
	baseTipKeyword = "base_tip"

	// refusedRC is the exit code of a refusal of a round tool, which ends the item.
	refusedRC = 2
)

var errNoRounds = &absentError{message: "this build cannot write the forge for a round. Use a build that sets the round writer", step: "write the forge for a round"}

// TakeRequest is one take step: the pull request, the login that takes it, the idle time and the grace period, and the step.
type TakeRequest struct {
	Request takeover.Request
	Me      string
	Idle    time.Duration
	Grace   time.Duration
	Now     time.Time
}

// rounds runs the forge writes of the round tools as the writer role of the project. Each call acts on the forge of the project and returns what the tool printed as data.
// Every method needs the claim of the run, which runWrites checks before it calls.
type rounds interface {
	// BaseRules refuses a base branch that lacks a rule that a merge of the project needs. again says what to do once the rule is there.
	BaseRules(ctx context.Context, project, base, again string) error
	// Sync merges the trunk into a sync branch of the round branch and opens the sync pull request.
	Sync(ctx context.Context, project string, req roundsync.Request) (roundsync.Result, error)
	// Land merges the sync pull request pinned to the head that the gate ran on.
	Land(ctx context.Context, project string, req roundsync.LandRequest) (roundsync.Result, error)
	// Cut makes the next round branch and moves the open pull requests to it. A refusal is a Result with the stop Refused.
	Cut(ctx context.Context, project string, req roundcut.Request) (roundcut.Result, error)
	// Integrate finds or opens the integration pull request and writes its body.
	Integrate(ctx context.Context, project string, req roundintegration.Request) (roundintegration.Result, error)
	// Take runs the notice or the take of a pull request of somebody else. The run holds the claim, so the take reads and writes none.
	Take(ctx context.Context, project string, req TakeRequest) (takeover.Result, error)
}

// roundOps returns the round writer of the engine, or the error of a build that sets none.
func (s *script) roundOps() (rounds, error) { //nolint:ireturn // the build sets the round writer as its interface
	if s.e.deps.Rounds == nil {
		return nil, errNoRounds
	}

	return s.e.deps.Rounds, nil
}

// Sync writes through the claim of the run.
func (w runWrites) Sync(ctx context.Context, project string, req roundsync.Request) (result roundsync.Result, err error) {
	err = claimedCall(ctx, w.trusted, func(c context.Context) error {
		result, err = w.e.deps.Rounds.Sync(c, project, req)

		return err
	})

	return result, err
}

// Land writes through the claim of the run.
func (w runWrites) Land(ctx context.Context, project string, req roundsync.LandRequest) (result roundsync.Result, err error) {
	err = claimedCall(ctx, w.trusted, func(c context.Context) error {
		result, err = w.e.deps.Rounds.Land(c, project, req)

		return err
	})

	return result, err
}

// Cut writes through the claim of the run.
func (w runWrites) Cut(ctx context.Context, project string, req roundcut.Request) (result roundcut.Result, err error) {
	err = claimedCall(ctx, w.trusted, func(c context.Context) error {
		result, err = w.e.deps.Rounds.Cut(c, project, req)

		return err
	})

	return result, err
}

// Integrate writes through the claim of the run.
func (w runWrites) Integrate(ctx context.Context, project string, req roundintegration.Request) (result roundintegration.Result, err error) {
	err = claimedCall(ctx, w.trusted, func(c context.Context) error {
		result, err = w.e.deps.Rounds.Integrate(c, project, req)

		return err
	})

	return result, err
}

// Take writes through the claim of the run. It refuses a pull request that another open run holds by a take.
func (w runWrites) Take(ctx context.Context, project string, req TakeRequest) (result takeover.Result, err error) {
	err = claimedCall(ctx, w.trusted, func(c context.Context) error {
		if refused, held := w.takeHeld(c, project, req); held {
			result = refused

			return nil
		}

		result, err = w.e.deps.Rounds.Take(c, project, req)

		return err
	})

	return result, err
}

// syncOutputs are the fields of round_sync and round_land: the state first, then each field that the state sets, as the empty text or 0 when it does not.
func syncOutputs(r roundsync.Result) map[string]any {
	return map[string]any{
		stateField: string(r.State), "branch": r.Branch, "source": r.Source, numberField: r.PR, headKeyword: r.Head, baseTipKeyword: r.BaseTip, "reason": r.Reason,
	}
}

// roundSync merges the trunk into the round branch through a sync branch and a draft pull request, and returns the state of the sync.
func (s *script) roundSync(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	var req roundsync.Request

	var label string

	err := unpack(b, args, kwargs, map[string]any{baseKeyword: &req.Base, trunkKeyword: &req.Trunk, nameKeyword: &label})
	if err != nil {
		return nil, err
	}

	if _, err = s.roundOps(); err != nil {
		return nil, err
	}

	return s.durable(roundSyncKind, label, func(ctx context.Context, name string) (stepResult, error) {
		result, err := s.writes().Sync(ctx, s.in.Project, req)

		return s.ended(ctx, name, stepResult{Outputs: syncOutputs(result)}, err)
	})
}

// roundLand lands the sync pull request pinned to the gated head and the recorded base tip, and posts the status of its gate on that head.
// The landing posts the review status itself when a person answered wait(name = "approve-sync-<pr>") or a trusted reviewer approved the head.
func (s *script) roundLand(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	call, label, err := landOf(b, args, kwargs)
	if err != nil {
		return nil, err
	}

	if _, err = s.roundOps(); err != nil {
		return nil, err
	}

	req, err := s.landRequest(call)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", b.Name(), err)
	}

	return s.durable(roundLandKind, label, func(ctx context.Context, name string) (stepResult, error) {
		result, err := s.writes().Land(ctx, s.in.Project, req)

		return s.ended(ctx, name, stepResult{Outputs: syncOutputs(result)}, err)
	})
}

// landRequest completes the request of a landing with the status of its gate and the logins that answered the approval wait of the sync pull request.
func (s *script) landRequest(call landCall) (roundsync.LandRequest, error) {
	req := call.req

	var err error
	if req.Statuses, err = s.landStatuses(call); err != nil {
		return req, err
	}

	req.Answered, err = s.approvedByAnswer(approveSyncPrefix+strconv.Itoa(req.PR), req.Head)

	return req, err
}

// landCall is a round_land call: the landing and the gate that ran on its head.
type landCall struct {
	req  roundsync.LandRequest
	gate starlark.Value
}

// landOf reads the landing that a round_land call names. The pull request must be a number above 0.
func landOf(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (call landCall, label string, err error) {
	req := &call.req

	err = unpack(b, args, kwargs, map[string]any{
		prKeyword: &req.PR, headKeyword: &req.Head, baseTipKeyword: &req.BaseTip, kindGate: &call.gate, nameKeyword: &label,
	})
	if err != nil {
		return call, label, err
	}

	return call, label, aboveZero(b.Name(), prKeyword, req.PR)
}

// landStatuses are the statuses that a landing posts on its head: beehest/gate from a gate of this run that passed on that head. A call with no gate posts none.
func (s *script) landStatuses(call landCall) ([]model.CommitStatus, error) {
	if !given(call.gate) {
		return nil, nil
	}

	record, step, err := s.recordedGate(call.gate)
	if err != nil {
		return nil, err
	}

	if !record.green() || record.Head != call.req.Head {
		return nil, fmt.Errorf("the gate of the step %s did not pass on the head %s, so the landing posts no status and merges nothing. Gate the head that the landing merges", step, call.req.Head)
	}

	return []model.CommitStatus{{SHA: call.req.Head, Context: model.ContextGate, State: model.StatusSuccess, Description: model.GatePassedDescription(record.Key)}}, nil
}

// roundCut cuts the next round branch. The step records a refusal of the cut as data, and the workflow decides what it does.
func (s *script) roundCut(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	var req roundcut.Request

	var next, label string

	err := unpack(b, args, kwargs, map[string]any{"old": &req.Cut.OldBase, "new": &next, prKeyword: &req.Cut.OldPR, trunkKeyword: &req.Cut.Trunk, nameKeyword: &label})
	if err != nil {
		return nil, err
	}

	if err = cutArguments(b.Name(), req.Cut.OldBase, next, req.Cut.OldPR); err != nil {
		return nil, err
	}

	if _, err = s.roundOps(); err != nil {
		return nil, err
	}

	req.Cut.NewBase, req.Cut.Roman = next, next[strings.LastIndex(next, "-")+1:]

	return s.durable(roundCutKind, label, s.cutWrite(req))
}

// aboveZero refuses a number that is not above 0. The error names the builtin and the keyword.
func aboveZero(builtin, keyword string, number int) error {
	if number <= 0 {
		return fmt.Errorf("%s: %s must be a number above 0, got %d", builtin, keyword, number)
	}

	return nil
}

// cutArguments refuses a cut that names no old branch, a new branch with no Roman numeral after its last dash, or no pull request.
func cutArguments(builtin, old, next string, pr int) error {
	switch {
	case old == "":
		return fmt.Errorf("%s: old must name the old round branch, got an empty text", builtin)
	case next[strings.LastIndex(next, "-")+1:] == "":
		return fmt.Errorf("%s: new must end in a Roman numeral after a dash, such as round-ii, got %q", builtin, next)
	}

	return aboveZero(builtin, prKeyword, pr)
}

// cutWrite is the recorded write of a cut.
func (s *script) cutWrite(req roundcut.Request) func(context.Context, string) (stepResult, error) {
	return func(ctx context.Context, name string) (stepResult, error) {
		result, err := s.writes().Cut(ctx, s.in.Project, req)
		recorded := stepResult{Outputs: map[string]any{"lines": nonNil(result.Lines)}}

		if result.Stop == roundcut.Refused {
			recorded.Stopped = refusedStop(name, result.Lines)
		}

		return s.ended(ctx, name, recorded, err)
	}
}

// ended turns the error of a forge write into the end of the item, with the error as the lines of the step, as a tool that exits on code 2 does.
// The end of the claim or of the run is no answer of the forge: it stays an error and fails the run.
func (s *script) ended(ctx context.Context, name string, recorded stepResult, err error) (stepResult, error) {
	if err == nil {
		return recorded, nil
	}

	if errors.Is(err, errClaimLost) || errors.Is(err, context.Canceled) || ctx.Err() != nil {
		return recorded, err
	}

	recorded.Stopped = refusedStop(name, []string{s.e.redact(err.Error())})

	return recorded, nil
}

// refusedStop is the stop of a step that the tool refused: it ends the item with the lines of the refusal, as a command that ends on exit code 2 does.
func refusedStop(name string, lines []string) *Stopped {
	return &Stopped{Step: name, RC: refusedRC, Output: strings.Join(lines, "\n")}
}

// nonNil returns lines, or an empty list for none, so the recorded field is a list and never null.
func nonNil(lines []string) []string {
	if lines == nil {
		return []string{}
	}

	return lines
}

// roundIntegration finds or opens the integration pull request of the round and writes its body from the pull requests merged into the round branch.
func (s *script) roundIntegration(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	var req roundintegration.Request

	var label, failure string

	forbid, err := unpackPosting(b, args, kwargs, map[string]any{baseKeyword: &req.Base, "into": &req.Into, prKeyword: &req.PR, titleKeyword: &req.Title, failureKeyword: &failure, nameKeyword: &label})
	if err != nil {
		return nil, err
	}

	if _, err = s.roundOps(); err != nil {
		return nil, err
	}

	req.Forbid = forbid

	return s.durableWith(roundIntegrationKind, label, map[string]any{errorField: ""}, s.integrationStep(req, failure))
}

// integrationStep is the body of an integration_pull step. With failure "return", a write that the forge refuses is the field error of the result and stops nothing.
func (s *script) integrationStep(req roundintegration.Request, failure string) func(context.Context, string) (stepResult, error) {
	return func(ctx context.Context, name string) (stepResult, error) {
		result, err := s.integrate(ctx, req)

		recorded, err := s.ended(ctx, name, stepResult{Outputs: integrationOutputs(result.PR, result.State, "")}, err)
		if recorded.Stopped != nil && failure == string(workflow.FailureReturn) {
			return stepResult{Outputs: integrationOutputs(0, "", recorded.Stopped.Output)}, nil
		}

		return recorded, err
	}
}

// integrate finds or opens the integration pull request. In a round item, a request with no number takes the one that the round recorded,
// a round with none takes an open one only, because a merged one is of an earlier round on the branch, and the round records the result.
func (s *script) integrate(ctx context.Context, req roundintegration.Request) (roundintegration.Result, error) {
	base, isRound := model.RoundKey(s.in.Item)
	if !isRound {
		return s.writes().Integrate(ctx, s.in.Project, req)
	}

	round, req, err := s.roundRequest(ctx, base, req)
	if err != nil {
		return roundintegration.Result{}, err
	}

	result, err := s.writes().Integrate(ctx, s.in.Project, req)
	if err != nil {
		return result, err
	}

	return result, s.e.ledger.SetIntegrationPR(ctx, base, round, result.PR)
}

// roundRequest opens or reads the round of the base. A request with no number takes the pull request that the round recorded, or an open one only when the round has none.
func (s *script) roundRequest(ctx context.Context, base string, req roundintegration.Request) (int, roundintegration.Request, error) {
	round, err := s.e.ledger.BeginRound(ctx, base, buildVersion(s.e.version), stepListOf(s.e.version))
	if err != nil || req.PR != 0 {
		return round, req, err
	}

	req.PR, err = s.e.ledger.IntegrationPR(ctx, base, round)
	req.OpenOnly = req.PR == 0

	return round, req, err
}

// prTake posts the notice for a pull request of somebody else, or takes it after the grace period. The result holds the code of the step and the lines that it showed.
func (s *script) prTake(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	req, label, err := s.takeOf(b, args, kwargs)
	if err != nil {
		return nil, err
	}

	if _, err = s.roundOps(); err != nil {
		return nil, err
	}

	return s.durableWith(prTakeKind, label, map[string]any{prKeyword: 0}, s.takeWrite(req))
}

// takeOf reads the take that a pr_take call names.
func (s *script) takeOf(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (req TakeRequest, label string, err error) {
	var idle, grace, step string

	err = unpack(b, args, kwargs, map[string]any{
		prKeyword: &req.Request.PR, "me": &req.Me, "idle": &idle, "grace": &grace, stepField: &step, nameKeyword: &label,
	})
	if err != nil {
		return req, label, err
	}

	if err = takeArguments(b.Name(), req.Request.PR, step); err != nil {
		return req, label, err
	}

	if req.Idle, req.Grace, err = hoursOf(idle, grace); err != nil {
		return req, label, err
	}

	req.Request.Mode, req.Now = takeover.Mode(step), s.reading()

	return req, label, nil
}

// takeArguments refuses a take with no pull request above 0 and a step that is not one of the steps of pr_take.
func takeArguments(builtin string, pr int, step string) error {
	if !slices.Contains(workflow.TakeSteps(), step) {
		return fmt.Errorf("%s: step must be one of %s, got %q", builtin, strings.Join(workflow.TakeSteps(), ", "), step)
	}

	return aboveZero(builtin, prKeyword, pr)
}

// takeWrite is the recorded write of a take: a refusal of a rule or a guard ends the item with the lines of the step.
func (s *script) takeWrite(req TakeRequest) func(context.Context, string) (stepResult, error) {
	return func(ctx context.Context, name string) (stepResult, error) {
		result, err := s.writes().Take(ctx, s.in.Project, req)
		recorded := stepResult{Outputs: map[string]any{codeField: result.Code, "lines": nonNil(result.Lines), prKeyword: req.Request.PR}}

		if result.Code != 0 {
			recorded.Stopped = refusedStop(name, result.Lines)
		}

		return s.ended(ctx, name, recorded, err)
	}
}

// hoursOf reads the idle time and the grace period, each a number of hours.
func hoursOf(idle, grace string) (idleTime, graceTime time.Duration, err error) {
	idleTime, err = hours("idle", idle)
	if err != nil {
		return 0, 0, err
	}

	graceTime, err = hours("grace", grace)

	return idleTime, graceTime, err
}

// hours reads a number of hours of one keyword. A value that is not a number of hours above 0 is an error.
func hours(keyword, text string) (time.Duration, error) {
	value, err := strconv.ParseFloat(text, 64)
	if err != nil || value < 0 {
		return 0, fmt.Errorf("%s must be a number of hours, such as 24: got %q", keyword, text)
	}

	return time.Duration(value * float64(time.Hour)), nil
}

// roundDefs lists the builtins that write the forge for a round. The engine refuses a call of one of them in a project with no repository.
func roundDefs() []builtinDef {
	return []builtinDef{
		{name: prTakeKind, call: (*script).prTake, repository: true},
		{name: roundCutKind, call: (*script).roundCut, repository: true},
		{name: roundIntegrationKind, call: (*script).roundIntegration, repository: true},
		{name: roundLandKind, call: (*script).roundLand, repository: true},
		{name: roundSyncKind, call: (*script).roundSync, repository: true},
	}
}
