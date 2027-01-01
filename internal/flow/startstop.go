package flow

import (
	"context"
	"errors"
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

// CutStopped reports whether err holds the failure of a stopped step, and returns err without such failures. What is left is a failure of its own, such as one of the cleanup.
func CutStopped(err error) (stopped bool, rest error) {
	switch one := err.(type) { //nolint:errorlint // the walk reads one level of the tree at a time
	case nil:
		return false, nil
	case *stoppedStep:
		return true, nil
	case interface{ Unwrap() []error }:
		stopped, rest = cutEach(one.Unwrap())
	default:
		stopped, rest = CutStopped(errors.Unwrap(err))
	}

	if !stopped {
		return false, err
	}

	return true, rest
}

// cutEach reports whether one of the errors holds the failure of a stopped step, and joins what CutStopped leaves of each.
func cutEach(parts []error) (stopped bool, rest error) {
	kept := make([]error, 0, len(parts))

	for _, part := range parts {
		cut, left := CutStopped(part)
		kept, stopped = append(kept, left), stopped || cut
	}

	return stopped, errors.Join(kept...)
}

// OnlyStartStopped reports whether each error in err is the failure of a stopped step. An error of the cleanup beside one gives false.
func OnlyStartStopped(err error) bool {
	stopped, rest := CutStopped(err)

	return stopped && rest == nil
}
