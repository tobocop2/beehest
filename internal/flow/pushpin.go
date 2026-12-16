package flow

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
)

// errPushPinned is returned when a push would change the head of a branch that a pending merge holds.
var errPushPinned = errors.New("push refused")

// Step names of a merge call that a pin reads: the intent step of a member starts the pin, and the tip step ends the call.
const (
	intentSuffix = ".intent#"
	tipSuffix    = ".tip"
)

// mergePin is the head that the intent step of a merge call recorded for the branch of one member.
type mergePin struct {
	call, run, branch, head string
}

// pinAgainst returns a pin that a pending merge holds on branch at a head other than head. A zero pin means that no pending merge forbids the push.
// A merge is pending from the intent step of a member to the tip step of its call, in a run that the store still lists as open.
func pinAgainst(ctx context.Context, v storeView, branch, head string) (mergePin, error) {
	runs, err := v.Open(ctx, "", dbos.WithFilterName(itemName))
	if err != nil {
		return mergePin{}, fmt.Errorf("list the open runs: %w", err)
	}

	for _, run := range runs {
		pins, err := runPins(v, run.ID)
		if err != nil {
			return mergePin{}, err
		}

		for _, pin := range pins {
			// A remote on a case-insensitive disk holds two names that differ only by case as one branch, so the names compare without case.
			if strings.EqualFold(pin.branch, branch) && pin.head != head {
				return pin, nil
			}
		}
	}

	return mergePin{}, nil
}

// runPins reads the pins of one run. A run with no merge step costs one read of the step names, with no outputs.
func runPins(v storeView, id string) ([]mergePin, error) {
	names, err := dbos.GetWorkflowSteps(v.flow, id)
	if err != nil {
		return nil, fmt.Errorf("read the steps of %s: %w", id, err)
	}

	if !slices.ContainsFunc(names, func(step dbos.StepInfo) bool { return strings.HasPrefix(step.StepName, kindMerge+":") }) {
		return nil, nil
	}

	records, err := dbos.GetWorkflowSteps(v.flow, id, dbos.WithStepsLoadOutput(true))
	if err != nil {
		return nil, fmt.Errorf("read the steps of %s: %w", id, err)
	}

	return pendingPins(id, records), nil
}

// pinRecord is the part of the output of a merge step that tells its kind. The output of an intent step holds the intent, and the output of a tip step holds the commit
// of the base tip. The kind comes from the output and not from the step name, because a call name that the user chooses can end like the name of another kind.
type pinRecord struct {
	Intent *merge.Intent
	Commit *string `json:"commit"`
}

// pendingPins lists the pins of the merge calls of a run that have recorded an intent and not yet a tip. A member whose intent recorded no head pins nothing.
func pendingPins(run string, records []dbos.StepInfo) []mergePin {
	var pins []mergePin

	for _, record := range records {
		name, isMerge := strings.CutPrefix(record.StepName, kindMerge+":")
		if !isMerge {
			continue
		}

		decodeThen(record.Output, func(read pinRecord) {
			switch {
			case read.Intent != nil:
				pins = append(pins, intentPin(run, name, *read.Intent)...)
			case read.Commit != nil:
				pins = withoutCall(pins, strings.TrimSuffix(name, tipSuffix))
			}
		})
	}

	return pins
}

// intentPin returns the pin that the intent step of the member step name holds. An intent with no head, or a name with no member, holds none.
func intentPin(run, name string, intent merge.Intent) []mergePin {
	at := strings.LastIndex(name, intentSuffix)
	if at < 0 || intent.Head == "" {
		return nil
	}

	return []mergePin{{call: name[:at], run: run, branch: model.ItemBranch(name[at+len(intentSuffix):]), head: intent.Head}}
}

// withoutCall returns the pins that do not belong to the merge call.
func withoutCall(pins []mergePin, call string) []mergePin {
	var kept []mergePin

	for _, pin := range pins {
		if pin.call != call {
			kept = append(kept, pin)
		}
	}

	return kept
}

// mayPush refuses a push of head to branch while a pending merge pins another head on it. The pin ends with the merge call, so the text says to wait.
func (w runWrites) mayPush(ctx context.Context, branch, head string) error {
	pin, err := pinAgainst(ctx, w.e.store(), branch, head)
	if err != nil {
		return err
	}

	if pin.head != "" {
		return fmt.Errorf("%w: push to branch %s refused: the merge %q of run %s pins the head %s, and the push of %s would change the head that the gate tested. Wait until the merge ends, then push and gate again",
			errPushPinned, branch, pin.call, pin.run, pin.head, head)
	}

	return nil
}
