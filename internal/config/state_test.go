package config_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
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

func TestStateInsideSource_NamesTheVariableThatMadeThePath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"override_wins", map[string]string{"BEEHEST_STATE_DIR": "/s", "XDG_STATE_HOME": "/x"}, "BEEHEST_STATE_DIR"},
		{"xdg_state_home", map[string]string{"XDG_STATE_HOME": "/x"}, "XDG_STATE_HOME"},
		{"relative_xdg_state_home_is_ignored", map[string]string{"XDG_STATE_HOME": "rel"}, "BEEHEST_STATE_DIR"},
		{"default", map[string]string{}, "BEEHEST_STATE_DIR"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := config.StateInsideSource("/a/state", "/a", "alpha", tc.env)

			require.ErrorIs(t, err, config.ErrRefused)
			require.EqualError(t, err, "the state folder /a/state is inside the source folder /a of project alpha. Set "+tc.want+" to a folder outside the source folder.")
		})
	}
}

func TestTempInsideSource_NamesTMPDIRAndTheFix(t *testing.T) {
	t.Parallel()

	err := config.TempInsideSource("/a/tmp", "/a", "alpha")

	require.ErrorIs(t, err, config.ErrRefused)
	require.EqualError(t, err, "the temporary folder /a/tmp is inside the source folder /a of project alpha. Set TMPDIR to a folder outside the source folder.")
}

func TestCheckStateDir_RefusesWhatEnsureStateDirRefusesAndWritesNothing(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	missing := filepath.Join(home, "missing")
	require.NoError(t, config.CheckStateDir(missing))
	require.NoDirExists(t, missing)

	open := filepath.Join(home, "open")
	require.NoError(t, os.Mkdir(open, 0o700))
	require.NoError(t, config.CheckStateDir(open))
	require.NoError(t, exectest.ChmodFolder(open, 0o750))

	file := filepath.Join(home, "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	for _, dir := range []string{open, file, filepath.Join(file, "below")} {
		checked := config.CheckStateDir(dir)
		require.ErrorIs(t, checked, config.ErrRefused, dir)
		require.EqualError(t, config.EnsureStateDir(dir), checked.Error(), dir)
	}
}

func TestCheckStateDir_RefusesAMissingFolderThatARunCannotMake(t *testing.T) {
	t.Parallel()

	if os.Getuid() == 0 {
		t.Skip("root writes into every folder")
	}

	home := t.TempDir()
	require.NoError(t, config.CheckStateDir(filepath.Join(home, "a", "b")))

	closed := filepath.Join(home, "closed")
	require.NoError(t, os.Mkdir(closed, 0o700))
	require.NoError(t, exectest.ChmodFolder(closed, 0o500))
	t.Cleanup(func() { require.NoError(t, exectest.ChmodFolder(closed, 0o700)) })

	dangling := filepath.Join(home, "dangling")
	require.NoError(t, os.Symlink(filepath.Join(home, "gone"), dangling))

	for dir, why := range map[string]string{
		filepath.Join(closed, "state"):        "mkdir in " + closed + ": permission denied",
		filepath.Join(closed, "a", "state"):   "mkdir in " + closed + ": permission denied",
		dangling:                              dangling + " is a link to nothing. Remove the link or create its target, or set BEEHEST_STATE_DIR.",
		filepath.Join(dangling, "a", "state"): dangling + " is a link to nothing. Remove the link or create its target, or set BEEHEST_STATE_DIR.",
	} {
		err := config.CheckStateDir(dir)
		require.ErrorIs(t, err, config.ErrRefused, dir)
		require.ErrorContains(t, err, "cannot create the state folder "+dir+": "+why, dir)
		require.EqualError(t, config.EnsureStateDir(dir), err.Error(), "a run says what doctor says")
	}

	require.NoDirExists(t, filepath.Join(home, "gone"))
}

// The owner copies the command that the refusal names. A path with a space or a quote must reach chmod as one word.
func TestCheckStateDir_TheNamedCommandRepairsAFolderWhosePathHasASpace(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "it's my state")
	require.NoError(t, os.Mkdir(dir, 0o700))
	chmod(t, dir, 0o755)

	err := config.CheckStateDir(dir)
	require.Error(t, err)

	_, command, found := strings.Cut(err.Error(), "Run: ")
	require.True(t, found, err.Error())

	out, runErr := exec.CommandContext(t.Context(), "/bin/sh", "-c", command).CombinedOutput() //nolint:gosec // G204: the command is the one under test, on a folder of the test
	require.NoError(t, runErr, string(out))
	require.NoError(t, config.CheckStateDir(dir))
}
