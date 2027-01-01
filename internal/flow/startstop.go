package flow

import (
	"context"
	"errors"
	"slices"
)

// ErrStartStopped is in the error of a start that ended because its caller stopped it.
var ErrStartStopped = errors.New("the start was stopped")

// stoppedStep is the failure of a step of a start that its caller stopped.
type stoppedStep struct{ failure error }

func (s *stoppedStep) Error() string { return ErrStartStopped.Error() + ": " + s.failure.Error() }

func (s *stoppedStep) Unwrap() []error { return []error{ErrStartStopped, s.failure} }

// StartFailure marks the error of a step of the start with ErrStartStopped when ctx had ended as the step failed. It gives nil for a nil error.
// A step calls it as soon as it has the failure. A stop that comes while the step still closes its own connection counts as a stop.
func StartFailure(ctx context.Context, err error) error {
	if err == nil || ctx.Err() == nil {
		return err
	}

	return &stoppedStep{failure: err}
}

// OnlyStartStopped reports whether each error in err is the failure of a stopped step. An error of the cleanup beside one gives false.
func OnlyStartStopped(err error) bool {
	switch one := err.(type) { //nolint:errorlint // the walk reads one level of the tree at a time
	case *stoppedStep:
		return true
	case interface{ Unwrap() []error }:
		return !slices.ContainsFunc(one.Unwrap(), func(part error) bool { return !OnlyStartStopped(part) })
	default:
		next := errors.Unwrap(err)

		return next != nil && OnlyStartStopped(next)
	}
}
