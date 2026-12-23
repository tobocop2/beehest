package config_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
)

func TestLoadRunners_GivesTheRunnersOfTheFileInOrderAndNoneForNoFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, config.RunnersFileName)

	got, err := config.LoadRunners(dir, registry())
	require.NoError(t, err)
	assert.Empty(t, got)

	writeFile(t, path, "runner(name = \"b\", agent = \"claude\")\nrunner(name = \"a\", agent = \"claude\")\n")
	writeFile(t, filepath.Join(dir, "projects", "broken.star"), "project(\n")

	got, err = config.LoadRunners(dir, registry())
	require.NoError(t, err, "a project file is not read")
	require.Len(t, got, 2)
	assert.Equal(t, []string{"b", "a"}, []string{got[0].Name, got[1].Name})

	writeFile(t, path, "runner(\n")

	_, err = config.LoadRunners(dir, registry())
	require.ErrorContains(t, err, config.RunnersFileName)
}

func TestLoadRunners_RefusesARegistryWithTwoDefaultsForOneWindow(t *testing.T) {
	t.Parallel()

	_, err := config.LoadRunners(t.TempDir(), twoAgentRegistry(60))

	require.ErrorContains(t, err, "daily")
}
