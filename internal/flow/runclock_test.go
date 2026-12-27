package flow

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/workflow"
)

func TestScript_TheClockOfARealRunIsTheClockOfTheEngineAlsoAfterAWait(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, time.May, 4, 3, 0, 0, 0, time.UTC)
	run := &script{e: &Engine{deps: Deps{Clock: clock{Reading: func() time.Time { return start }}}}, at: start.Add(time.Hour)}

	run.reached(start.Add(2 * time.Hour))

	assert.Equal(t, start, run.reading())
	assert.Equal(t, start.Add(time.Hour), run.at, "a wait of a real run moves nothing")
	assert.Equal(t, start.Add(time.Minute), run.due(start.Add(time.Minute)))
}

// The turns of a first_of move the clock while it waits. How many turns pass before a run ends or a message comes depends on the machine.
func TestFirstOf_OnlyATimerKeepsTheClockWhereTheTurnsMovedIt(t *testing.T) {
	t.Parallel()

	began := time.Date(2030, time.January, 2, 3, 4, 5, 0, time.UTC)
	moved := began.Add(3 * time.Minute)

	for kind, want := range map[workflow.FirstKind]time.Time{workflow.FirstTimer: moved, workflow.FirstRun: began, workflow.FirstMessage: began} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()

			run := &script{at: moved}
			run.keepFirst(firstChoice{Kind: kind}, began)

			assert.Equal(t, want, run.at)
		})
	}
}
