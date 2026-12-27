package agent

import (
	"context"
	"io"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tobocop2/beehest/internal/proc"
)

// stopGrace is how long a CLI that reports on an interrupt has to write its result before the hard kill.
const stopGrace = 5 * time.Second

// Closing says what a run that beehest stopped wrote about its cost after the stop.
type Closing int

// The closings of a run.
const (
	// NotStopped is a run that beehest did not stop.
	NotStopped Closing = iota
	// ClosedWithCost is a stopped run whose cost arrived after the stop, so the cost covers the whole run.
	ClosedWithCost
	// ClosedWithoutCost is a stopped run with no cost after the stop: a cost that it wrote before the stop is only a part.
	ClosedWithoutCost
)

// stopReport passes the output lines of a run to out and follows what they say about its cost when beehest stops the run.
type stopReport struct {
	stopped func() bool
	out     io.Writer
	adapter Adapter
	reports atomic.Bool // the CLI said that it writes the cost of the run on an interrupt
	closed  atomic.Bool // a cost of such a CLI arrived after the stop
}

// newStopReport returns the report of the run under ctx, and the context whose commands stop softly once the CLI says that it reports.
// Only an end from inside the run stops softly, such as a limit: once owner says that the caller ended it, the CLI is killed at once.
func newStopReport(ctx context.Context, owner func() error, adapter Adapter) (*stopReport, context.Context) {
	report := &stopReport{stopped: func() bool { return context.Cause(ctx) != nil }, adapter: adapter}
	asks := func() bool { return report.reports.Load() && owner() == nil }

	return report, proc.WithInterrupt(ctx, asks, stopGrace)
}

// follow returns the writer that reads each line for the report and then passes it to out.
func (s *stopReport) follow(out io.Writer) io.Writer {
	s.out = out

	return s
}

func (s *stopReport) Write(data []byte) (int, error) {
	n, err := s.out.Write(data)

	for line := range strings.SplitSeq(string(data), "\n") {
		seen := s.adapter.Calls(line)
		if seen.ReportsOnInterrupt {
			s.reports.Store(true)
		}

		if seen.Result && seen.Cost > 0 && s.reports.Load() && s.stopped() {
			s.closed.Store(true)
		}
	}

	return n, err
}

// closing returns the closing of a run that ended with outcome.
func (s *stopReport) closing(outcome Outcome) Closing {
	switch {
	case outcome == OutcomeExited || outcome == OutcomeNotStarted:
		return NotStopped
	case s.closed.Load():
		return ClosedWithCost
	}

	return ClosedWithoutCost
}
