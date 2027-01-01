package config_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestMergeHolders_AreTheHoldersOfTheProjectFile(t *testing.T) {
	t.Parallel()

	for value, want := range map[string]model.MergeHolders{"": "", `, merge_holders = "anyone"`: model.HoldersAnyone, `, merge_holders = "related"`: model.HoldersRelated} {
		project, problems := loadProjectText(t, call(goodProject+value))

		require.Empty(t, problems, value)
		assert.Equal(t, want, project.MergeHolders, value)
	}
}

func TestMergeHolders_AnyOtherValueIsRefused(t *testing.T) {
	t.Parallel()

	for _, value := range []string{`""`, `"maintainers"`, `True`, `["related"]`} {
		_, problems := loadProjectText(t, call(goodProject+", merge_holders = "+value))

		require.Len(t, problems, 1, value)
		require.ErrorContains(t, problems[0], "merge_holders", value)
	}
}

func TestDigest_AProjectWithNoMergeHoldersHasNoSuchKeyAndASettingChangesTheDigest(t *testing.T) { //nolint:paralleltest // sets HOME
	homeDir(t)

	bare, err := json.Marshal(model.Project{})
	require.NoError(t, err)
	assert.NotContains(t, string(bare), "MergeHolders", "an open run of a project with no key keeps its digest")

	dir := t.TempDir()

	assert.NotEqual(t, digestOfFolder(t, dir, call(goodProject)), digestOfFolder(t, dir, call(goodProject+`, merge_holders = "related"`)))
}
