package flow

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
)

// These tests run the sweep that the round makes for a child run that ended not ok: the lane of that child cannot sweep itself.

// failedChildItem is the item whose child run the rig of these tests ends.
const failedChildItem = "1"

// childEnd makes the hook that ends the child run: the hook runs ahead of the first request of the child, and the error it returns is the end of the child.
type childEnd func(t *testing.T, rig *roundRig) func(ctx context.Context, request CommandRequest) error

// sweepRound runs a round over item 1 with a clean command. endChild ends the child run, and nil lets it finish. cleanErr is what the clean command answers (nil: rc 0).
func sweepRound(t *testing.T, endChild childEnd, cleanErr error) *roundRig {
	t.Helper()

	rig := newRoundRig(t, failedChildItem)
	rig.project.Vars["clean_command"] = []any{"clean-lane"}

	previous := rig.h.commands.reply
	rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if len(request.Run) > 0 && request.Run[0] == "clean-lane" {
			return CommandOutput{}, cleanErr
		}

		if previous != nil {
			return previous(request)
		}

		return CommandOutput{}, nil
	}

	if endChild != nil {
		end := endChild(t, rig)
		rig.h.commands.before = func(ctx context.Context, request CommandRequest) error {
			if request.Item != failedChildItem {
				return nil
			}

			return end(ctx, request)
		}
	}

	_, err := rig.run(t)
	require.NoError(t, err, "the round itself ends")

	return rig
}

// hostLost is the end of a child whose first host request finds the build host gone: the command step raises and the run fails.
func hostLost(*testing.T, *roundRig) func(context.Context, CommandRequest) error {
	return func(context.Context, CommandRequest) error {
		return fmt.Errorf("the build host is gone: %w", host.ErrLost)
	}
}

// ownerCancels is the end of a child whose owner cancels it at its first request: the request waits for the cancel to reach its context.
func ownerCancels(t *testing.T, rig *roundRig) func(context.Context, CommandRequest) error {
	t.Helper()

	client := rig.h.client(t, testVersion)

	var canceling sync.WaitGroup

	t.Cleanup(canceling.Wait)

	return func(ctx context.Context, _ CommandRequest) error {
		// The cancel may wait for the run to end, and this request is part of the run: the cancel goes on beside it.
		canceling.Go(func() {
			assert.NoError(t, client.Cancel(failedChildItem)) //nolint:contextcheck // the client API of the engine takes no context
		})

		<-ctx.Done()

		return ctx.Err()
	}
}

// cleanRequestsOf returns the requests of the clean command, in order.
func cleanRequestsOf(rig *roundRig) []CommandRequest {
	rig.h.commands.mu.Lock()
	defer rig.h.commands.mu.Unlock()

	var found []CommandRequest

	for _, request := range rig.h.commands.requests {
		if len(request.Run) > 0 && request.Run[0] == "clean-lane" {
			found = append(found, request)
		}
	}

	return found
}

// childFailed says whether the last run of the item ended failed.
func childFailed(t *testing.T, rig *roundRig, item string) bool {
	t.Helper()

	last, found, err := latestRun(rig.last.store(), item)
	require.NoError(t, err)
	require.True(t, found, "the item has a run")

	return last.failed()
}

// recordedStep returns the name and the recorded output of the one step of the round run whose name starts with prefix.
func recordedStep(t *testing.T, engine *Engine, prefix string) (name, output string) {
	t.Helper()

	steps, err := dbos.GetWorkflowSteps(engine.ctx, testRun)
	require.NoError(t, err)

	var found []dbos.StepInfo

	for _, step := range steps {
		if strings.HasPrefix(step.StepName, prefix) {
			found = append(found, step)
		}
	}

	require.Len(t, found, 1, "one step starts with %s", prefix)

	text, isText := found[0].Output.(string)
	require.True(t, isText, "the step output is stored as text")

	return found[0].StepName, text
}

func TestRound_AChildThatAnErrorEndedGetsOneSweepFromTheRound(t *testing.T) {
	t.Parallel()

	rig := sweepRound(t, hostLost, nil)

	require.True(t, childFailed(t, rig, failedChildItem), "the child run ended failed")

	swept := cleanRequestsOf(rig)
	require.Len(t, swept, 1, "the lane never reached its own sweep, so the one sweep is the sweep of the round")
	assert.NotEqual(t, failedChildItem, swept[0].Item, "the request is of the run of the round")
	assert.Equal(t, []string{"clean-lane"}, swept[0].Run)

	name, output := recordedStep(t, rig.last, "command:sweep-failed-1-1#")
	assert.Contains(t, name, "sweep-failed-1-1#", "the step names the item and the pass")
	assert.Contains(t, output, `"rc":0`, "the step records the result of the clean command")
}

func TestRound_ASweepThatCannotRunAfterAnErrorEndIsRecordedAndTheRoundEnds(t *testing.T) {
	t.Parallel()

	rig := sweepRound(t, hostLost, fmt.Errorf("the build host is gone: %w", host.ErrLost))

	require.True(t, childFailed(t, rig, failedChildItem))
	require.Len(t, cleanRequestsOf(rig), 1, "the round asked for the sweep once")

	_, output := recordedStep(t, rig.last, "command:sweep-failed-1-1#")
	assert.Contains(t, output, `"rc":-1`, "a host that is gone gives no exit code")
	assert.Contains(t, output, "the build host is gone", "the step records the error")
}

func TestRound_AChildThatTheOwnerCanceledGetsOneSweepFromTheRound(t *testing.T) {
	t.Parallel()

	rig := sweepRound(t, ownerCancels, nil)

	require.Len(t, cleanRequestsOf(rig), 1, "a canceled child is swept too: the sweep only cleans build output")
	recordedStep(t, rig.last, "command:sweep-failed-1-1#")
}

func TestRound_AnApprovedChildIsNotSweptAgainByTheRound(t *testing.T) {
	t.Parallel()

	rig := sweepRound(t, nil, nil)

	require.False(t, childFailed(t, rig, failedChildItem), "the child run ended ok")

	swept := cleanRequestsOf(rig)
	require.Len(t, swept, 1, "the lane swept once and the round added none")
	assert.Equal(t, failedChildItem, swept[0].Item, "the one sweep is of the lane")
}

// TestRound_TheSweepOfAFailedChildReachesTheBuildTreeOfItsLane compares the request of the sweep of the round with the request of the sweep of a lane that ended well.
// The host command takes a command line and a build host and no item: the clean command of the project picks the tree, so the two requests must agree in everything but the item.
func TestRound_TheSweepOfAFailedChildReachesTheBuildTreeOfItsLane(t *testing.T) {
	t.Parallel()

	ofLane := cleanRequestsOf(sweepRound(t, nil, nil))
	ofRound := cleanRequestsOf(sweepRound(t, hostLost, nil))

	require.Len(t, ofLane, 1)
	require.Len(t, ofRound, 1)
	require.Equal(t, "build", ofRound[0].Host, "the round sweeps on the build host, as the lane does")

	lane, round := ofLane[0], ofRound[0]
	assert.NotEqual(t, lane.Item, round.Item, "the two requests are of two runs")

	lane.Item, round.Item = "", ""
	lane.TreeStart, round.TreeStart = "", ""

	assert.Equal(t, lane, round, "the project, the build host, the command line and the slot of the two requests are the same")
}
