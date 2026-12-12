package cli

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
)

func TestEngineOptions_TheConcurrencyModeOfTheConfigReachesTheOptions(t *testing.T) {
	t.Parallel()

	cfg := config.DefaultConfig()
	cfg.Agents.Concurrency = config.ConcurrencyAdaptive

	assert.Equal(t, config.ConcurrencyAdaptive, flowCommands{}.engineOptions(cfg, "/state").Concurrency)
}

func TestEngineOptions_TheReapLeftoversSettingOfTheConfigReachesTheOptions(t *testing.T) {
	t.Parallel()

	cfg := config.DefaultConfig()

	opts, err := flowCommands{}.digestedOptions(cfg, "/state")
	require.NoError(t, err)
	assert.True(t, opts.ReapLeftovers, "the default config reaches the engine with the setting on")

	cfg.Agents.ReapLeftovers = false

	opts, err = flowCommands{}.digestedOptions(cfg, "/state")
	require.NoError(t, err)
	assert.False(t, opts.ReapLeftovers)
}

func TestDigestedOptions_TheDigestOfTheConfigReachesTheOptions(t *testing.T) {
	t.Parallel()

	cfg := config.DefaultConfig()
	want, err := config.Digest(cfg)
	require.NoError(t, err)

	opts, err := flowCommands{}.digestedOptions(cfg, "/state")

	require.NoError(t, err)
	assert.NotEmpty(t, opts.ConfigDigest)
	assert.Equal(t, want, opts.ConfigDigest)

	cfg.Agents.MaxConcurrent++
	changed, err := flowCommands{}.digestedOptions(cfg, "/state")

	require.NoError(t, err)
	assert.NotEqual(t, opts.ConfigDigest, changed.ConfigDigest, "a changed value gives another digest")
}

func TestDigestedOptions_AConfigThatCannotBeEncodedIsRefused(t *testing.T) {
	t.Parallel()

	cfg := config.DefaultConfig()
	cfg.Pools["claude"] = config.Pool{"five_hour": math.NaN()}

	_, err := flowCommands{}.digestedOptions(cfg, "/state")

	require.ErrorContains(t, err, "digest the config")
}

func TestEngineOptions_TheItemsQueuesReachTheHighestMaxSpawnDepthOfTheProjects(t *testing.T) {
	t.Parallel()

	projects := map[string]config.Project{
		"a": {Project: model.Project{MaxSpawnDepth: 2}},
		"b": {Project: model.Project{MaxSpawnDepth: 5}},
		"c": {Project: model.Project{MaxSpawnDepth: 1}},
	}

	assert.Equal(t, 5, flowCommands{}.engineOptions(config.Config{Projects: projects}, "/state").MaxSpawnDepth)
	assert.Equal(t, 0, flowCommands{}.engineOptions(config.Config{}, "/state").MaxSpawnDepth, "no project gives the default of the engine")
}
