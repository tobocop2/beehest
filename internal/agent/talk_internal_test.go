package agent

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTalker_APipeThatCannotOpenIsWhyTheRunDoesNotStart(t *testing.T) {
	t.Parallel()

	live := &talker{input: &Input{}}
	problem := live.attach(&exec.Cmd{}, func() (*os.File, *os.File, error) { return nil, nil, os.ErrPermission })

	assert.Equal(t, "cannot open the input of the agent, so the run does not start: permission denied", problem)
}

func TestTalker_AStartedRunLeavesTheReadEndOfItsInputToTheChild(t *testing.T) {
	t.Parallel()

	talk := &Talk{Every: time.Hour, Due: func(context.Context, string) []Message { return nil }}
	live := &talker{talk: talk, input: &Input{Line: func(_, text string) string { return text }}, result: make(chan bool, 1), done: make(chan struct{})}
	require.Empty(t, live.attach(&exec.Cmd{}, os.Pipe))

	live.begin(t.Context(), true)
	live.end()

	assert.ErrorIs(t, live.child.Close(), os.ErrClosed, "a write to an agent that reads no more must fail, so this process keeps no read end")
}

func TestTalker_SettleKeepsAGoodEndOnlyForALateTurnThatWasNotCanceled(t *testing.T) {
	t.Parallel()

	good, timedOut := Seen{Result: true}, Result{Outcome: OutcomeTimedOut, ExitCode: -1}

	for name, test := range map[string]struct {
		lines  []Seen
		result Result
		cut    []string
		kept   bool
	}{
		"time_limit":        {lines: []Seen{good, {Told: []string{"id-1"}}}, result: timedOut, cut: []string{"id-1: ended as timed-out"}, kept: true},
		"canceled":          {lines: []Seen{good, {Told: []string{"id-1"}}}, result: Result{Outcome: OutcomeCancelled, ExitCode: -1}},
		"answered":          {lines: []Seen{good, {Told: []string{"id-1"}}, good}, result: Result{Outcome: OutcomeExited}},
		"error_then_answer": {lines: []Seen{good, {Told: []string{"id-1"}}, {Result: true, Failed: "x"}, good}, result: Result{Outcome: OutcomeExited}, cut: []string{"id-1: ended with an error"}, kept: true},
		"told_before":       {lines: []Seen{{Told: []string{"id-1"}}, good}, result: timedOut},
		"id_of_the_cli":     {lines: []Seen{good, {Told: []string{"other"}}}, result: timedOut},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var cut []string

			live := &talker{
				talk:    &Talk{Told: func(string) {}, Cut: func(id, reason string) { cut = append(cut, id+": "+reason) }},
				handled: map[string]bool{"id-1": true}, result: make(chan bool, 1),
			}

			for _, line := range test.lines {
				live.see(line)
			}

			got := live.settle(test.result)

			assert.Equal(t, test.kept, got.KeptFirst)
			assert.Equal(t, test.cut, cut)

			if !test.kept {
				assert.Equal(t, test.result, got)
			}
		})
	}
}

func TestTalker_ALateMessageThatTheRunDidNotReadFailsNoFinishedStep(t *testing.T) {
	t.Parallel()

	live := &talker{talk: &Talk{}, handled: map[string]bool{}, result: make(chan bool, 1)}
	live.see(Seen{Result: true})
	require.True(t, live.take("id-1"))

	got := live.settle(Result{Outcome: OutcomeExited, ExitCode: 1})

	assert.True(t, got.KeptFirst)
	assert.Zero(t, got.ExitCode)
	assert.False(t, live.take("id-1"), "a message goes to a run once")
}
