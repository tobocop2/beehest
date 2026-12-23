package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/agent/codex"
	"github.com/tobocop2/beehest/internal/agent/gemini"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
)

func pickOf(t *testing.T, runners []model.Runner, read func(context.Context, model.Runner) model.Reading, busy ...string) (string, error) {
	t.Helper()

	cfg := config.Config{Projects: map[string]config.Project{"p": {}}, Runners: runners, Pools: claudePools()}

	return loginsReading(cfg, read).Pick(t.Context(), "p", "1", busy, false)
}

func TestLogins_AConfigWithOneAgentThatReportsNoUsagePicksItsRunnerAndReadsNothing(t *testing.T) {
	t.Parallel()

	for _, kind := range []model.Agent{opencode.Name, codex.Name, gemini.Name} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()

			read := func(context.Context, model.Runner) model.Reading {
				t.Error("the pick read the usage of an agent that reports none")

				return model.Unknown("read")
			}

			got, err := pickOf(t, []model.Runner{{Name: "one", Agent: kind}}, read)

			require.NoError(t, err)
			assert.Equal(t, "one", got)
		})
	}
}

func TestLogins_AnAgentThatReportsUsageWinsOverAnEarlierRunnerThatReportsNone(t *testing.T) {
	t.Parallel()

	runners := []model.Runner{{Name: "o", Agent: opencode.Name}, {Name: "c", Agent: claude.Name}}
	read := func(context.Context, model.Runner) model.Reading { return model.Known(model.Usage{}) }

	got, err := pickOf(t, runners, read)

	require.NoError(t, err)
	assert.Equal(t, "c", got)
}

func TestLogins_AFailedUsageReadOfTheOnlyClaudeRunnerStillGivesNoPick(t *testing.T) {
	t.Parallel()

	runners := []model.Runner{{Name: "c", Agent: claude.Name}, {Name: "o", Agent: opencode.Name}}
	read := func(context.Context, model.Runner) model.Reading { return model.Unknown("the read failed") }

	got, err := pickOf(t, runners, read)

	require.ErrorContains(t, err, "Unknown usage: c: the read failed")
	assert.Empty(t, got)
}

func TestLogins_ABusyRunnerWithNoUsageReportIsPassedOverUntilAllAreBusy(t *testing.T) {
	t.Parallel()

	runners := []model.Runner{{Name: "a", Agent: opencode.Name}, {Name: "b", Agent: opencode.Name}}

	for busy, want := range map[string]string{"a": "b", "b": "a"} {
		got, err := pickOf(t, runners, nil, busy)

		require.NoError(t, err)
		assert.Equal(t, want, got, "busy %s", busy)
	}

	got, err := pickOf(t, runners, nil, "a", "b")

	require.NoError(t, err)
	assert.Equal(t, "a", got)
}

func TestLogins_AnAgentWithNoUsageReportHasNoHeadroom(t *testing.T) {
	t.Parallel()

	cfg := config.Config{Runners: []model.Runner{{Name: "o", Agent: opencode.Name}}}

	assert.False(t, loginsReading(cfg, nil).Headroom(t.Context()))
}

func TestInitAgents_OnlyAnAgentThatReportsNoDollarsNeedsAPrice(t *testing.T) {
	t.Parallel()

	needs := map[model.Agent]bool{}
	for _, agent := range initAgents(agentEntries(nil)).List {
		needs[agent.Name] = agent.NeedsPrice
	}

	assert.Equal(t, map[model.Agent]bool{claude.Name: false, codex.Name: true, gemini.Name: true, opencode.Name: false}, needs)
}

func TestInitAgents_TheDefaultAgentIsTheOneOfTheRunnersAndNoneForNoRunner(t *testing.T) {
	t.Parallel()

	agents := initAgents(agentEntries(nil))

	assert.Empty(t, agents.Default(nil))
	assert.Equal(t, opencode.Name, agents.Default([]model.Runner{{Name: "o", Agent: opencode.Name}}))
}
