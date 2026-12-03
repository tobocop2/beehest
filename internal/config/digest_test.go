package config_test

import (
	"math"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
)

// digestOfFolder loads a folder with one project file and returns the digest of the config.
func digestOfFolder(t *testing.T, dir, project string) string {
	t.Helper()
	writeFile(t, filepath.Join(dir, "projects", "p.star"), project)

	cfg, problems := loadFolder(dir, nil)
	require.Empty(t, problems)

	digest, err := config.Digest(cfg)
	require.NoError(t, err)

	return digest
}

func TestDigest_ACommentOnlyEditKeepsItAndAValueEditChangesIt(t *testing.T) { //nolint:paralleltest // sets HOME
	homeDir(t)

	dir := t.TempDir()
	first := digestOfFolder(t, dir, call(goodProject+`, vars = {"tag": "OLD"}`))

	assert.Equal(t, first, digestOfFolder(t, dir, "# a comment\n"+call(goodProject+`, vars = {"tag": "OLD"}`)), "a comment is no setting")
	assert.NotEqual(t, first, digestOfFolder(t, dir, call(goodProject+`, vars = {"tag": "NEW"}`)), "a value edit is a new config")
}

func TestDigest_TheFolderPathIsNotPartOfIt(t *testing.T) { //nolint:paralleltest // sets HOME
	homeDir(t)

	project := call(goodProject + `, vars = {"tag": "OLD"}`)
	inFirst := digestOfFolder(t, t.TempDir(), project)
	inSecond := digestOfFolder(t, t.TempDir(), project)

	assert.Equal(t, inFirst, inSecond, "one content in two folders is one digest")
}

func TestDigest_AChangedValueOfAnAdapterBlockChangesIt(t *testing.T) {
	t.Parallel()

	block := func(prefix string) string {
		return call(`source = "/srv/repo", claims = "beads", beads = beads(prefix = "` + prefix + `"), ` + blockTail)
	}

	dir := t.TempDir()
	first := digestOfFolder(t, dir, block("p"))

	assert.Equal(t, first, digestOfFolder(t, dir, block("p")), "the same block value is the same digest")
	assert.NotEqual(t, first, digestOfFolder(t, dir, block("q")), "a changed block value is a new config")
}

func TestDigest_RefusesASettingThatCannotBeEncoded(t *testing.T) {
	t.Parallel()

	cfg := config.DefaultConfig()
	cfg.Pools["claude"] = config.Pool{"five_hour": math.NaN()}

	_, err := config.Digest(cfg)

	require.ErrorContains(t, err, "digest the config")
}
