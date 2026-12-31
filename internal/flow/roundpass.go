package flow

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"github.com/tobocop2/beehest/internal/ledger"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/workflow"
)

const (
	// roundPassKind and nextPassKind are the step kinds of the round_pass and next_pass builtins.
	roundPassKind = "round_pass"
	nextPassKind  = "next_pass"
	// passStepKind is the kind of the engine step that ends a pass of a round: it marks the pass done and starts the pass that next_pass asked for.
	passStepKind = "pass"
	passEndStep  = passStepKind + ":end"
	passMarker   = "-p"
	postedField  = "posted"
	// numberSuffix ends the name of the step that decides the slot of the pass that next_pass queues: <name>.number.
	numberSuffix = ".number"
)

// passIDForm reads the round and the pass of a pass run id, round-<key>-r<k>-p<n>. The key is the base of a round item and <name>:<base> of a stream item.
var passIDForm = regexp.MustCompile(`^round-.+-r([1-9][0-9]*)-p([1-9][0-9]*)$`)

// errNotARound is returned when a round builtin runs in an item that is no round item.
var errNotARound = errors.New("the item is no round item")

// errSecondNextPass is returned when a run asks for its next pass twice.
var errSecondNextPass = errors.New("next_pass runs once in a run")

// errNoSuchPass is returned when a dry run asks for a pass that the item cannot have.
var errNoSuchPass = errors.New("no such pass")

// runPass runs the round item of in as pass number of a new round, over a pass row that carries no state, under the id that the chain gives the pass, and returns the result.
// A dry run uses it to walk a pass after pass 0. The round is the open round of the key, or a new one.
func (e *Engine) runPass(in ItemInput, number int) error {
	id, err := e.seedPass(in.Item, number)
	if err != nil {
		return err
	}

	handle, err := e.launch(e.ctx, in.withGitFolder(e.deps.GitFolders, e.deps.Repository), dbos.WithWorkflowID(id))
	if err != nil {
		return fmt.Errorf("start pass %s: %w", id, err)
	}

	_, err = e.result(handle, in.Item)

	return err
}

// seedPass opens the round of the round item and writes the row of pass number with no carried state. It returns the id of the pass.
func (e *Engine) seedPass(item string, number int) (string, error) {
	base, _ := model.RoundKey(item) // CheckDryPass refused an item that is no round item

	round, err := e.ledger.BeginRound(e.ctx, base, buildVersion(e.version), stepListOf(e.version))
	if err != nil {
		return "", err
	}

	id := passID(base, round, number)

	return id, e.ledger.SetPass(e.ctx, ledger.Pass{Base: base, Round: round, Number: number, Run: id, State: ledger.PassState(runRunning)})
}

// passID names pass n of round k of a round key: round-<key>-r<k>-p<n>, the id of an item run of the round item. A second start of the same pass joins the first.
func passID(base string, round, pass int) string {
	return passPrefix + base + attemptMarker + strconv.Itoa(round) + passMarker + strconv.Itoa(pass)
}

// passOfRun returns the round and the pass of a pass run id. isPass is false for any other run id, and for a number too large for an int.
func passOfRun(id string) (round, pass int, isPass bool) {
	parts := passIDForm.FindStringSubmatch(id)
	if parts == nil {
		return 0, 0, false
	}

	round, roundErr := strconv.Atoi(parts[1])
	pass, passErr := strconv.Atoi(parts[2])

	return round, pass, roundErr == nil && passErr == nil
}

// passOfBase reports whether the id is the id of a pass of the round key, and not of a key whose name starts with it.
func passOfBase(base, id string) bool {
	round, pass, isPass := passOfRun(id)

	return isPass && id == passID(base, round, pass)
}

// passRead is what round_pass records: the round and the pass of the run, its id, the state that the pass before it carried, and the open runs of the round.
type passRead struct {
	Round   int            `json:"round"`
	Number  int            `json:"number"`
	ID      string         `json:"id"`
	Carried ledger.Carried `json:"carried"`
	Runs    []spawnedRun   `json:"runs"`
}

// roundBase returns the round key of the round item or stream item of the run, or errNotARound with the name of the builtin.
func (s *script) roundBase(builtin string) (string, error) {
	base, isRound := model.RoundKey(s.in.Item)
	if !isRound {
		return "", fmt.Errorf("%w: %s runs in a round item, and %s is none. Call it in the run of round/<base>, or of stream/<name>/<base> in a project with streams", errNotARound, builtin, s.in.Item)
	}

	return base, nil
}

// roundPass reads the pass of the run and the open runs of its round from the ledger in one recorded step. gather and first_of take the open runs as runs of this run.
func (s *script) roundPass(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (*starlarkstruct.Struct, error) {
	var label string

	if err := unpack(b, args, kwargs, map[string]any{nameKeyword: &label}); err != nil {
		return nil, err
	}

	base, err := s.roundBase(roundPassKind)
	if err != nil {
		return nil, err
	}

	read, err := countedStep(s, roundPassKind, label, func(c context.Context) (passRead, error) { return s.startPass(c, base) })
	if err != nil {
		return nil, err
	}

	s.adopt(read.Runs)

	return passValue(read), nil
}

// startPass reads the pass of the run. The first pass refuses a base branch that lacks a rule, so a round stops before its first item.
func (s *script) startPass(ctx context.Context, key string) (passRead, error) {
	read, err := s.e.readPass(ctx, key, workflowID(s.ctx))
	if err != nil || read.Number != 0 || s.e.deps.Rounds == nil {
		return read, err
	}

	_, base := model.SplitKey(key)
	again := fmt.Sprintf("run `beehest resume %s` and then `beehest run %s`", s.in.Item, s.in.Item)

	return read, s.e.deps.Rounds.BaseRules(ctx, s.in.Project, base, again)
}

// readPass reads the round of the run, the state that its pass carries and the running items of the round. A run that is no pass is pass 0 of the open round.
func (e *Engine) readPass(ctx context.Context, base, id string) (passRead, error) {
	read, err := e.passOf(ctx, base, id)
	if err != nil {
		return passRead{}, err
	}

	open, err := e.ledger.RunningItems(ctx, base, read.Round)
	for _, one := range open {
		read.Runs = append(read.Runs, spawnedRun{Item: one.Item, Run: one.Run})
	}

	return read, err
}

// passOf reads the round, the pass and the carried state of the run. A run that is no pass is pass 0 of the open round, and carries the state of the last pass of the round.
func (e *Engine) passOf(ctx context.Context, base, id string) (passRead, error) {
	round, number, isPass := passOfRun(id)
	if !isPass {
		open, err := e.ledger.BeginRound(ctx, base, buildVersion(e.version), stepListOf(e.version))
		if err != nil {
			return passRead{}, err
		}

		carried, err := e.lastCarried(ctx, base, open)

		return passRead{Round: open, ID: id, Carried: carried}, err
	}

	pass, err := e.ledger.PassOf(ctx, base, round, number)

	return passRead{Round: round, Number: number, ID: id, Carried: pass.Carried}, err
}

// lastCarried returns the state that the last pass of the round carries, so a later run of the round item, on any build, goes on from the record. A round with no pass carries nothing.
func (e *Engine) lastCarried(ctx context.Context, base string, round int) (ledger.Carried, error) {
	last, err := e.ledger.LastPass(ctx, base, round)
	if err != nil || last == 0 {
		return ledger.Carried{}, err
	}

	pass, err := e.ledger.PassOf(ctx, base, round, last)

	return pass.Carried, err
}

// adopt adds the open runs of the round that no spawn of this run returned to the runs of this run, so gather and first_of wait for them.
func (s *script) adopt(runs []spawnedRun) {
	for _, one := range runs {
		if !s.hasChild(one.Run) {
			s.spawned = append(s.spawned, one)
		}
	}
}

// hasChild reports whether a spawn of this run, or an earlier round_pass, returned the run.
func (s *script) hasChild(id string) bool {
	for _, one := range s.spawned {
		if one.Run == id {
			return true
		}
	}

	return false
}

// passValue makes the struct that round_pass returns.
func passValue(read passRead) *starlarkstruct.Struct {
	posted := make([]starlark.Value, len(read.Carried.Posted))
	for i, row := range read.Carried.Posted {
		posted[i] = starlark.String(row)
	}

	runs := make([]starlark.Value, len(read.Runs))
	for i, one := range read.Runs {
		runs[i] = runValue(one)
	}

	return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
		"round": starlark.MakeInt(read.Round), numberField: starlark.MakeInt(read.Number), "id": starlark.String(read.ID),
		heldField: starlark.String(read.Carried.Held), "seen": starlark.MakeInt(read.Carried.Seen), "acked": starlark.MakeInt(read.Carried.Acked),
		postedField: starlark.NewList(posted), runsField: starlark.NewList(runs),
	})
}

// nextPass records the next pass of the round with the state that it carries, in one recorded step. The engine starts that pass with its fixed id when this run ends with no error.
func (s *script) nextPass(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (*starlarkstruct.Struct, error) {
	carried, label, err := nextArgs(b, args, kwargs)
	if err != nil {
		return nil, err
	}

	base, err := s.nextBase()
	if err != nil {
		return nil, err
	}

	id, err := s.recordNext(base, label, carried)
	if err != nil {
		return nil, err
	}

	s.nextRun = id

	return nextValue(id), nil
}

// recordNext decides the slot of the next pass in its own step, then writes the row of that slot in the counted step of the call. A replay reads the slot from its record, so it writes the same row.
func (s *script) recordNext(base, label string, carried ledger.Carried) (string, error) {
	slot, err := runStep(s.e, s.ctx, s.nextName(nextPassKind, label)+numberSuffix, func(c context.Context) (passSlot, error) { return s.e.slotOfPass(c, base, workflowID(s.ctx)) })
	if err != nil {
		return "", err
	}

	return countedStep(s, nextPassKind, label, func(c context.Context) (string, error) { return s.e.queuePass(c, base, slot, carried) })
}

// nextBase returns the round key of the run, and refuses a run that is no round item run or that asked for a next pass already.
func (s *script) nextBase() (string, error) {
	base, err := s.roundBase(nextPassKind)
	if err != nil {
		return "", err
	}

	if s.nextRun != "" {
		return "", fmt.Errorf("%w, and this run asked for %s already", errSecondNextPass, s.nextRun)
	}

	return base, nil
}

// nextArgs reads the arguments of next_pass: the loop state that the next pass carries, and the name of the step.
func nextArgs(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (ledger.Carried, string, error) {
	var (
		carried ledger.Carried
		posted  starlark.Value = starlark.NewList(nil)
		label   string
	)

	if err := unpack(b, args, kwargs, map[string]any{heldField: &carried.Held, "seen": &carried.Seen, "acked": &carried.Acked, postedField: &posted, nameKeyword: &label}); err != nil {
		return ledger.Carried{}, "", err
	}

	words, err := workflow.Words(postedField, posted)
	carried.Posted = words

	return carried, label, err
}

// nextValue makes the struct that next_pass returns: the id of the next pass.
func nextValue(id string) *starlarkstruct.Struct {
	return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{"id": starlark.String(id)})
}

// passSlot is the round and the number of the pass that next_pass queues. The number step of the call records it.
type passSlot struct {
	Round  int `json:"round"`
	Number int `json:"number"`
}

// slotOfPass returns the slot after the pass of the run: the next number of the same round for a pass run, and the number after the last pass of the open round for a run that is no pass. It writes no pass row.
func (e *Engine) slotOfPass(ctx context.Context, base, self string) (passSlot, error) {
	round, number, isPass := passOfRun(self)
	if isPass {
		return passSlot{Round: round, Number: number + 1}, nil
	}

	round, err := e.ledger.BeginRound(ctx, base, buildVersion(e.version), stepListOf(e.version))
	if err != nil {
		return passSlot{}, err
	}

	last, err := e.ledger.LastPass(ctx, base, round)

	return passSlot{Round: round, Number: last + 1}, err
}

// queuePass writes the row of the pass of the slot, running, with the state that it carries, and returns its id. A second write of the same slot replaces the row.
func (e *Engine) queuePass(ctx context.Context, base string, slot passSlot, carried ledger.Carried) (string, error) {
	id := passID(base, slot.Round, slot.Number)

	return id, e.ledger.SetPass(ctx, ledger.Pass{Base: base, Round: slot.Round, Number: slot.Number, Run: id, State: ledger.PassState(runRunning), Carried: carried})
}

// endPass ends a run of a round in one recorded step that marks a pass run done and starts the pass that next_pass asked for; a run that is no pass and asked for none records nothing.
func (e *Engine) endPass(ctx dbos.Context, in ItemInput, next string, ran *HostRun) error {
	round, number, isPass := passOfRun(workflowID(ctx))
	if !isPass && next == "" {
		return nil
	}

	_, err := runStep(e, ctx, passEndStep, func(c context.Context) (struct{}, error) {
		if err := e.handOverHost(c, in, round, number, next, ran); err != nil {
			return struct{}{}, err
		}

		return struct{}{}, e.chainPass(c, in, round, number, next)
	})
	if err != nil {
		return fmt.Errorf("end the pass of %s: %w", in.Item, err)
	}

	return nil
}

// chainPass marks pass number of the round done when the run is a pass, then starts the pass next as an item run under its fixed id, which DBOS keeps to one run; a dry engine starts none.
func (e *Engine) chainPass(ctx context.Context, in ItemInput, round, number int, next string) error {
	base, _ := model.RoundKey(in.Item) // only the run of a round item reaches next_pass

	if number > 0 {
		if err := e.ledger.SetPassState(ctx, base, round, number, ledger.PassState(runDone)); err != nil {
			return err
		}
	}

	if next == "" || e.walksOneRun {
		return nil
	}

	in.Parent, in.Depth = "", 0

	if _, err := e.launch(e.ctx, in.withGitFolder(e.deps.GitFolders, e.deps.Repository), dbos.WithWorkflowID(next)); err != nil {
		return fmt.Errorf("start pass %s: %w", next, err)
	}

	return nil
}

// passDefs lists the builtins that read and chain the passes of a round.
func passDefs() []builtinDef {
	return []builtinDef{
		{name: roundPassKind, call: structOf((*script).roundPass)},
		{name: nextPassKind, call: structOf((*script).nextPass)},
	}
}

// structOf makes the call of a builtin that returns a struct, so a refused call returns no value at all.
func structOf(call func(*script, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (*starlarkstruct.Struct, error)) scriptCall {
	return func(s *script, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		value, err := call(s, b, args, kwargs)
		if err != nil {
			return nil, err
		}

		return value, nil
	}
}
