package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
)

func TestStateDir(t *testing.T) { //nolint:paralleltest // sets HOME
	home := homeDir(t)

	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"override_wins", map[string]string{"BEEHEST_STATE_DIR": "/s", "XDG_STATE_HOME": "/x"}, "/s"},
		{"xdg_state_home", map[string]string{"XDG_STATE_HOME": "/x"}, "/x/beehest"},
		{"empty_override_is_unset", map[string]string{"BEEHEST_STATE_DIR": "", "XDG_STATE_HOME": "/x"}, "/x/beehest"},
		{"default_is_under_the_home_folder", map[string]string{}, filepath.Join(home, ".local", "state", "beehest")},
		{"override_expands_the_home_folder", map[string]string{"BEEHEST_STATE_DIR": "~/s"}, filepath.Join(home, "s")},
		{"relative_xdg_state_home_is_ignored", map[string]string{"XDG_STATE_HOME": "rel/state"}, filepath.Join(home, ".local", "state", "beehest")},
	}

	for _, tc := range tests { //nolint:paralleltest // sets HOME
		t.Run(tc.name, func(t *testing.T) {
			got, err := config.StateDir(tc.env)

			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestStateDir_RefusesARelativeOverride(t *testing.T) {
	t.Parallel()

	_, err := config.StateDir(map[string]string{"BEEHEST_STATE_DIR": "rel/state"})

	require.ErrorIs(t, err, config.ErrRefused)
	require.ErrorContains(t, err, "BEEHEST_STATE_DIR=rel/state is not an absolute path")
}

func TestStateDir_RefusesAnOverrideWithTildeAndNoHomeFolder(t *testing.T) {
	t.Setenv("HOME", "")

	_, err := config.StateDir(map[string]string{"BEEHEST_STATE_DIR": "~/s"})

	require.ErrorIs(t, err, config.ErrRefused)
}

func TestStateDir_RefusesWhenThereIsNoHomeFolder(t *testing.T) {
	t.Setenv("HOME", "")

	_, err := config.StateDir(nil)

	require.ErrorIs(t, err, config.ErrRefused)
}

func TestEnsureStateDir_CreatesTheFolderPrivate(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "a", "beehest")

	require.NoError(t, config.EnsureStateDir(dir))

	info, err := os.Stat(dir)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o700), info.Mode().Perm())
}

func TestEnsureStateDir_AcceptsAnExistingPrivateFolder(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	chmod(t, dir, 0o700)

	require.NoError(t, config.EnsureStateDir(dir))
}

func TestEnsureStateDir_RefusesAFolderTheOwnerCannotUse(t *testing.T) {
	t.Parallel()

	for _, mode := range []os.FileMode{0o000, 0o500, 0o300, 0o600, 0o100} {
		dir := t.TempDir()
		chmod(t, dir, mode)
		t.Cleanup(func() { chmod(t, dir, 0o700) })

		err := config.EnsureStateDir(dir)

		require.ErrorIs(t, err, config.ErrRefused, mode)
		require.ErrorContains(t, err, "Run: chmod 700 "+dir, mode)
	}
}

func TestEnsureStateDir_Symlinks(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	private := filepath.Join(root, "private")
	open := filepath.Join(root, "open")
	require.NoError(t, os.Mkdir(private, 0o700))
	require.NoError(t, os.Mkdir(open, 0o700))
	chmod(t, open, 0o755)

	toPrivate := filepath.Join(root, "to-private")
	toOpen := filepath.Join(root, "to-open")
	dangling := filepath.Join(root, "dangling")
	require.NoError(t, os.Symlink(private, toPrivate))
	require.NoError(t, os.Symlink(open, toOpen))
	require.NoError(t, os.Symlink(filepath.Join(root, "missing"), dangling))

	require.NoError(t, config.EnsureStateDir(toPrivate), "a link to a 0700 folder is accepted")

	err := config.EnsureStateDir(toOpen)
	require.ErrorIs(t, err, config.ErrRefused)
	require.ErrorContains(t, err, "mode 0755")

	err = config.EnsureStateDir(dangling)
	require.ErrorIs(t, err, config.ErrRefused)
	require.ErrorContains(t, err, "cannot create the state folder")
}

func TestEnsureStateDir_RefusesWiderModesWithTheFix(t *testing.T) {
	t.Parallel()

	for _, mode := range []os.FileMode{0o755, 0o750, 0o701, 0o770, 0o777} {
		dir := t.TempDir()
		chmod(t, dir, mode)

		err := config.EnsureStateDir(dir)

		require.ErrorIs(t, err, config.ErrRefused, mode)
		require.ErrorContains(t, err, "Run: chmod 700 "+dir, mode)
	}
}

func TestEnsureStateDir_RefusesAFile(t *testing.T) {
	t.Parallel()

	path := writeFile(t, filepath.Join(t.TempDir(), "state"), "x")

	err := config.EnsureStateDir(path)

	require.ErrorIs(t, err, config.ErrRefused)
	require.ErrorContains(t, err, "is not a folder")
}

func TestEnsureStateDir_RefusesAFolderBehindAClosedParent(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	chmod(t, parent, 0o000)
	t.Cleanup(func() { chmod(t, parent, 0o700) })

	err := config.EnsureStateDir(filepath.Join(parent, "beehest"))

	require.ErrorIs(t, err, config.ErrRefused)
	require.ErrorContains(t, err, "cannot read the state folder")
}

func TestEnsureStateDir_RefusesAFolderItCannotCreate(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	chmod(t, parent, 0o500)

	err := config.EnsureStateDir(filepath.Join(parent, "beehest"))

	require.ErrorIs(t, err, config.ErrRefused)
	require.ErrorContains(t, err, "BEEHEST_STATE_DIR")
}

func projectAt(source string) config.Project {
	return config.Project{Project: model.Project{Source: source}}
}

func TestCheckStateOutsideSource_RefusesAStateFolderInsideTheSourceFolder(t *testing.T) {
	t.Parallel()

	source := t.TempDir()
	projects := map[string]config.Project{"alpha": projectAt(source)}

	tests := []struct {
		name  string
		state string
	}{
		{"state_in_source", filepath.Join(source, "state")},
		{"state_deep_in_source", filepath.Join(source, "a", "b", "state")},
		{"state_is_the_source", source},
		{"unclean_state_path", source + "/x/../state"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := config.CheckStateOutsideSource(projects, tc.state, map[string]string{"BEEHEST_STATE_DIR": tc.state})

			require.ErrorIs(t, err, config.ErrRefused)
			require.EqualError(t, err, "the state folder "+tc.state+" is inside the source folder "+source+" of project alpha. Set BEEHEST_STATE_DIR to a folder outside the source folder.")
		})
	}
}

func TestCheckStateOutsideSource_AcceptsAStateFolderOutsideTheSourceFolder(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	source := filepath.Join(parent, "src")
	projects := map[string]config.Project{"alpha": projectAt(source), "beta": projectAt("https://example.test/o/n.git"), "gamma": projectAt("")}

	tests := []struct {
		name  string
		state string
	}{
		{"sibling_folder", filepath.Join(parent, "state")},
		{"name_that_starts_like_the_source", filepath.Join(parent, "src-x-state")},
		{"parent_of_the_source", parent},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			require.NoError(t, config.CheckStateOutsideSource(projects, tc.state, map[string]string{}))
		})
	}

	require.NoError(t, config.CheckStateOutsideSource(nil, source, map[string]string{}))
}

func TestCheckStateOutsideSource_ResolvesALinkInEitherPath(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	source := filepath.Join(base, "src")
	require.NoError(t, os.Mkdir(source, 0o700))
	linkToSource := filepath.Join(base, "to-source")
	require.NoError(t, os.Symlink(source, linkToSource))
	elsewhere := filepath.Join(base, "elsewhere")
	require.NoError(t, os.Mkdir(elsewhere, 0o700))
	linkOut := filepath.Join(source, "out")
	require.NoError(t, os.Symlink(elsewhere, linkOut))

	t.Run("a_state_folder_reached_through_a_link_into_the_source", func(t *testing.T) {
		t.Parallel()

		err := config.CheckStateOutsideSource(map[string]config.Project{"alpha": projectAt(source)}, filepath.Join(linkToSource, "state"), map[string]string{})

		require.ErrorIs(t, err, config.ErrRefused)
		require.ErrorContains(t, err, "is inside the source folder")
	})

	t.Run("a_source_written_as_a_link", func(t *testing.T) {
		t.Parallel()

		err := config.CheckStateOutsideSource(map[string]config.Project{"alpha": projectAt(linkToSource)}, filepath.Join(source, "state"), map[string]string{})

		require.ErrorIs(t, err, config.ErrRefused)
	})

	t.Run("a_link_inside_the_source_that_leads_out_of_it", func(t *testing.T) {
		t.Parallel()

		err := config.CheckStateOutsideSource(map[string]config.Project{"alpha": projectAt(source)}, filepath.Join(linkOut, "state"), map[string]string{})

		require.NoError(t, err)
	})
}

func TestCheckStateOutsideSource_NamesXDGStateHomeWhenThatVariableSetThePath(t *testing.T) {
	t.Parallel()

	source := t.TempDir()
	projects := map[string]config.Project{"alpha": projectAt(source)}

	err := config.CheckStateOutsideSource(projects, filepath.Join(source, "beehest"), map[string]string{"XDG_STATE_HOME": source})

	require.ErrorContains(t, err, "Set XDG_STATE_HOME to a folder outside the source folder.")

	err = config.CheckStateOutsideSource(projects, filepath.Join(source, "beehest"), map[string]string{"XDG_STATE_HOME": source, "BEEHEST_STATE_DIR": filepath.Join(source, "beehest")})

	require.ErrorContains(t, err, "Set BEEHEST_STATE_DIR to a folder")
}

func TestCheckStateOutsideSource_NamesTheProjectWhoseSourceHoldsTheStateFolderWhenAnEarlierProjectDoesNot(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	inside := filepath.Join(parent, "second")
	projects := map[string]config.Project{"alpha": projectAt(filepath.Join(parent, "first")), "beta": projectAt(inside)}

	err := config.CheckStateOutsideSource(projects, filepath.Join(inside, "state"), map[string]string{})

	require.ErrorContains(t, err, "of project beta.")
}
