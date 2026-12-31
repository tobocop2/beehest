package flow

import (
	"context"
	"errors"
	"fmt"
)

// ErrStartStopped is in the error of a start that ended because its caller stopped it.
var ErrStartStopped = errors.New("the start was stopped")

// StartFailure marks the error of a step of the start with ErrStartStopped when ctx had ended as the step failed. It gives nil for a nil error.
// A step calls it before it cleans up, so a stop that comes after a real failure does not take the place of that failure.
func StartFailure(ctx context.Context, err error) error {
	if err == nil || ctx.Err() == nil {
		return err
	}

	return fmt.Errorf("%w: %w", ErrStartStopped, err)
}
