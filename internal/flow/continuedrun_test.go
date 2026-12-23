package flow

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// leaveEnded leaves the first run of the item ended and the state folder with no engine. It returns the workflow file.
type leaveEnded func(t *testing.T, h *harness) string

func ranToTheEnd(body string, wantErr bool) leaveEnded {
	return func(t *testing.T, h *harness) string {
		t.Helper()

		file := writeFlow(t, bodyFlow(body))
		ctx, stop := context.WithCancel(t.Context())

		defer stop()

		engine, err := NewEngine(ctx, h.opts, h.deps())
		require.NoError(t, err)
		require.NoError(t, engine.Launch())

		_, err = engine.RunFile(testItem, testProject, file, modeOff())
		require.Equal(t, wantErr, err != nil, "%v", err)
		require.NoError(t, engine.Shutdown(t.Context()))

		return file
	}
}

func canceledRun(t *testing.T, h *harness) string {
	t.Helper()

	file := askingFlow(t)
	interrupted(t, h, file)
	require.NoError(t, h.client(t, testVersion).Cancel(testItem))

	return file
}

var endedWays = map[string]struct {
	leave   leaveEnded
	message string
}{
	"a success": {ranToTheEnd(joinFlow, false), ""},
	"a failure": {ranToTheEnd("fail(\"the work is bad\")\n", true), "the work is bad"},
	"a cancel":  {canceledRun, testRun},
}

// itemStart is RunFile of an engine or JoinRun of a client.
type itemStart func(file string, options ...RunOption) (ItemResult, error)

// continueWays are the two ways that a command starts an item: on its own engine, and on an engine that another process runs.
var continueWays = map[string]func(t *testing.T, h *harness) itemStart{
	"on the own engine": func(t *testing.T, h *harness) itemStart {
		t.Helper()

		engine := h.engine(t)

		return func(file string, options ...RunOption) (ItemResult, error) {
			return engine.RunFile(testItem, testProject, file, append(options, modeOff())...)
		}
	},
	"on the engine of another process": func(t *testing.T, h *harness) itemStart {
		t.Helper()
		h.engine(t)

		client := h.client(t, testVersion)

		return func(file string, options ...RunOption) (ItemResult, error) {
			return client.JoinRun(t.Context(), testItem, testProject, file, append(options, modeOff())...)
		}
	},
}

func TestRunContinues_AnEndedRunGivesItsEndAndNoAttemptStarts(t *testing.T) {
	t.Parallel()

	for endName, ended := range endedWays {
		for wayName, way := range continueWays {
			t.Run(endName+" "+wayName, func(t *testing.T) {
				t.Parallel()

				h := newHarness(t)
				file := ended.leave(t, h)

				result, err := way(t, h)(file, RunContinues(testRun))

				if ended.message == "" {
					require.NoError(t, err)
					assert.Equal(t, testItem, result.Item)
				} else {
					require.ErrorContains(t, err, ended.message)
				}

				assert.Len(t, rowsOf(t, h.client(t, testVersion), testItem), 1)
			})
		}
	}
}

func TestRunContinues_ACanceledRunDoesNotGiveTheResultOfANewerRun(t *testing.T) {
	t.Parallel()

	for name, way := range continueWays {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			canceledRun(t, h)
			file := ranToTheEnd(joinFlow, false)(t, h)
			require.Len(t, rowsOf(t, h.client(t, testVersion), testItem), 2)

			_, err := way(t, h)(file, RunContinues(testRun))

			require.ErrorContains(t, err, testRun)
			assert.Len(t, rowsOf(t, h.client(t, testVersion), testItem), 2)
		})
	}
}

func TestRunContinues_ARunThatTheStoreDoesNotHoldIsRefusedAndNoAttemptStarts(t *testing.T) {
	t.Parallel()

	for name, way := range continueWays {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)

			_, err := way(t, h)(writeFlow(t, bodyFlow(joinFlow)), RunContinues(testRun))

			require.ErrorIs(t, err, errNoRunID)
			assert.Empty(t, rowsOf(t, h.client(t, testVersion), testItem))
		})
	}
}

func TestRunContinues_ARunOfAnotherProjectIsRefused(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	file := ranToTheEnd(joinFlow, false)(t, h)

	_, err := h.engine(t).RunFile(testItem, "other", file, modeOff(), RunContinues(testRun))

	require.ErrorIs(t, err, errProjectConflict)
}

func TestRunContinues_AnOpenRunIsJoinedUntilItEnds(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	file := askingFlow(t)
	interrupted(t, h, file)

	engine := h.engine(t)
	client := h.client(t, testVersion)
	done := startFile(engine, testItem, testProject, file, RunContinues(testRun))

	waitOn(t, ownerAsks(t, h))
	require.NoError(t, client.Reply(testItem, Reply{Text: "go"}))
	require.NoError(t, receive(t, done).err)
	assert.Len(t, rowsOf(t, client, testItem), 1)
}

func TestRunContinues_AnOpenRunOfAnotherBuildMovesToThisBuildFirst(t *testing.T) {
	t.Parallel()

	h, file := otherBuildRun(t)
	engine := h.engine(t)
	client := h.client(t, otherBuild)

	startFile(engine, testItem, testProject, file, RunContinues(testRun))

	waitOn(t, condition(func() bool {
		last, err := client.newest(testItem)

		return err == nil && last.Status.ApplicationVersion == client.version
	}))
	assert.Len(t, rowsOf(t, client, testItem), 1)
}

func TestRunContinues_AnEngineOfAnotherBuildRefusesAnOpenRunAndNotAnEndedOne(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	file := askingFlow(t)
	interrupted(t, h, file)

	h.opts.Version = "v2"
	h.engine(t)

	client := h.client(t, testVersion)

	_, err := client.JoinRun(t.Context(), testItem, testProject, file, modeOff(), RunContinues(testRun))
	require.ErrorIs(t, err, errOtherBuild)

	ended := newHarness(t)
	file = ranToTheEnd(joinFlow, false)(t, ended)
	ended.opts.Version = "v2"
	ended.engine(t)

	_, err = ended.client(t, testVersion).JoinRun(t.Context(), testItem, testProject, file, modeOff(), RunContinues(testRun))
	require.NoError(t, err, "the store holds the result, so no engine has to run the item")
}

func TestRunContinues_AnEndedRunOfAnotherBuildGivesItsEndWithNoMove(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	file := ranToTheEnd(joinFlow, false)(t, h)
	h.opts.Version = otherBuild

	result, err := h.engine(t).RunFile(testItem, testProject, file, modeOff(), RunContinues(testRun))

	require.NoError(t, err)
	assert.Equal(t, testItem, result.Item)
	assert.Len(t, rowsOf(t, h.client(t, testVersion), testItem), 1)
}

func TestRunContinues_AStartThatNamesNoRunStartsTheNextAttemptOfAFinishedItem(t *testing.T) {
	t.Parallel()

	for name, way := range continueWays {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			file := ranToTheEnd(joinFlow, false)(t, h)

			_, err := way(t, h)(file, RunContinues(""))

			require.NoError(t, err)
			assert.Len(t, rowsOf(t, h.client(t, testVersion), testItem), 2)
		})
	}
}

func TestRunContinues_TheStoredInputDoesNotHoldTheInstruction(t *testing.T) {
	t.Parallel()

	in := ItemInput{Item: testItem, Project: testProject, Sandbox: model.SandboxOff}
	plain, err := json.Marshal(in)
	require.NoError(t, err)

	RunContinues(testRun)(&in)

	named, err := json.Marshal(in)
	require.NoError(t, err)
	assert.JSONEq(t, string(plain), string(named), "a run that an earlier build stored reads as before")
}

func TestResult_TheStopOfTheEngineNeverGivesTheResultOfANewerRun(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	canceledRun(t, h)
	ranToTheEnd(joinFlow, false)(t, h)

	_, err := h.engine(t).result(stoppedHandle{}, testItem)

	require.ErrorIs(t, err, errEngineStopped, "run 1 was canceled, and run 2 is not the run that the call waited for")
}

func TestEngineWatch_TheErrorOfAStoppedEngineNamesTheRunThatTheCallWaitedFor(t *testing.T) {
	t.Parallel()

	watch := engineWatch{dir: t.TempDir(), item: testItem, run: "round-main-r1-p2"}

	err := watch.check()

	require.ErrorIs(t, err, EngineGoneError{Run: "round-main-r1-p2"})
	require.EqualError(t, err, "the engine stopped before the run ended")
}
