package flow

import (
	"errors"
	"fmt"

	"github.com/tobocop2/beehest/internal/model"
)

// ErrUncappedRound is the refusal of a new run of a round that no dollar cap limits.
var ErrUncappedRound = errors.New("a round does not start with no spending limit")

// refuseUncappedRound refuses a new run of item when item is a round item and why, Options.UncappedRound, is not empty.
func refuseUncappedRound(why, item string) error {
	if why == "" || !model.IsRoundItem(item) {
		return nil
	}

	return fmt.Errorf("%w: %s was not started. %s", ErrUncappedRound, item, why)
}
