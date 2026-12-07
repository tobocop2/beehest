package config_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func loadReapKey(t *testing.T, runners string, env map[string]string) (bool, string) {
	t.Helper()

	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "runners.star"), runners)

	cfg, problems := loadFolder(dir, env)

	return cfg.Agents.ReapLeftovers, problems.Error()
}

func TestConfig_TheReapLeftoversKeyIsOnByDefault(t *testing.T) {
	t.Parallel()

	on, problems := loadReapKey(t, "agents(max_turns = 3)\n", nil)

	assert.True(t, on)
	assert.Empty(t, problems)
}

func TestConfig_TheReapLeftoversKeyOfTheFileTurnsItOff(t *testing.T) {
	t.Parallel()

	on, problems := loadReapKey(t, "agents(reap_leftovers = False)\n", nil)

	assert.False(t, on)
	assert.Empty(t, problems)
}

func TestConfig_TheReapLeftoversVariableOverlaysTheFileInBothDirections(t *testing.T) {
	t.Parallel()

	off, problems := loadReapKey(t, "agents(reap_leftovers = True)\n", map[string]string{"BEEHEST_AGENTS_REAP_LEFTOVERS": "false"})
	require.Empty(t, problems)
	assert.False(t, off)

	on, problems := loadReapKey(t, "agents(reap_leftovers = False)\n", map[string]string{"BEEHEST_AGENTS_REAP_LEFTOVERS": "true"})
	require.Empty(t, problems)
	assert.True(t, on)

	kept, problems := loadReapKey(t, "agents(reap_leftovers = False)\n", map[string]string{"BEEHEST_AGENTS_REAP_LEFTOVERS": ""})
	require.Empty(t, problems)
	assert.False(t, kept, "an empty variable leaves the value of the file")
}

func TestConfig_TheReapLeftoversVariableAndTheFileGiveTheSameValue(t *testing.T) {
	t.Parallel()

	fromFile, problems := loadReapKey(t, "agents(reap_leftovers = False)\n", nil)
	require.Empty(t, problems)

	fromEnv, problems := loadReapKey(t, "agents(max_turns = 3)\n", map[string]string{"BEEHEST_AGENTS_REAP_LEFTOVERS": "false"})
	require.Empty(t, problems)

	assert.Equal(t, fromFile, fromEnv)
}

func TestConfig_AReapLeftoversVariableOtherThanTrueOrFalseIsRefusedAndNamed(t *testing.T) {
	t.Parallel()

	for _, value := range []string{"maybe", "1", "0", "TRUE", "yes"} {
		_, problems := loadReapKey(t, "agents(max_turns = 3)\n", map[string]string{"BEEHEST_AGENTS_REAP_LEFTOVERS": value})

		assert.Contains(t, problems, "BEEHEST_AGENTS_REAP_LEFTOVERS="+value, value)
	}
}

func TestConfig_AReapLeftoversOfTheFileThatIsNoBooleanIsRefusedAndNamed(t *testing.T) {
	t.Parallel()

	_, problems := loadReapKey(t, "agents(reap_leftovers = \"yes\")\n", nil)

	assert.Contains(t, problems, "reap_leftovers")
	assert.NotContains(t, problems, "unexpected keyword")
}
