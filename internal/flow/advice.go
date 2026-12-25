package flow

import (
	"errors"
	"fmt"

	"github.com/tobocop2/beehest/internal/model"
)

// The hints that name a command for a run that stopped, failed or is still open take the command from here.

func isPassRun(r run) bool {
	_, _, isPass := passOfRun(r.Status.ID)

	return isPass
}

// cancelCommand is the command that ends r. beehest cancel with an item reads the runs of the item only, so a pass of a round takes its run id.
func cancelCommand(r run, item string) string {
	if isPassRun(r) {
		return "beehest cancel --run " + r.Status.ID
	}

	return "beehest cancel " + item
}

// endFailedFirst gives the sentence that sends the owner to the cancel of a failed last run of the item, and an empty text for any other run.
func endFailedFirst(last run, item string) string {
	if !last.failed() {
		return ""
	}

	return fmt.Sprintf("End the failed run first: %s. ", cancelCommand(last, item))
}

// settledState is the state of r as status shows it: a run that ended with a stop is stopped.
func settledState(r run) RunState {
	state := stateOf(r.Status.Status)
	if state != runDone {
		return state
	}

	if settled, _, err := settledOf(r.Status); err == nil {
		return settled
	}

	return state
}

// meantRun is the run that a command for the item is about: for a round item the run of the round, which can be a pass.
func meantRun(client storeView, item string) (run, error) {
	if base, isRound := model.RoundKey(item); isRound {
		return roundRunOf(client, base)
	}

	return newestOf(client, item)
}

// nextStep is the command that works for meant, the run of the item that a command for the item reaches.
func nextStep(meant run, item string) string {
	pass := isPassRun(meant)

	switch {
	case !meant.terminal() && pass:
		return fmt.Sprintf("Give the item id %s to reach it, or run %s to end it", item, cancelCommand(meant, item))
	case !meant.terminal():
		return fmt.Sprintf("Give the item id %s in place of the run id", item)
	case pass && meant.failed():
		return fmt.Sprintf("Run %s to end it, then run beehest run %s", cancelCommand(meant, item), item)
	case !pass && (meant.failed() || stateOf(meant.Status.Status) == runCancelled):
		return fmt.Sprintf("Run beehest resume %s to continue it from its last finished step", item)
	}

	return fmt.Sprintf("Run beehest run %s to start again", item)
}

// laterPassStep names the pass of a round that a command for the item does not reach, when that pass is open or failed. reached is the run of the item that the command read.
// It is empty when there is no such pass.
func laterPassStep(client storeView, reached run, item string) (string, error) {
	meant, err := meantRun(client, item)
	if err != nil {
		return "", err
	}

	if !isPassRun(meant) || (meant.terminal() && !meant.failed()) {
		return "", nil
	}

	next := nextStep(meant, item)
	if !meant.terminal() {
		next = fmt.Sprintf("Run %s to end it", cancelCommand(meant, item)) // the caller gave the item id already
	}

	return fmt.Sprintf("Pass %s is %s. %s", meant.Status.ID, settledState(meant), next), nil
}

// badItemError is the error of an id that is not an item id. A run id in the store gets the state of that run and its item.
func badItemError(client storeView, id string, bad error) error {
	var byRunID *runAsItemError

	err := noRunError(client, id)
	if errors.Is(err, errNoRun) && !errors.As(err, &byRunID) {
		return bad
	}

	return err
}
