package cli_test

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/ledger"
)

const roundTestBase = "integration/r2"

func noOpenRound() error { return fmt.Errorf("%w %s", ledger.ErrNoRound, roundTestBase) }

// bare runs the command line with no --config flag, which the round group itself does not take.
func (rig *flowRig) bare(t *testing.T, args ...string) (int, string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	code := cli.Execute(t.Context(), args, cli.BuildInfo{Modules: modules(), Registry: registry(), Version: "v9", Flow: rig.factory()}, rig.env, &stdout, &stderr)

	return code, stdout.String(), stderr.String()
}

func TestRound_TheGroupAndEachCommandShowTheirHelp(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{{"round"}, {"round", "--help"}, {"round", "continue", "--help"}, {"round", "close", "--help"}, {"round", "restart", "--help"}} {
		code, stdout, stderr := newRig(t).bare(t, args...)
		require.Equal(t, 0, code, stderr)
		assert.Contains(t, stdout, "beehest round", "the help of %v", args)
	}
}

func TestRound_EachCommandThatTakesABaseHasTheStreamFlagAndTheCheckHelpNamesTheStreamItem(t *testing.T) {
	t.Parallel()

	for _, command := range []string{"continue", "restart", "close"} {
		code, stdout, stderr := newRig(t).bare(t, "round", command, "--help")
		require.Equal(t, 0, code, stderr)
		assert.Contains(t, stdout, "--stream string", command)
		assert.Contains(t, strings.Join(strings.Fields(stdout), " "), "With --stream <name>", "the long help of "+command+" says what the flag does")
	}

	code, stdout, stderr := newRig(t).bare(t, "check", "workflow", "--help")
	require.Equal(t, 0, code, stderr)
	assert.Contains(t, strings.Join(strings.Fields(stdout), " "), "stream/<name>/<base> in a project with streams")
}

func TestRound_ACommandThatTheGroupDoesNotHaveIsRefusedAsUnknown(t *testing.T) {
	t.Parallel()

	rig := newRig(t)

	code, stdout, stderr := rig.bare(t, "round", "reopen", roundTestBase)
	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, `unknown command "reopen" for "beehest round"`)
	assert.Empty(t, rig.steering.calls)
}

func TestRound_ABaseThatIsNoBranchNameIsRefusedBeforeTheStateFolderOpens(t *testing.T) {
	t.Parallel()

	for name, args := range map[string][]string{
		"close bad base":    {"round", "close", "bad base"},
		"continue bad base": {"round", "continue", "bad base"},
		"restart bad base":  {"round", "restart", "bad base"},
		"close no base":     {"round", "close"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newRig(t)

			code, _, stderr := rig.execute(t.Context(), args...)
			assert.Equal(t, 1, code)
			assert.Regexp(t, `"bad base" is not a branch name|give the base branch of the round first`, stderr)
			assert.Empty(t, rig.steering.calls)
		})
	}
}

func TestRoundClose_ClosesTheOpenRoundAndNamesItsNumber(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.round = 3

	code, stdout, stderr := rig.execute(t.Context(), "round", "close", roundTestBase)
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "Round 3 of base integration/r2 is closed.\n", stdout)
	assert.Equal(t, []string{"close-round " + roundTestBase}, rig.steering.calls)
}

func TestRoundClose_ABaseWithNoOpenRoundIsRefusedAndNamesTheCommandThatStartsOne(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.roundErr = noOpenRound()

	code, stdout, stderr := rig.execute(t.Context(), "round", "close", roundTestBase)
	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, "no open round on the base integration/r2. Start a round with beehest round continue integration/r2 --workflow <file>")
}

func TestRoundContinue_ABaseWithNoOpenRoundAndNoWorkflowIsRefusedAndRunsNothing(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.roundErr = noOpenRound()

	code, _, stderr := rig.execute(t.Context(), "round", "continue", roundTestBase)
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "no open round on the base integration/r2. Start a round with beehest round continue integration/r2 --workflow <file>")
	assert.Empty(t, rig.runner.items)
	assert.Zero(t, rig.engines)
}

func TestRoundContinue_ARoundThatCannotBeReadStopsBeforeTheRun(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.roundErr = errFake

	code, _, stderr := rig.execute(t.Context(), "round", "continue", roundTestBase)
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, errFake.Error())
	assert.NotContains(t, stderr, "Start a round", "only a base with no open round gets the start command")
	assert.Empty(t, rig.runner.items)
}

func TestRoundContinue_AnOpenRoundRunsTheRoundItemWithThePinnedFile(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.round = 1
	rig.steering.openRun = true
	rig.steering.pinned = rig.file

	code, stdout, stderr := rig.execute(t.Context(), "round", "continue", roundTestBase)
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "item round/integration/r2 continues its open run with its pinned file "+rig.file+"\nitem round/integration/r2 finished\n", stdout)
	assert.Equal(t, []string{"round/integration/r2@p"}, rig.runner.items)
	assert.Equal(t, "open-round "+roundTestBase, rig.steering.calls[0], "the command reads the round before it runs the item")
}

func TestRoundContinue_AWorkflowFileStartsTheRoundOfAProjectWithoutAnOpenRound(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.roundErr = noOpenRound()
	// A second project makes the project argument the only way to name q.
	writeConfig(t, rig.dir, "projects/q.star", validProject)

	code, stdout, stderr := rig.execute(t.Context(), "round", "continue", roundTestBase, "q", "--workflow", rig.file)
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "item round/integration/r2 finished\n", stdout)
	assert.Equal(t, []string{"round/integration/r2@q"}, rig.runner.items)
	assert.NotContains(t, rig.steering.calls, "open-round "+roundTestBase, "a named file starts the round without the ledger read")
}

func TestRoundRestart_ABaseWithNoOpenRoundIsRefusedNamedAndRunsNothing(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.roundErr = noOpenRound()

	code, _, stderr := rig.execute(t.Context(), "round", "restart", roundTestBase)
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "no open round on the base integration/r2. Start a round with beehest round continue integration/r2 --workflow <file>")
	assert.Equal(t, []string{"restart-round " + roundTestBase}, rig.steering.calls)
	assert.Empty(t, rig.runner.items)
	assert.Zero(t, rig.engines)
}

func TestRoundRestart_AStopThatFailsRunsNothing(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.roundErr = errFake

	code, _, stderr := rig.execute(t.Context(), "round", "restart", roundTestBase)
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, errFake.Error())
	assert.NotContains(t, stderr, "Start a round", "only a base with no open round gets the start command")
	assert.Empty(t, rig.runner.items)
}

func TestRoundRestart_AsksTheClientToStopTheStrandedRunThenRunsTheRoundItemOnTheNamedFile(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.round = 1

	code, stdout, stderr := rig.execute(t.Context(), "round", "restart", roundTestBase, "p", "--workflow", rig.file)
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "item round/integration/r2 finished\n", stdout)
	assert.Equal(t, []string{"round/integration/r2@p"}, rig.runner.items)
	assert.Equal(t, "restart-round "+roundTestBase, rig.steering.calls[0], "the command stops the stranded run before it runs the item")
}

func TestRound_ABuildWithNoEngineHasCloseAndNoContinue(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	factory := rig.factory()
	factory.Engine = nil
	info := cli.BuildInfo{Modules: modules(), Registry: registry(), Version: "v9", Flow: factory}

	var stdout, stderr bytes.Buffer

	code := cli.Execute(t.Context(), []string{"round", "continue", roundTestBase}, info, rig.env, &stdout, &stderr)
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr.String(), `unknown command "continue" for "beehest round"`)

	stdout.Reset()
	stderr.Reset()

	code = cli.Execute(t.Context(), []string{"round", "close", "--help"}, info, rig.env, &stdout, &stderr)
	require.Equal(t, 0, code, stderr.String())
	assert.Contains(t, stdout.String(), "beehest round close")
}

func TestRoundClose_AStreamClosesTheRoundOfThatStreamOfTheBase(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.round = 3

	code, stdout, stderr := rig.execute(t.Context(), "round", "close", roundTestBase, "--stream", "land")
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "Round 3 of base integration/r2 (stream land) is closed.\n", stdout)
	assert.Equal(t, []string{"close-round land:" + roundTestBase}, rig.steering.calls)
}

func TestRoundClose_AStreamWithNoOpenRoundIsRefusedAndNamesTheStreamCommand(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.roundErr = noOpenRound()

	code, _, stderr := rig.execute(t.Context(), "round", "close", roundTestBase, "--stream", "land")
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "Start a round with beehest round continue integration/r2 --stream land --workflow <file>")
}

func TestRoundContinue_AStreamRunsTheStreamItemOfTheBase(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.round = 1
	rig.steering.openRun = true
	rig.steering.pinned = rig.file

	code, stdout, stderr := rig.execute(t.Context(), "round", "continue", roundTestBase, "--stream", "land")
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "item stream/land/integration/r2 continues its open run with its pinned file "+rig.file+"\nitem stream/land/integration/r2 finished\n", stdout)
	assert.Equal(t, []string{"stream/land/integration/r2@p"}, rig.runner.items)
	assert.Equal(t, "open-round land:"+roundTestBase, rig.steering.calls[0], "the command reads the round of the stream")
}

func TestRoundRestart_AStreamRestartsTheRoundOfThatStream(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.round = 1

	code, stdout, stderr := rig.execute(t.Context(), "round", "restart", roundTestBase, "p", "--stream", "build", "--workflow", rig.file)
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "item stream/build/integration/r2 finished\n", stdout)
	assert.Equal(t, []string{"stream/build/integration/r2@p"}, rig.runner.items)
	assert.Equal(t, "restart-round build:"+roundTestBase, rig.steering.calls[0])
}

func TestRoundCommands_AStreamThatIsNoStreamNameIsRefusedAndTouchesNothing(t *testing.T) {
	t.Parallel()

	for _, command := range []string{"close", "continue", "restart"} {
		rig := newRig(t)

		code, _, stderr := rig.execute(t.Context(), "round", command, roundTestBase, "--stream", "a/b")
		assert.Equal(t, 1, code, command)
		assert.Contains(t, stderr, `"a/b" is not a stream name`, command)
		assert.Empty(t, rig.steering.calls, command)
		assert.Empty(t, rig.runner.items, command)
	}
}
