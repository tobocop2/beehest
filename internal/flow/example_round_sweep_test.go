package flow

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

// These tests run the sweep that the round makes for a child run that ended not ok: the lane of that child cannot sweep itself.

// failedChildItem is the item whose child run the rig of these tests ends.
const failedChildItem = "1"

// childEnd makes the hook that ends a child run: the hook runs ahead of a request of the child, and the error it returns is the end of the child.
type childEnd func(t *testing.T, rig *roundRig) func(ctx context.Context, request CommandRequest) error

// sweepRound runs a round over the items with a clean command. endChild ends the child runs, and nil lets them finish. cleanErr is what the clean command answers (nil: rc 0).
// Each tweak changes the rig before the run starts.
func sweepRound(t *testing.T, items string, endChild childEnd, cleanErr error, tweaks ...func(*roundRig)) *roundRig {
	t.Helper()

	rig := newRoundRig(t, items)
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

	for _, tweak := range tweaks {
		tweak(rig)
	}

	if endChild != nil {
		children := strings.Fields(items)
		end := endChild(t, rig)
		rig.h.commands.before = func(ctx context.Context, request CommandRequest) error {
			if !slices.Contains(children, request.Item) {
				return nil
			}

			return end(ctx, request)
		}
	}

	_, err := rig.run(t)
	require.NoError(t, err, "the round itself ends")

	return rig
}

// hostLost is the end of a child whose first request finds the build host gone: the command step raises and the run fails.
func hostLost(*testing.T, *roundRig) func(context.Context, CommandRequest) error {
	return func(context.Context, CommandRequest) error {
		return fmt.Errorf("the build host is gone: %w", host.ErrLost)
	}
}

// hostLostAtBuild is hostLost for a request of the build host only: a request of any other host of the child goes on, and the child fails at its first request of the build host.
func hostLostAtBuild(*testing.T, *roundRig) func(context.Context, CommandRequest) error {
	return func(_ context.Context, request CommandRequest) error {
		if request.Host != "build" {
			return nil
		}

		return fmt.Errorf("the build host is gone: %w", host.ErrLost)
	}
}

// ownerCancels is the end of a child run that the owner cancels at its first request. Only the first request cancels: the round starts the canceled item again, and that run goes on.
// The request returns as soon as the cancel is recorded. It does not wait for the cancel to reach its context, which ends only when the engine stops.
func ownerCancels(t *testing.T, rig *roundRig) func(context.Context, CommandRequest) error {
	t.Helper()

	var once atomic.Bool

	return func(context.Context, CommandRequest) error {
		if !once.CompareAndSwap(false, true) {
			return nil
		}

		require.NoError(t, dbos.CancelWorkflow(rig.last.ctx, runID(failedChildItem, 1)))

		return context.Canceled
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

// splitByRun splits the requests of the clean command into those of the run of the round and those of a child run.
func splitByRun(requests []CommandRequest) (ofRound, ofChildren []CommandRequest) {
	for _, request := range requests {
		if strings.HasPrefix(request.Item, model.KindRound+"/") {
			ofRound = append(ofRound, request)
		} else {
			ofChildren = append(ofChildren, request)
		}
	}

	return ofRound, ofChildren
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

	rows, err := engine.store().List()
	require.NoError(t, err)

	var found []dbos.StepInfo

	for _, row := range rows {
		if !strings.HasPrefix(row.ID, passPrefix) && row.ID != testRun {
			continue
		}

		steps, stepsErr := dbos.GetWorkflowSteps(engine.ctx, row.ID)
		require.NoError(t, stepsErr)

		for _, step := range steps {
			if strings.HasPrefix(step.StepName, prefix) {
				found = append(found, step)
			}
		}
	}

	require.Len(t, found, 1, "one step starts with %s", prefix)

	text, isText := found[0].Output.(string)
	require.True(t, isText, "the step output is stored as text")

	return found[0].StepName, text
}

func TestRound_AChildThatAnErrorEndedGetsOneSweepFromTheRound(t *testing.T) {
	t.Parallel()

	rig := sweepRound(t, failedChildItem, hostLost, nil)

	require.True(t, childFailed(t, rig, failedChildItem), "the child run ended failed")

	swept := cleanRequestsOf(rig)
	require.Len(t, swept, 1, "the lane never reached its own sweep, so the one sweep is the sweep of the round")
	assert.Equal(t, model.RoundItem("main"), swept[0].Item, "the request is of the run of the round")
	assert.Equal(t, []string{"clean-lane"}, swept[0].Run)

	name, output := recordedStep(t, rig.last, "command:sweep-failed-1-1#")
	assert.Contains(t, name, "sweep-failed-1-1#", "the step names the item and the pass")
	assert.Contains(t, output, `"rc":0`, "the step records the result of the clean command")
}

func TestRound_ASweepThatCannotRunAfterAnErrorEndIsRecordedAndTheRoundEnds(t *testing.T) {
	t.Parallel()

	rig := sweepRound(t, failedChildItem, hostLost, fmt.Errorf("the build host is gone: %w", host.ErrLost))

	require.True(t, childFailed(t, rig, failedChildItem))
	require.Len(t, cleanRequestsOf(rig), 1, "the round asked for the sweep once")

	_, output := recordedStep(t, rig.last, "command:sweep-failed-1-1#")
	assert.Contains(t, output, `"rc":-1`, "a host that is gone gives no exit code")
	assert.Contains(t, output, "the build host is gone", "the step records the error")
}

func TestRound_AChildThatTheOwnerCanceledGetsASweepFromTheRound(t *testing.T) {
	t.Parallel()

	// A canceled child sends no end notice, so the round learns of its end at the next read of first_of: one window of the clock. The test shortens that window.
	rig := sweepRound(t, failedChildItem, ownerCancels, nil, func(r *roundRig) { r.h.window = 100 * time.Millisecond })

	ofRound, _ := splitByRun(cleanRequestsOf(rig))
	require.Len(t, ofRound, 1, "the sweep of the round: a canceled child is swept too, because the sweep only cleans build output")

	_, output := recordedStep(t, rig.last, "command:sweep-failed-1-")
	assert.Contains(t, output, `"rc":0`)
}

// TestRound_TwoChildrenThatEndNotOkInOnePassGetOneSweepEach starts three children at once. Each one ends failed at its first build command, so the round reads the ends of several children in one read of gather and sweeps each child once.
func TestRound_TwoChildrenThatEndNotOkInOnePassGetOneSweepEach(t *testing.T) {
	t.Parallel()

	rig := sweepRound(t, "1 2 3", hostLostAtBuild, nil, func(r *roundRig) { r.h.opts.MaxConcurrent = 3 })

	for _, item := range []string{"1", "2", "3"} {
		require.True(t, childFailed(t, rig, item), "the child of item %s ended failed", item)
	}

	ofRound, ofChildren := splitByRun(cleanRequestsOf(rig))
	require.Len(t, ofRound, 3, "one sweep of the round for each child")
	assert.Empty(t, ofChildren, "no lane reached its own sweep")

	first, _ := recordedStep(t, rig.last, "command:sweep-failed-1-")
	second, _ := recordedStep(t, rig.last, "command:sweep-failed-2-")
	third, _ := recordedStep(t, rig.last, "command:sweep-failed-3-")
	assert.Contains(t, first, "sweep-failed-1-")
	assert.Contains(t, second, "sweep-failed-2-")
	assert.Contains(t, third, "sweep-failed-3-")
}

func TestRound_AChildThatFailsOnAMissingChangelogEntryIsSweptByItsLaneAndByTheRound(t *testing.T) {
	t.Parallel()

	rig := sweepRound(t, failedChildItem, nil, nil, func(r *roundRig) {
		r.project.Vars["changelog"] = "CHANGELOG.md"

		previous := r.h.commands.reply
		r.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
			if len(request.Run) > 1 && request.Run[1] == "diff" {
				return CommandOutput{Stdout: "one.txt\x00"}, nil
			}

			return previous(request)
		}
	})

	require.True(t, childFailed(t, rig, failedChildItem), "the lane ends with the error of the missing entry")

	ofRound, ofChildren := splitByRun(cleanRequestsOf(rig))
	assert.Len(t, ofChildren, 1, "the lane sweeps before its error goes up")
	assert.Len(t, ofRound, 1, "the round sweeps the child that ended not ok: the second sweep is safe, the clean command only deletes build output")
}

func TestRound_AnApprovedChildIsNotSweptAgainByTheRound(t *testing.T) {
	t.Parallel()

	rig := sweepRound(t, failedChildItem, nil, nil)

	require.False(t, childFailed(t, rig, failedChildItem), "the child run ended ok")

	swept := cleanRequestsOf(rig)
	require.Len(t, swept, 1, "the lane swept once and the round added none")
	assert.Equal(t, failedChildItem, swept[0].Item, "the one sweep is of the lane")
}

// TestRound_TheSweepOfAFailedChildReachesTheBuildTreeOfItsLane compares the sweep request of the round with the sweep request of a lane that ended well.
// A host command takes a command line and a build host and no item. In a real run only the round calls host_up, so the request of the round names the cluster that host_up chose
// and the request of the child names none: HostFor of the project turns each into the same cluster, and the clean command of the project picks the tree on it.
func TestRound_TheSweepOfAFailedChildReachesTheBuildTreeOfItsLane(t *testing.T) {
	t.Parallel()

	cluster := func(r *roundRig) {
		r.project.BuildHost = "box"
		r.hosts.chosen = "box"
	}

	ofLane := cleanRequestsOf(sweepRound(t, failedChildItem, nil, nil, cluster))

	rig := sweepRound(t, failedChildItem, hostLost, nil, cluster)
	ofRound := cleanRequestsOf(rig)

	require.Len(t, ofLane, 1)
	require.Len(t, ofRound, 1)

	lane, round := ofLane[0], ofRound[0]
	require.Equal(t, "build", round.Host, "the round sweeps on the build host, as the lane does")
	assert.Equal(t, "box", round.BuildHost, "the round request names the cluster that host_up chose")
	assert.Empty(t, lane.BuildHost, "a child run calls no host_up, so its request names no cluster")

	fromRound, err := rig.project.HostFor(round.BuildHost)
	require.NoError(t, err)

	fromLane, err := rig.project.HostFor(lane.BuildHost)
	require.NoError(t, err)

	assert.Equal(t, fromLane, fromRound, "the engine resolves both requests to the build host of the project")

	// The host job of a command takes the place of the run that queued it (the stored priority of that run). The lane is a child run of the items queue and has the
	// normal place. The round run is not queued with a place, so its job has none, and the guard of the disk stops it before any job with a place.
	assert.Equal(t, priorityNormal, lane.Place, "the sweep of the lane takes the place of its child run")
	assert.Zero(t, round.Place, "the sweep of the round has no place: the round run has none")

	lane.Item, round.Item = "", ""
	lane.TreeStart, round.TreeStart = "", ""
	lane.TreeBase, round.TreeBase = "", ""
	lane.BuildHost, round.BuildHost = "", ""
	lane.Place, round.Place = 0, 0

	assert.Equal(t, lane, round, "the project, the command line and the slot of the two requests are the same")
}

func TestRound_TheSweepOfAFailedChildUsesTheDefaultBuildHostOfAProjectWithSeveralHosts(t *testing.T) {
	t.Parallel()

	// The project declares two hosts, and the default of a run is the first: a request that names the second one would not agree with a lane.
	several := func(r *roundRig) {
		r.project.BuildHosts = []string{"box", "other"}
		r.project.BuildHost = "box"
		r.hosts.chosen = "box"
	}

	rig := sweepRound(t, failedChildItem, hostLost, nil, several)
	ofRound := cleanRequestsOf(rig)
	require.Len(t, ofRound, 1)

	assert.Equal(t, []string{"box"}, rig.hosts.upAsked, "the round asks host_up for the default host of the project, and no child asks")
	assert.Equal(t, "box", ofRound[0].BuildHost)

	fromRound, err := rig.project.HostFor(ofRound[0].BuildHost)
	require.NoError(t, err)

	fromLane, err := rig.project.HostFor("")
	require.NoError(t, err)

	assert.Equal(t, fromLane, fromRound, "a request that names no cluster and the request of the round resolve to the same host of the several that the project declares")
}
