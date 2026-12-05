package flow

import (
	"errors"
	"fmt"
	"strings"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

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
func pinAgainst(v storeView, branch, head string) (mergePin, error) {
	runs, err := v.Open("", dbos.WithFilterName(itemName))
	if err != nil {
		return mergePin{}, fmt.Errorf("list the open runs: %w", err)
	}

	for _, run := range runs {
		records, err := dbos.GetWorkflowSteps(v.flow, run.ID, dbos.WithStepsLoadOutput(true))
		if err != nil {
			return mergePin{}, fmt.Errorf("read the steps of %s: %w", run.ID, err)
		}

		for _, pin := range pendingPins(run.ID, records) {
			// A remote on a case-insensitive disk holds two names that differ only by case as one branch, so the names compare without case.
			if strings.EqualFold(pin.branch, branch) && pin.head != head {
				return pin, nil
			}
		}
	}

	return mergePin{}, nil
}

// pendingPins lists the pins of the merge calls of a run that have recorded an intent and not yet a tip. A member whose intent recorded no head pins nothing.
func pendingPins(run string, records []dbos.StepInfo) []mergePin {
	var pins []mergePin

	for _, record := range records {
		name, isMerge := strings.CutPrefix(record.StepName, kindMerge+":")
		if !isMerge {
			continue
		}

		// An intent step of a member whose item id ends with the tip suffix is still an intent step.
		if call, ended := strings.CutSuffix(name, tipSuffix); ended && !strings.Contains(name, intentSuffix) {
			pins = withoutCall(pins, call)

			continue
		}

		pins = append(pins, intentPin(run, name, record)...)
	}

	return pins
}

// intentPin returns the pin that the intent step record of the member step name holds. A step that is no intent step, or an intent with no head, holds none.
func intentPin(run, name string, record dbos.StepInfo) []mergePin {
	at := strings.LastIndex(name, intentSuffix)
	if at < 0 {
		return nil
	}

	var pins []mergePin

	decodeThen(record.Output, func(read intentRead) {
		if read.Intent.Head != "" {
			pins = append(pins, mergePin{call: name[:at], run: run, branch: model.ItemBranch(name[at+len(intentSuffix):]), head: read.Intent.Head})
		}
	})

	return pins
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
func (w runWrites) mayPush(branch, head string) error {
	pin, err := pinAgainst(w.e.store(), branch, head)
	if err != nil {
		return err
	}

	if pin.head != "" {
		return fmt.Errorf("%w: push to branch %s refused: the merge %q of run %s pins the head %s, and the push of %s would change the head that the gate tested. Wait until the merge ends, then push and gate again",
			errPushPinned, branch, pin.call, pin.run, pin.head, head)
	}

	return nil
}
