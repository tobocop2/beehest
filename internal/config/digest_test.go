package config_test

import (
	"encoding/json"
	"math"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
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

func TestDigest_AProjectWithNoTrustedAuthorsHasNoSuchKeyAndAListChangesTheDigest(t *testing.T) { //nolint:paralleltest // sets HOME
	homeDir(t)

	bare, err := json.Marshal(model.Project{})
	require.NoError(t, err)
	assert.NotContains(t, string(bare), "TrustedAuthors", "an open run of a project with no list keeps its digest")

	project := call(`repo = "your-org/your-repo", tracker = "github", ` + blockTail)
	listing := func(entry string) string {
		return call(`repo = "your-org/your-repo", tracker = "github", trusted_authors = {` + entry + `}, ` + blockTail)
	}

	dir := t.TempDir()
	none := digestOfFolder(t, dir, project)
	one := digestOfFolder(t, dir, listing(`"ana": 7`))

	assert.NotEqual(t, none, one)
	assert.NotEqual(t, one, digestOfFolder(t, dir, listing(`"ana": 8`)), "another number is another account")
	assert.Equal(t, none, digestOfFolder(t, dir, project))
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

func TestDigest_TheClaimTableOfAConfigIsNotPartOfIt(t *testing.T) {
	t.Parallel()

	cfg := config.DefaultConfig()
	bare, err := config.Digest(cfg)
	require.NoError(t, err)

	cfg.Claims = claimTableOf(t,
		map[model.TrackerName]*config.Entry{"github": {Claim: config.NumbersClaim()}},
		map[string]config.Project{"a": claimProject("github", "", "", "")})

	claimed, err := config.Digest(cfg)
	require.NoError(t, err)
	assert.Equal(t, bare, claimed, "the claims come from the projects, so they add nothing to the digest")

	text, err := json.Marshal(cfg)
	require.NoError(t, err)
	assert.NotContains(t, string(text), "Claims", "the config encodes no claim table, so a digest of a run stays the digest of the same settings")
}
