package flow

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	starjson "go.starlark.net/lib/json"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/workflow"
)

// stepResult is what a builtin records in its DBOS step. Outputs become the fields of the struct the builtin returns.
// Note carries text that a later part of the same builtin reads on replay. Stopped is set by a command whose code is in its stop_on_rc.
type stepResult struct {
	Outputs map[string]any `json:"outputs,omitempty"`
	Note    string         `json:"note,omitempty"`
	// Final is true for a Note that a new try of the agent cannot cure, so the step fails with no other try.
	Final   bool     `json:"final,omitempty"`
	Stopped *Stopped `json:"stopped,omitempty"`
	// Again is true for a try of a command call that asks for another try.
	Again bool `json:"again,omitempty"`

	// Class is the slot class of a command call that names one. The step view finds the module that reads the fields of the line by it.
	Class string `json:"class,omitempty"`

	// At is the commit that the program of a command call ran at. It is empty for a call that names none.
	At string `json:"at,omitempty"`

	// ForeignHost is the cluster that a read which found the item foreign pinned the run to. The run builds only there and on other credential-free clusters.
	ForeignHost string `json:"foreign_host,omitempty"`

	// Replaced is the lease of a push: the head that the push replaced on its branch. It is empty for a push that named none.
	Replaced string `json:"replaced,omitempty"`

	// run is the id of the agent run that the result of an agent call comes from. No record holds it.
	run string
}

// UnmarshalJSON reads a recorded step with each number kept as a json.Number, so that a replay holds the digits and the int or float kind
// that the first run recorded. A plain decode would turn every number into a float64.
func (r *stepResult) UnmarshalJSON(data []byte) error {
	type plain stepResult

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()

	var decoded plain

	if err := decoder.Decode(&decoded); err != nil {
		return fmt.Errorf("decode a recorded step: %w", err)
	}

	*r = stepResult(decoded)

	return nil
}

// script is the state of one run of a workflow file. The thread of the run calls its builtins one at a time on the workflow goroutine.
type script struct {
	e     *Engine
	ctx   dbos.Context
	in    ItemInput
	login string
	// waited is the wait for a usage cap that the last line of the log names, so that one wait is one line.
	waited model.UsageWait
	// treeStart is the commit that the recorded step made the worktree of a round item at. A step that finds the worktree removed makes it again there.
	// It is empty for any other item.
	treeStart string
	// identity is the identity of the clone that the first render step of the run recorded, so a setting that a later step finds does not change it.
	identity *agent.GitIdentity
	// severity is the severity that the tracker gave the item, from the recorded fields of the run. It sets the place of the gates and the agent steps of the run in their queues.
	severity model.Severity

	// sources are the pinned files of the run. spawn asks them whether its entry is a function of the workflow file.
	sources *workflow.Sources

	// sessions maps each session that a call with a fallback made or resumed in this run to the runner that holds it.
	sessions map[string]sessionOwner

	// at is the moment to which the waits of this run moved its clock. It is zero until the first one, and always in a run whose clock has no Start.
	at time.Time

	// keptAgents is what the resumes of the run kept of its ended agent runs.
	keptAgents endedAgents
	// children opens the children of a resumed run again.
	children *childOpener
	// takenAgents holds the ids of the agent runs that the calls of this run had so far.
	takenAgents []string
	// past is what the store held of the run when the walk made its first agent call. It is nil until then, see pastOf.
	past *runPast
	// fileChanged is true for a run that goes on with a workflow file that its author changed after the start.
	fileChanged bool
	// thread is the thread of the builtin that runs now, and places counts the agent calls of each place in this walk, see nextPlace.
	thread *starlark.Thread
	places map[callPlace]int

	// counts holds the number of calls so far of each builtin, which numbers its steps.
	counts map[string]int
	// kinds is the table of step kinds that name accepts. It is nil, and so the table of the registry of the engine, unless a test sets it.
	kinds []string

	// leases holds the leases that this run holds now, each with the id of its holder. A take of a lease in it is refused, and so is a release of a lease not in it.
	leases map[string]string

	// batches holds the names of the merge calls of this run, so that a name is never used twice.
	batches map[string]bool

	// gates holds the gate calls that this run recorded, by step name. A merge with `member` trusts a gate only when it finds it here.
	gates map[string]gateRecord

	// patches holds the names of the patched calls of this run, so that a name is never used twice.
	patches map[string]bool

	// undos are the finished writes of this run that name an undo, in the order of the writes. A failed run runs them in reverse.
	undos []undoStep

	// stopped is the command that ended the item on a code of its stop_on_rc.
	stopped *Stopped

	// value is the JSON text that the entry function of a run that spawn started returned.
	value json.RawMessage

	// spawned holds the runs that the spawn calls of this run returned, started or reused. gather accepts only these.
	spawned []spawnedRun
	// taken holds the run ids that first_of returned in this run, so a later call does not return the same run again. The first_of steps are recorded, so a replay rebuilds it.
	taken []string

	// keys holds the keys that publish set in this run, in the order of their first use. The output of each publish step holds the list, so a replay rebuilds it.
	keys []string
	// messages holds the numbers of the messages that the recorded steps of this run took from its inbox, so a later take passes over them. A replay fills it again from the records.
	messages map[int64]bool

	// retried maps the id of a run that spawn returned to the latest attempt that gather started for it. The plan of each start again is a recorded step,
	// so a replay builds the same map, and a later gather of the same run waits on that attempt with the retries it has left.
	retried map[string]lastAttempt

	// hostStarted is true once a host_up call of this run launched the host. host_teardown stops no other host.
	hostStarted bool

	// gateStarted is the cluster that a gate of this run started when host_up had left it for the first gate. It counts as a start of this run for host_teardown.
	gateStarted string

	// hostAsked is true once a host_up call of this run answered, whether it launched the host or not.
	hostAsked bool

	// mainErr is the error that the main function of the run ended with, set before finish runs. A run with no error leaves it nil.
	mainErr error

	// stopRefused is true once host_teardown refused to stop the host because the chain goes on, and refusedCluster is the cluster that the call named.
	// finishFailed is true once finish ended in error: the chain then goes on no more.
	stopRefused    bool
	refusedCluster string
	finishFailed   bool

	// hostChosen is the cluster that host_up recorded. host_teardown stops that cluster when the call names none.
	hostChosen string

	// foreignHost is the credential-free cluster that a run holding a foreign item is pinned to, and empty for an own item.
	// The origin step and the reads that found the item foreign record it, so a replay rebuilds it.
	foreignHost string

	// fetched are the heads that the pr_fetch calls of this run returned. An agent call reads only one of these with at. The calls are recorded steps, so a replay rebuilds it.
	fetched []string

	// nextRun is the id of the pass that next_pass recorded. The engine starts it when the run ends with no error.
	nextRun string
}

// name returns the name of the DBOS step of one call: `<builtin>:<label>#<n>`, or `<builtin>#<n>` for a call with no label.
// The count is the position of the call among the calls of that builtin, so a replay that makes the same calls gets the same names.
func (s *script) name(builtin, label string) (string, error) {
	kinds := s.kinds
	if kinds == nil {
		kinds = s.e.registry.Kinds()
	}

	if err := checkStepKind(kinds, builtin); err != nil {
		return "", err
	}

	return s.countedName(builtin, label), nil
}

// countedStep runs fn as the step of the next call of a step kind. The kind must be in the table of step kinds.
func countedStep[T any](s *script, kind, label string, fn func(context.Context) (T, error)) (T, error) { //nolint:ireturn // the step returns the caller's own type
	name, err := s.name(kind, label)
	if err != nil {
		var zero T

		return zero, err
	}

	return runStep(s.e, s.ctx, name, fn)
}

func (s *script) countedName(builtin, label string) string {
	name := s.nextName(builtin, label)
	s.counts[builtin]++

	return name
}

// nextName is the name that the next call of builtin with label records, `<builtin>:<label>#<n>`. It counts nothing.
func (s *script) nextName(builtin, label string) string {
	return stepPrefix(builtin, label) + strconv.Itoa(s.counts[builtin]+1)
}

// stepPrefix starts the name of every step of a call of builtin with label: `<builtin>:<label>#`, or `<builtin>#` for a call with no label.
func stepPrefix(builtin, label string) string {
	if label != "" {
		builtin += ":" + label
	}

	return builtin + "#"
}

// durable runs one call of a builtin as a recorded DBOS step named `<builtin>:<label>#<n>` and returns the struct of the outputs it recorded.
// fn gets the step name. A step that carries a stop unwinds the run instead.
func (s *script) durable(builtin, label string, fn func(ctx context.Context, name string) (stepResult, error)) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	return s.durableWith(builtin, label, nil, fn)
}

// durableWith is durable for a builtin that gained result fields after its first records. A record that lacks a field reads it as the zero in zeros,
// so a run that an older build recorded replays under a file that reads the new field.
func (s *script) durableWith(builtin, label string, zeros map[string]any, fn func(ctx context.Context, name string) (stepResult, error)) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	fields, err := s.durableFields(builtin, label, zeros, fn)
	if err != nil {
		return nil, err
	}

	return starlarkstruct.FromStringDict(starlarkstruct.Default, fields), nil
}

// durableFields runs a recorded step and returns the Starlark value of each output field, by name.
func (s *script) durableFields(builtin, label string, zeros map[string]any, fn func(ctx context.Context, name string) (stepResult, error)) (starlark.StringDict, error) {
	outputs, err := s.durableOutputs(builtin, label, zeros, fn)
	if err != nil {
		return nil, err
	}

	return fields(outputs)
}

// durableOutputs runs a recorded step and returns its outputs, with a zero for each field the record lacks.
func (s *script) durableOutputs(builtin, label string, zeros map[string]any, fn func(ctx context.Context, name string) (stepResult, error), opts ...dbos.StepOption) (map[string]any, error) {
	name, err := s.name(builtin, label)
	if err != nil {
		return nil, err
	}

	done, err := runStep(s.e, s.ctx, name, func(ctx context.Context) (stepResult, error) { return fn(ctx, name) }, opts...)
	if err != nil {
		return nil, err
	}

	s.pinTo(done.ForeignHost)

	if done.Stopped != nil {
		s.stopped = done.Stopped

		return nil, errStopped
	}

	return withZeros(done.Outputs, zeros), nil
}

// result makes the struct that a builtin returns from the outputs it recorded.
func result(outputs map[string]any) (*starlarkstruct.Struct, error) {
	dict, err := fields(outputs)
	if err != nil {
		return nil, err
	}

	return starlarkstruct.FromStringDict(starlarkstruct.Default, dict), nil
}

// fields converts each recorded output to a Starlark value.
func fields(outputs map[string]any) (starlark.StringDict, error) {
	dict := starlark.StringDict{}

	for name, v := range outputs {
		value, err := toStarlark(v)
		if err != nil {
			return nil, fmt.Errorf("output %q: %w", name, err)
		}

		dict[name] = value
	}

	return dict, nil
}

// toStarlark converts a recorded value through its JSON text with the decoder of the Starlark JSON library. A first run holds a Go int and
// a replay holds a json.Number from the record. Both give the same Starlark int, and a dict keeps the key order of the text, which is sorted.
func toStarlark(v any) (starlark.Value, error) { //nolint:ireturn // the value is any of the Starlark types
	data, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("a workflow file cannot hold this value: %w", err)
	}

	return starlark.Call(&starlark.Thread{Name: "json"}, starjson.Module.Members["decode"], starlark.Tuple{starlark.String(data)}, nil)
}
