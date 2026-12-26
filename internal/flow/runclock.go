package flow

import "time"

// reading is the time that the now builtin of the run returns, and the time that the deadlines of its waits count from.
// With a Start it is that time plus the waits of the run that ended on their deadline, so it does not hold the time that the machine needed. Else it is the clock of the engine.
func (s *script) reading() time.Time {
	clock := s.e.deps.Clock
	if clock.Start.IsZero() {
		return clock.reading()
	}

	return clock.Start.Add(s.waited)
}

// due returns the moment on the clock of the engine at which a deadline on the clock of the run passes. The two are the same moment unless the clock has a Start.
func (s *script) due(deadline time.Time) time.Time {
	clock := s.e.deps.Clock
	if clock.Start.IsZero() || deadline.IsZero() {
		return deadline
	}

	return clock.reading().Add(deadline.Sub(s.reading()))
}

// waitedOut notes that a wait of the run ended on its deadline, after the length of time that the workflow asked for.
func (s *script) waitedOut(length time.Duration) { s.waited += length }
