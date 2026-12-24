package flow

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/tobocop2/dbos-transact-golang/dbos"
	"go.starlark.net/starlark"
)

// The step kind and the builtin name of earlier_reads, its keywords and its result field. waitStepKind is the kind of the steps of wait, which earlier_reads reads beside pr_closing.
const (
	earlierReadsKind = "earlier_reads"
	waitStepKind     = "wait"
	kindKeyword      = "kind"
	ownRunKeyword    = "own_run"
	readsField       = "reads"
)

// waitRead is what a wait step recorded, as earlier_reads gives it back: the answer, which is empty when the wait timed out.
// Answers and Verified hold the text and the forge proof of each listed person, and TimedOut says that the wait ended with no full answer.
type waitRead struct {
	Answer   string                `json:"answer"`
	Answers  map[string]string     `json:"answers"`
	Verified map[string]forgeProof `json:"verified"`
	TimedOut bool                  `json:"timed_out"`
}

// askedRead is a wait as earlier_reads gives it back: what the wait recorded, and the title and the body of the item that its run read before the question.
// The text is empty for a run that recorded none. A caller compares it with the item of today before it takes the answer again.
type askedRead struct {
	waitRead

	Title string `json:"title"`
	Body  string `json:"body"`
}

// stepReader collects the reads of one step kind from the recorded steps of the runs with the ids. It gives a list of the typed reads of that kind.
type stepReader func(ctx dbos.Context, ids []string, prefix string) (any, error)

// earlierReaders maps each step kind that earlier_reads reads to the function that reads it.
func earlierReaders() map[string]stepReader {
	return map[string]stepReader{prClosingKind: readerOf[closingRead], waitStepKind: askedReads}
}

// readerOf is the stepReader of the reads of type T.
func readerOf[T any](ctx dbos.Context, ids []string, prefix string) (any, error) {
	return collect[T](ctx, ids, prefix)
}

// askedReads is the stepReader of wait. It adds the title and the body from the step item, which each run records before its first call.
func askedReads(ctx dbos.Context, ids []string, prefix string) (any, error) {
	return collectRuns(ctx, ids, func(steps []dbos.StepInfo) []askedRead {
		reads := readsOf[askedRead](steps, prefix)
		title, body := askedText(steps)

		for i := range reads {
			reads[i].Title, reads[i].Body = title, body
		}

		return reads
	})
}

// askedText is the title and the body of the item in the recorded steps of a run, or two empty texts when the run recorded no item.
func askedText(steps []dbos.StepInfo) (title, body string) {
	at := slices.IndexFunc(steps, func(step dbos.StepInfo) bool { return step.StepName == itemName })
	if at < 0 {
		return "", ""
	}

	var item struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}

	text, isText := steps[at].Output.(string)
	if !isText || json.Unmarshal([]byte(text), &item) != nil {
		return "", ""
	}

	return item.Title, item.Body
}

// earlierReadsArgs are the arguments of an earlier_reads call. A keyword that the call leaves out holds its default.
type earlierReadsArgs struct {
	kind, name, item string
	own              bool
}

// earlierReadsCall unpacks the arguments of the earlier_reads builtin.
func earlierReadsCall(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (earlierReadsArgs, error) {
	var call earlierReadsArgs

	err := unpack(b, args, kwargs, map[string]any{kindKeyword: &call.kind, nameKeyword: &call.name, itemKeyword: &call.item, ownRunKeyword: &call.own})

	return call, err
}

// earlierReads gives the reads that the recorded steps of a kind and a name made in the other runs of the item, in one recorded step.
// The newest run comes first, and the newest step of a run comes first in that run. With own_run the steps of this run that come before the call come first of all.
// A step that failed and a record that cannot be read are left out. The item is the item of the run when the call names none. A replay returns the first read.
func (s *script) earlierReads(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	call, argsErr := earlierReadsCall(b, args, kwargs)
	if argsErr != nil {
		return nil, argsErr
	}

	if _, known := earlierReaders()[call.kind]; !known {
		return nil, fmt.Errorf("%s cannot read steps of kind %q. Use one of: %s", b.Name(), call.kind, strings.Join(slices.Sorted(maps.Keys(earlierReaders())), ", "))
	}

	return s.durable(earlierReadsKind, call.name, func(context.Context, string) (stepResult, error) {
		reads, err := s.readEarlier(call.kind, call.name, cmp.Or(call.item, s.in.Item), call.own)

		return stepResult{Outputs: earlierReadsOutputs(reads)}, err
	})
}

// earlierReadsOutputs are the fields of earlier_reads: the typed reads of the kind, newest first.
func earlierReadsOutputs(reads any) map[string]any { return map[string]any{readsField: reads} }

// readEarlier reads the steps of the kind and the name in the runs of the item. The kind is one of earlierReaders.
func (s *script) readEarlier(kind, name, item string, own bool) (any, error) {
	ids, err := s.runIDs(item, own)
	if err != nil {
		return nil, err
	}

	return earlierReaders()[kind](s.e.ctx, ids, stepPrefix(kind, name))
}

// runIDs lists the ids of the earlier runs of the item, newest first, and with own the id of this run before them.
func (s *script) runIDs(item string, own bool) ([]string, error) {
	ids, err := s.earlierRuns(item)
	if err != nil || !own {
		return ids, err
	}

	return slices.Insert(ids, 0, workflowID(s.ctx)), nil
}

// earlierRuns lists the ids of the other runs of the item, the newest attempt first. It filters on no state and no attempt number, so a canceled, failed, live or newer run is in the list.
// A caller that counts work over these runs counts a concurrent run as spent: that errs on the safe side for a cap.
func (s *script) earlierRuns(item string) ([]string, error) {
	attempts, err := attemptsOf(s.e.store(), item)
	if err != nil {
		return nil, fmt.Errorf("list the earlier runs of item %s: %w", item, err)
	}

	attempts = slices.DeleteFunc(attempts, func(a run) bool { return a.Status.ID == workflowID(s.ctx) })
	slices.SortFunc(attempts, func(a, b run) int { return b.Attempt - a.Attempt })

	ids := make([]string, len(attempts))
	for i, attempt := range attempts {
		ids[i] = attempt.Status.ID
	}

	return ids, nil
}

// collect reads the typed reads of the steps whose name starts with the prefix, run after run in the order of the ids, the newest step of a run first.
func collect[T any](ctx dbos.Context, ids []string, prefix string) ([]T, error) {
	return collectRuns(ctx, ids, func(steps []dbos.StepInfo) []T { return readsOf[T](steps, prefix) })
}

// collectRuns joins what readsOfRun gives for the recorded steps of each run, in the order of the ids.
func collectRuns[T any](ctx dbos.Context, ids []string, readsOfRun func(steps []dbos.StepInfo) []T) ([]T, error) {
	reads := []T{}

	for _, id := range ids {
		steps, err := dbos.GetWorkflowSteps(ctx, id, dbos.WithStepsLoadOutput(true))
		if err != nil {
			return nil, fmt.Errorf("read the steps of %s: %w", id, err)
		}

		reads = append(reads, readsOfRun(steps)...)
	}

	return reads, nil
}

// readsOf decodes the reads of the steps of one run whose name starts with the prefix, the newest step first.
func readsOf[T any](steps []dbos.StepInfo, prefix string) []T {
	reads := []T{}

	slices.SortFunc(steps, func(a, b dbos.StepInfo) int { return stepNumber(b.StepName, prefix) - stepNumber(a.StepName, prefix) })

	for _, step := range steps {
		var read T
		if recordedRead(step, prefix, &read) {
			reads = append(reads, read)
		}
	}

	return reads
}

// stepNumber is the number of the call that a step name ends with, `<prefix><n>`. A name of another step has none and gives 0, which sorts last.
func stepNumber(name, prefix string) int {
	tail, named := strings.CutPrefix(name, prefix)
	number, err := strconv.Atoi(tail)

	if !named || err != nil {
		return 0
	}

	return number
}

// recordedRead decodes the outputs of a finished step whose name is `<prefix><n>`. A step of another name, a sub-step, a step that failed and a record that cannot be read give false.
// The store keeps the output of a step as JSON text.
func recordedRead[T any](step dbos.StepInfo, prefix string, out *T) bool {
	var record struct {
		Outputs T `json:"outputs"`
	}

	text, isText := step.Output.(string)
	if !isText || step.Error != nil || stepNumber(step.StepName, prefix) == 0 || json.Unmarshal([]byte(text), &record) != nil {
		return false
	}

	*out = record.Outputs

	return true
}
