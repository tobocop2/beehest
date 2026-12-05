package flow

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests run the round steps of the example: the integration pull request, the cut of the next round and the record of the base reds.

// commandsNamed returns the command lines of the run whose program is the first word.
func commandsNamed(rig *roundRig, first string) []string {
	var lines []string

	for _, line := range rig.h.commands.ran() {
		if strings.HasPrefix(line, first+" ") || line == first {
			lines = append(lines, line)
		}
	}

	return lines
}

// integrationState makes the integration tool answer with the pull request 9 in the state.
func integrationState(rig *roundRig, state string) {
	previous := rig.h.commands.reply
	rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if request.Run[0] == integrationProgram {
			return CommandOutput{Stdout: "pr=9 state=" + state + "\n"}, nil
		}

		return previous(request)
	}
}

func TestRound_TheRoundAsksTheToolForTheIntegrationPullRequestFromTheRoundBaseIntoTheTrunk(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "")
	rig.setRound("base", "integration")
	rig.setRound("integration_pr", json.Number("9"))

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []string{"integration_pull --base integration --into main --pr 9 --title Integration round integration: {count} merged pull requests"}, commandsNamed(rig, integrationProgram))
}

func TestRound_AnIntegrationLineWithNoPullRequestNumberStopsTheRun(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "")
	previous := rig.h.commands.reply
	rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if request.Run[0] == integrationProgram {
			return CommandOutput{Stdout: "garbage\n"}, nil
		}

		return previous(request)
	}

	_, err := rig.run(t)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "gave no pull request number")
}

func TestRound_TheNextRoundIsCutFromTheOldBaseAndTheIntegrationPullRequestOnceItMerged(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "")
	rig.setRound("base", "integration")
	rig.setRound("next_base", "round-v")
	rig.setRound("integration_pr", json.Number("9"))
	integrationState(rig, "MERGED")

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []string{"round_cut --old integration --new round-v --pr 9 --trunk main"}, commandsNamed(rig, cutProgram))
}

// vars.round.integration_pr 0 lets the tool find the integration pull request, so the cut takes the number that the tool printed.
func TestRound_ARoundWithNoIntegrationNumberCutsWithTheNumberThatTheToolFound(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "")
	rig.setRound("base", "integration")
	rig.setRound("next_base", "round-v")
	integrationState(rig, "MERGED")

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []string{"round_cut --old integration --new round-v --pr 9 --trunk main"}, commandsNamed(rig, cutProgram))
}

func TestRound_APassThatWaitsOverAMergedIntegrationPullRequestCutsNoNextRound(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "")
	rig.setRound("next_base", "round-v")
	mergedAfterTheFirstRead(rig)

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Empty(t, commandsNamed(rig, cutProgram), "the chain of passes never cuts: only a run of the round item does")
	require.NotEmpty(t, rig.questions)
	assert.Contains(t, rig.questions[0], "beehest round continue main")
}

func TestRound_TheCutOfTheNextRoundThatTheToolRefusesEndsTheRunWithItsReason(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "")
	rig.setRound("next_base", "round-v")
	integrationState(rig, "MERGED")

	previous := rig.h.commands.reply
	rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if request.Run[0] == cutProgram {
			return CommandOutput{RC: 2, Stdout: "REFUSE: pull request 9 is not merged"}, nil
		}

		return previous(request)
	}

	result, err := rig.run(t)

	require.NoError(t, err)
	require.NotNil(t, result.Stopped)
	assert.Equal(t, 2, result.Stopped.RC)
	assert.Contains(t, result.Stopped.Output, "is not merged")
}

func TestRound_TheBaseRedsAreOneRecordWithTheTimeAndTheTip(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		file any
		want string
	}{
		"the default file is named by the round and lies outside its folder": {nil, "BASE_REDS_FILE=../base-reds-main.md"},
		"a file of the settings is the file of the record":                   {"reds.md", "BASE_REDS_FILE=reds.md"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newRoundRig(t, "")
			rig.setRound("base_reds", []any{"lint-a", "test-b"})

			if test.file != nil {
				rig.setRound("base_reds_file", test.file)
			}

			previous := rig.h.commands.reply
			rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
				if request.Run[0] == "git" {
					return CommandOutput{Stdout: "abc123\n"}, nil
				}

				return previous(request)
			}

			_, err := rig.run(t)
			require.NoError(t, err)

			var writes []CommandRequest

			for _, request := range rig.h.commands.requests {
				if slices.ContainsFunc(request.Env, func(pair string) bool { return strings.HasPrefix(pair, "BASE_REDS_FILE=") }) {
					writes = append(writes, request)
				}
			}

			require.Len(t, writes, 1, "the record is written once, by one program")

			written := writes[0]
			assert.Equal(t, []string{"sh", "-c", `umask 022 && exec tee -- "$BASE_REDS_FILE"`}, written.Run)
			assert.Contains(t, written.Env, test.want, "the path goes in the environment of the program")
			assert.Equal(t, time.Minute, written.Timeout)
			assert.Contains(t, written.Stdin, "tip abc123 of main")
			assert.Contains(t, written.Stdin, "Measured at 20")
			assert.Contains(t, written.Stdin, "- lint-a\n- test-b\n")
			assert.Equal(t, 1, strings.Count(written.Stdin, "# Known base reds"), "one record, not a list of records")
		})
	}
}

func TestRound_ANoChildIsOpenBeforeTheRoundReadsTheIntegrationPullRequestAndWaits(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")

	_, err := rig.run(t)

	require.NoError(t, err)

	require.NotEmpty(t, commandsNamed(rig, integrationProgram), "the round reached its integration read")
	assert.Equal(t, []string{"1", "3"}, rig.kids.started())
	assert.ElementsMatch(t, rig.kids.started(), rig.kids.reviewedAtIntegration(), "every child had ended its review before the round asks the owner")
}

// roundValue is what the entry round returns: the state of the round, its base and its integration pull request.
type roundValue struct {
	State string `json:"state"`
	Base  string `json:"base"`
	PR    int    `json:"pr"`
}

// mergedAfterTheFirstRead makes the integration tool answer OPEN to its first call, which is the cut check of pass 0, and MERGED to every later call.
func mergedAfterTheFirstRead(rig *roundRig) {
	previous := rig.h.commands.reply

	var calls atomic.Int64

	rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if request.Run[0] != integrationProgram {
			return previous(request)
		}

		if calls.Add(1) == 1 {
			return CommandOutput{Stdout: "pr=9 state=OPEN\n"}, nil
		}

		return CommandOutput{Stdout: "pr=9 state=MERGED\n"}, nil
	}
}

func TestRound_AMergedIntegrationPullRequestWithANextBaseEndsWaitingAndTheContinueCutsTheNextRound(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "")
	rig.setRound("next_base", "round-v")
	mergedAfterTheFirstRead(rig)

	result, err := rig.run(t)

	require.NoError(t, err)
	assert.Empty(t, commandsNamed(rig, cutProgram), "a round that waits cuts nothing")
	require.NotEmpty(t, rig.questions, "the pass that waits says why")
	assert.Contains(t, rig.questions[0], "beehest round continue main", "the text names the command that continues the round")

	var value roundValue

	require.NoError(t, json.Unmarshal(result.Value, &value))
	assert.Equal(t, roundValue{State: "waiting", Base: "main", PR: 9}, value)

	continued, err := rig.continueRun(t)

	require.NoError(t, err)
	assert.NotEmpty(t, commandsNamed(rig, cutProgram), "the continue of a merged integration pull request cuts the next round in pass 0")
	assert.Contains(t, string(continued.Value), `"state":"cut"`, "the run of the round item ends with the cut, and asks for no pass")
}

func TestRound_TheFileOfTheExampleReadsNoEnvironmentVariable(t *testing.T) {
	t.Parallel()

	text, err := os.ReadFile(filepath.Join("..", "..", "examples", "remediation", "workflow.star"))
	require.NoError(t, err)

	assert.NotContains(t, string(text), "env(", "every setting of the round comes from the project file")
}

func TestRound_ARoundWhoseItemBaseIsNotItsBaseSettingSpawnsNoChildAndNamesBothBases(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")
	engine := rig.engine(t)
	rig.last = engine

	// The round item is round/integration/s1, and the round setting names the base main.
	chain := rig.followBase(t, engine, testRoundBase)
	_, err := rig.lastResult(engine, chain)

	require.ErrorContains(t, err, "the round item "+testRound+" has the base integration/s1, and the base given to spawn is main")
	assert.Empty(t, rig.kids.started(), "no child started")
}

func TestDryRun_TheRoundPassesExampleWalksTheRunOfTheRoundItemAndEndsClean(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	file := filepath.Join("..", "..", "examples", "round-passes", "workflow.star")

	require.NoError(t, DryRun(t.Context(), flowModules(), file, "round/main", map[string]string{}, &out), out.String())
	assert.Contains(t, out.String(), "round_pass:read#1")
	assert.Contains(t, out.String(), "next_pass:next#1")
	assert.NotContains(t, out.String(), "gather:open#1", "the run of the round item finds no open run")
}
