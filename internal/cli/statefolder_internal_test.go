package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/check/shell"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
)

func projectsAt(sources ...string) map[string]config.Project {
	projects := map[string]config.Project{}
	names := []string{"alpha", "beta", "gamma"}

	for i, source := range sources {
		projects[names[i]] = config.Project{Project: model.Project{Source: source}}
	}

	return projects
}

func neverFolds(string) bool { return false }

func alwaysFolds(string) bool { return true }

func TestCheckStateOutsideSource_RefusesAStateFolderInsideTheSourceFolder(t *testing.T) {
	t.Parallel()

	source := t.TempDir()

	tests := []struct {
		name  string
		state string
	}{
		{"state_in_source", filepath.Join(source, "state")},
		{"state_deep_in_source", filepath.Join(source, "a", "b", "state")},
		{"state_is_the_source", source},
		{"unclean_state_path", source + "/x/../state"},
		{"trailing_slash", filepath.Join(source, "state") + "/"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := checkStateOutsideSource(projectsAt(source), tc.state, map[string]string{})

			require.ErrorIs(t, err, config.ErrRefused)
			require.EqualError(t, err, "the state folder "+tc.state+" is inside the source folder "+source+" of project alpha. Set BEEHEST_STATE_DIR to a folder outside the source folder.")
		})
	}

	require.ErrorContains(t, checkStateOutsideSource(projectsAt(source+"/"), filepath.Join(source, "state"), map[string]string{}), "is inside the source folder")
}

func TestCheckStateOutsideSource_AcceptsAStateFolderOutsideTheSourceFolder(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	source := filepath.Join(parent, "src")
	projects := projectsAt(source, "https://example.test/o/n.git", "")

	for _, state := range []string{filepath.Join(parent, "state"), filepath.Join(parent, "src-x-state"), parent} {
		require.NoError(t, checkStateOutsideSource(projects, state, map[string]string{}), state)
	}

	require.NoError(t, checkStateOutsideSource(nil, source, map[string]string{}))
}

func TestCheckStateOutsideSource_NamesTheProjectWhoseSourceHoldsTheStateFolder(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	inside := filepath.Join(parent, "second")

	err := checkStateOutsideSource(projectsAt(filepath.Join(parent, "first"), inside), filepath.Join(inside, "state"), map[string]string{})

	require.ErrorContains(t, err, "of project beta.")
}

func TestCheckStateOutsideSource_ResolvesTheLinksOfBothPathsAsTheOSDoes(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	source := filepath.Join(base, "src")
	require.NoError(t, os.MkdirAll(filepath.Join(source, "deep"), 0o700))
	require.NoError(t, os.Mkdir(filepath.Join(base, "elsewhere"), 0o700))
	toSource := filepath.Join(base, "to-source")
	require.NoError(t, os.Symlink(source, toSource))
	toDeep := filepath.Join(base, "elsewhere", "link")
	require.NoError(t, os.Symlink(filepath.Join(source, "deep"), toDeep))
	dangling := filepath.Join(base, "dangling")
	require.NoError(t, os.Symlink(filepath.Join(source, "later"), dangling))
	first := filepath.Join(base, "first")
	require.NoError(t, os.Symlink(filepath.Join(source, "deep"), first))
	second := filepath.Join(base, "second")
	require.NoError(t, os.Symlink(first, second))
	leavesSource := filepath.Join(source, "out")
	require.NoError(t, os.Symlink(filepath.Join(base, "elsewhere"), leavesSource))

	refused := map[string]string{
		"state_reached_through_a_link_into_the_source": filepath.Join(toSource, "state"),
		"dot_dot_after_a_link_into_the_source":         toDeep + "/../state",
		"dangling_link_into_the_source":                filepath.Join(dangling, "state"),
		"chain_of_links":                               second,
	}

	for name, state := range refused {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, checkStateOutsideSource(projectsAt(source), state, map[string]string{}), config.ErrRefused)
		})
	}

	t.Run("source_written_as_a_link", func(t *testing.T) {
		t.Parallel()

		require.ErrorIs(t, checkStateOutsideSource(projectsAt(toSource), filepath.Join(source, "state"), map[string]string{}), config.ErrRefused)
	})

	t.Run("link_inside_the_source_that_leads_out_of_it", func(t *testing.T) {
		t.Parallel()

		require.NoError(t, checkStateOutsideSource(projectsAt(source), filepath.Join(leavesSource, "state"), map[string]string{}))
	})
}

func TestRefuseStateInside_ACaseFoldingFileSystemMakesTheSameFolderInWhateverCase(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	projects := projectsAt(filepath.Join(base, "src"))
	state := filepath.Join(base, "SRC", "state")

	require.ErrorIs(t, refuseStateInside(projects, state, map[string]string{}, alwaysFolds), config.ErrRefused)
	require.NoError(t, refuseStateInside(projects, state, map[string]string{}, neverFolds))
}

func TestCheckStateOutsideSource_OnAFileSystemThatFoldsCaseRefusesTheSameFolderInOtherCase(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	source := filepath.Join(base, "src")
	require.NoError(t, os.Mkdir(source, 0o700))

	if !shell.FoldsCase(source) {
		t.Skip("this file system tells case apart: the case folding of the check runs on a file system that folds case, such as the default one on macOS")
	}

	require.ErrorIs(t, checkStateOutsideSource(projectsAt(source), filepath.Join(base, "SRC", "state"), map[string]string{}), config.ErrRefused)
}
