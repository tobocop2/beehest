package flow

import "time"

// reading is the clock of the run: the time that the run records, that the now builtin returns, and that the deadlines of its waits count from.
// With a Start it stands still until reached moves it, so no record holds the time that the machine needed. Else it is the clock of the engine.
func (s *script) reading() time.Time {
	clock := s.e.deps.Clock
	switch {
	case clock.Start.IsZero():
		return clock.reading()
	case s.at.IsZero():
		return clock.Start
	}

	return s.at
}

// due returns the moment on the clock of the engine at which a deadline on the clock of the run passes. The two are the same moment unless the clock has a Start.
func (s *script) due(deadline time.Time) time.Time {
	clock := s.e.deps.Clock
	if clock.Start.IsZero() || deadline.IsZero() {
		return deadline
	}

	return clock.reading().Add(deadline.Sub(s.reading()))
}

// reached moves the clock of the run to the moment at which a wait of the run ended with nothing. Nothing else moves the clock of a run with a Start.
func (s *script) reached(moment time.Time) {
	if !s.e.deps.Clock.Start.IsZero() {
		s.at = moment.UTC()
	}
}
