package cli_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
)

func TestRun_AnEngineThatHoldsTheStateFolderGetsTheItemAndNoOwnEngineOpens(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.running = true

	code, stdout, stderr := rig.execute(t.Context(), "run", "12")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "item 12 finished\n", stdout)
	assert.Contains(t, stderr, "item 12 joins the engine that runs")
	require.Len(t, rig.steering.joined, 1)
	assert.Equal(t, "12@p "+rig.file, rig.steering.joined[0])
	assert.Zero(t, rig.engines, "a joined run builds no engine")
	assert.Empty(t, rig.runner.items)
	assert.True(t, rig.steering.closeOK)
}

func sandboxedProject() string {
	return strings.Replace(validProject, `test_report = "r.xml")`, `test_report = "r.xml", sandbox = "on")`, 1)
}

// clientProjects holds the project file of the client for each sandbox key, and the mode a run of it stores.
var clientProjects = map[string]struct {
	project string
	stored  model.SandboxMode
}{
	"key on":    {sandboxedProject(), model.SandboxOn},
	"key off":   {strings.Replace(validProject, `test_report = "r.xml")`, `test_report = "r.xml", sandbox = "off")`, 1), model.SandboxOff},
	"key unset": {validProject, model.SandboxOn},
}

func TestRun_AJoinCarriesTheSandboxModeOfTheProjectOfTheClient(t *testing.T) {
	t.Parallel()

	for name, test := range clientProjects {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newRig(t)
			writeConfig(t, rig.dir, "projects/p.star", test.project)
			rig.steering.running = true

			code, _, stderr := rig.execute(t.Context(), "run", "12")

			require.Equal(t, 0, code, stderr)
			assert.Equal(t, []model.SandboxMode{test.stored}, rig.steering.joinedSandboxes, "an unset key stores on, never an empty mode")
		})
	}
}

func TestRun_AnOwnEngineRunCarriesTheSandboxModeOfTheProject(t *testing.T) {
	t.Parallel()

	for name, test := range clientProjects {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newRig(t)
			writeConfig(t, rig.dir, "projects/p.star", test.project)

			code, _, stderr := rig.execute(t.Context(), "run", "12")

			require.Equal(t, 0, code, stderr)
			assert.Equal(t, []model.SandboxMode{test.stored}, rig.runner.sandboxes, "an unset key stores on, never an empty mode")
		})
	}
}

func TestRun_NoEngineOnTheStateFolderMeansNoJoin(t *testing.T) {
	t.Parallel()

	rig := newRig(t)

	code, _, stderr := rig.execute(t.Context(), "run", "12")

	require.Equal(t, 0, code, stderr)
	assert.Empty(t, rig.steering.joined)
	assert.Equal(t, []string{"12@p"}, rig.runner.items)
}

func TestRun_AJoinedItemThatStoppedIsAFailedRunForAScript(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.running = true
	rig.steering.joinResult = flow.ItemResult{Stopped: &flow.Stopped{Step: "gate", RC: 3}}

	code, stdout, _ := rig.execute(t.Context(), "run", "12")

	assert.Equal(t, 1, code)
	assert.Contains(t, stdout, "item 12 stopped at step gate with exit code 3")
}

func TestRun_AJoinThatFailsReportsTheErrorAndClosesTheClient(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.running = true
	rig.steering.joinErr = errFake

	code, _, stderr := rig.execute(t.Context(), "run", "12")

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, errFake.Error())
	assert.True(t, rig.steering.closeOK)
	assert.Zero(t, rig.engines, "a join that fails for another cause starts no engine")
}

func TestRun_ARefusalOfTheEngineGivesExitCodeAndNoJoinLine(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.running = true
	rig.steering.joinRefusal = errFake

	code, stdout, stderr := rig.execute(t.Context(), "run", "12")

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, errFake.Error())
	assert.NotContains(t, stderr, "joins the engine", "a refused start joined nothing")
	assert.Empty(t, stdout)
	assert.True(t, rig.steering.closeOK)
	assert.Zero(t, rig.engines, "a refusal starts no engine")
}

func TestRun_AJoinWhoseEngineStoppedTakesOverTheItemOnItsOwnEngine(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.running = true
	rig.steering.joinErr = flow.EngineGoneError{}

	code, stdout, stderr := rig.execute(t.Context(), "run", "12")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "item 12 finished\n", stdout)
	assert.Contains(t, stderr, "the engine that ran item 12 stopped; this command continues the run")
	assert.Equal(t, 1, rig.engines)
	assert.Equal(t, []string{"12@p"}, rig.runner.items)
	assert.True(t, rig.steering.closeOK)
}

func TestRun_ATakeoverThatLosesTheStateFolderJoinsTheEngineThatWonIt(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.running = true
	rig.steering.joinErrs = []error{flow.EngineGoneError{Run: "item-12-r4"}}
	rig.engineOf = func() error { return flow.ErrStateBusy }

	code, stdout, stderr := rig.execute(t.Context(), "run", "12")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "item 12 finished\n", stdout)
	assert.Equal(t, 1, strings.Count(stderr, "this command continues the run"))
	assert.Equal(t, 1, rig.engines, "the takeover tried its own engine once")
	assert.Len(t, rig.steering.joined, 2, "the first join saw the engine gone, the second joined the engine that won")
	assert.Equal(t, []string{"", "item-12-r4"}, rig.steering.joinedContinues, "the second join names the run that the first one waited for")
	assert.Empty(t, rig.runner.items)
}

func TestRun_ATakeoverOnItsOwnEngineNamesTheRunThatTheJoinWaitedFor(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.running = true
	rig.steering.joinErr = flow.EngineGoneError{Run: "item-12-r4"}

	code, _, stderr := rig.execute(t.Context(), "run", "12")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, []string{"item-12-r4"}, rig.runner.continues)
}

// openRunStarts holds the arguments of a start while run item-12-r4 is open, and the run that the start names.
var openRunStarts = map[string]struct {
	args    []string
	delayed bool
	want    string
}{
	"a plain start":                      {nil, false, "item-12-r4"},
	"a plain start of a delayed run":     {nil, true, "item-12-r4"},
	"a replace":                          {[]string{"--on-open", "replace"}, false, ""},
	"a debounce of a run that started":   {[]string{"--debounce", "30s"}, false, "item-12-r4"},
	"a debounce that extends the window": {[]string{"--debounce", "30s"}, true, ""},
}

func TestRun_AStartThatContinuesAnOpenRunNamesItAndAnyOtherStartNamesNone(t *testing.T) {
	t.Parallel()

	for name, test := range openRunStarts {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, running := range []bool{true, false} {
				rig := newRig(t)
				rig.steering.running = running
				rig.steering.pinned, rig.steering.openID, rig.steering.openDelayed = rig.file, "item-12-r4", test.delayed

				code, _, stderr := rig.execute(t.Context(), append([]string{"run", "12"}, test.args...)...)

				require.Equal(t, 0, code, stderr)
				assert.Equal(t, []string{test.want}, append(rig.steering.joinedContinues, rig.runner.continues...), "an engine runs: %t", running)
			}
		})
	}
}

func TestRun_AStartOfAnItemWithNoOpenRunNamesNone(t *testing.T) {
	t.Parallel()

	rig := newRig(t)

	code, _, stderr := rig.execute(t.Context(), "run", "12")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, []string{""}, rig.runner.continues, "the newest run of the item decides, as for any typed start")
}

func TestRun_AJoinWhoseEngineStoppedAndWhoseUserStoppedTheCommandDoesNotTakeOver(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.running = true
	rig.steering.joinErr = flow.EngineGoneError{}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	code, _, stderr := rig.execute(ctx, "run", "12")

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "run beehest run again to continue it")
	assert.Zero(t, rig.engines)
}

func TestRun_AJoinThatTheUserStopsSaysHowToContinue(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.running = true
	rig.steering.joinBlock = true

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	code, _, stderr := rig.execute(ctx, "run", "12")

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "run beehest run again to continue it")
}

func TestRun_AFailureToTellWhetherAnEngineRunsStopsTheCommand(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.runningErr = errFake

	code, _, stderr := rig.execute(t.Context(), "run", "12")

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, errFake.Error())
	assert.Zero(t, rig.engines)
	assert.True(t, rig.steering.closeOK)
}

func TestRun_AnEngineThatTakesTheStateFolderAfterTheCheckIsJoined(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.engineOf = func() error { return flow.ErrStateBusy }

	code, stdout, stderr := rig.execute(t.Context(), "run", "12")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "item 12 finished\n", stdout)
	assert.Equal(t, 1, rig.engines, "the command tried its own engine once")
	assert.Len(t, rig.steering.joined, 1)
}

func TestRun_AClientThatCannotReopenAfterTheBusyEngineIsReported(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.engineOf = func() error { return flow.ErrStateBusy }

	opens := 0
	rig.clientOf = func() error {
		opens++
		if opens == 2 {
			return errFake
		}

		return nil
	}

	code, _, stderr := rig.execute(t.Context(), "run", "12")

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, errFake.Error())
	assert.Empty(t, rig.steering.joined)
}

func TestRun_AClientThatCannotCloseAfterTheCheckStopsBeforeAnyEngineOpens(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.closeErr = errFake

	code, _, stderr := rig.execute(t.Context(), "run", "12")

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, errFake.Error())
	assert.Zero(t, rig.engines)
}
