package config_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
)

const (
	oldConfigRel = ".config/beehave"
	newConfigRel = ".config/beehest"
	oldStateRel  = ".local/state/beehave"
	newStateRel  = ".local/state/beehest"
)

// oldFolderBesideNothing is the folder that an empty default path would find in the working folder.
const oldFolderBesideNothing = "beehave"

func makeFolders(t *testing.T, root string, rels ...string) {
	t.Helper()

	for _, rel := range rels {
		require.NoError(t, os.MkdirAll(filepath.Join(root, rel), 0o700))
	}
}

func TestCheckOldNames_AFolderOfTheOldNameAloneIsRefusedWithTheCommandThatMovesIt(t *testing.T) { //nolint:paralleltest // sets HOME
	tests := []struct {
		name    string
		folders []string
		oldRel  string
		newRel  string
		advice  string
	}{
		{"config_folder", []string{oldConfigRel, newStateRel}, oldConfigRel, newConfigRel, "the config folder"},
		{"state_folder", []string{newConfigRel, oldStateRel}, oldStateRel, newStateRel, "Finish or cancel the open runs with the old build"},
	}

	for _, tc := range tests { //nolint:paralleltest // sets HOME
		t.Run(tc.name, func(t *testing.T) {
			root := homeDir(t)
			makeFolders(t, root, tc.folders...)

			var warn bytes.Buffer

			err := config.CheckOldNames(map[string]string{}, "", &warn)

			require.ErrorIs(t, err, config.ErrRefused)
			require.ErrorContains(t, err, "the folder of the old name beehave")
			require.ErrorContains(t, err, tc.advice)
			require.ErrorContains(t, err, "Run: mv "+filepath.Join(root, tc.oldRel)+" "+filepath.Join(root, tc.newRel))
			require.Empty(t, warn.String(), "a refusal writes no warning")
			require.NoDirExists(t, filepath.Join(root, tc.newRel), "the check makes no new folder")
		})
	}
}

func TestCheckOldNames_TheOldAndTheNewFolderTogetherWarnOnceAndRefuseNothing(t *testing.T) { //nolint:paralleltest // sets HOME
	home := homeDir(t)
	makeFolders(t, home, oldConfigRel, newConfigRel, oldStateRel, newStateRel)

	var warn bytes.Buffer

	require.NoError(t, config.CheckOldNames(map[string]string{}, "", &warn))

	lines := strings.Split(strings.TrimSpace(warn.String()), "\n")
	require.Len(t, lines, 2, warn.String())
	require.Equal(t, "warning: the old config folder "+filepath.Join(home, oldConfigRel)+" still exists, and beehest ignores it. It uses "+filepath.Join(home, newConfigRel)+".", lines[0])
	require.Equal(t, "warning: the old state folder "+filepath.Join(home, oldStateRel)+" still exists, and beehest ignores it. It uses "+filepath.Join(home, newStateRel)+".", lines[1])
	require.DirExists(t, filepath.Join(home, oldConfigRel), "the check moves and deletes nothing")
	require.DirExists(t, filepath.Join(home, oldStateRel))
}

func TestCheckOldNames_TheNewFoldersAloneAndNoFoldersAreSilent(t *testing.T) {
	tests := []struct {
		name    string
		folders []string
	}{
		{"only_the_new_folders", []string{newConfigRel, newStateRel}},
		{"no_folder_at_all", nil},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("HOME", root)
			makeFolders(t, root, tc.folders...)

			var warn bytes.Buffer

			require.NoError(t, config.CheckOldNames(map[string]string{}, "", &warn))
			require.Empty(t, warn.String())
		})
	}
}

func TestCheckOldNames_AnExplicitChoiceSwitchesTheCheckOffForItsFolder(t *testing.T) { //nolint:paralleltest // sets HOME
	home := homeDir(t)
	makeFolders(t, home, oldConfigRel, oldStateRel)

	tests := []struct {
		name    string
		env     map[string]string
		flag    string
		refused string
		skipped string
	}{
		{"flag_names_the_config_folder", map[string]string{}, "/chosen", "the state folder", "the config folder"},
		{"variable_names_the_config_folder", map[string]string{"BEEHEST_CONFIG": "/chosen"}, "", "the state folder", "the config folder"},
		{"variable_names_the_state_folder", map[string]string{"BEEHEST_STATE_DIR": "/chosen"}, "", "the config folder", "the state folder"},
	}

	for _, tc := range tests { //nolint:paralleltest // sets HOME
		t.Run(tc.name, func(t *testing.T) {
			var warn bytes.Buffer

			err := config.CheckOldNames(tc.env, tc.flag, &warn)

			require.ErrorContains(t, err, tc.refused, "the folder that was not chosen is still checked")
			require.NotContains(t, err.Error(), tc.skipped, "the folder that was chosen is not looked at")
		})
	}

	t.Run("both_chosen_is_silent", func(t *testing.T) {
		var warn bytes.Buffer

		require.NoError(t, config.CheckOldNames(map[string]string{"BEEHEST_STATE_DIR": "/s"}, "/c", &warn))
		require.Empty(t, warn.String())
	})
}

func TestCheckOldNames_AChosenFolderWithAnOldSiblingBesideItIsNotRefused(t *testing.T) { //nolint:paralleltest // sets HOME
	tests := []struct {
		name    string
		sibling string
		env     func(root string) map[string]string
	}{
		{"config_folder_chosen_by_variable", "cfg/beehave", func(root string) map[string]string {
			return map[string]string{"BEEHEST_CONFIG": filepath.Join(root, "cfg/beehest")}
		}},
		{"state_folder_chosen_by_variable", "st/beehave", func(root string) map[string]string {
			return map[string]string{"BEEHEST_STATE_DIR": filepath.Join(root, "st/beehest")}
		}},
	}

	for _, tc := range tests { //nolint:paralleltest // sets HOME
		t.Run(tc.name, func(t *testing.T) {
			root := homeDir(t)
			makeFolders(t, root, tc.sibling)

			var warn bytes.Buffer

			require.NoError(t, config.CheckOldNames(tc.env(root), "", &warn), "the user chose this folder, so the old name beside it is not a default")
			require.Empty(t, warn.String())
		})
	}
}

func TestCheckOldNames_TheStateFolderUnderXDGStateHomeIsCheckedBesideItsNewName(t *testing.T) { //nolint:paralleltest // sets HOME
	home := homeDir(t)
	xdg := filepath.Join(home, "xdg")
	makeFolders(t, home, newConfigRel, "xdg/beehave", oldStateRel, newStateRel)

	err := config.CheckOldNames(map[string]string{"XDG_STATE_HOME": xdg}, "", &bytes.Buffer{})

	require.ErrorContains(t, err, "mv "+filepath.Join(xdg, "beehave")+" "+filepath.Join(xdg, "beehest"))
	require.NotContains(t, err.Error(), oldStateRel, "the default state folder is not the one in use")

	err = config.CheckOldNames(map[string]string{"XDG_STATE_HOME": "relative/path"}, "", &bytes.Buffer{})

	require.NoError(t, err, "a relative XDG_STATE_HOME is ignored, so the home default holds both names")
}

func TestCheckOldNames_AVariableOfTheOldNameAloneIsRefusedNamingBothNames(t *testing.T) { //nolint:paralleltest // sets HOME
	home := homeDir(t)
	makeFolders(t, home, newConfigRel, newStateRel)

	env := map[string]string{"BEEHAVE_AGENTS_MAX_RUN_BUDGET_USD": "5", "BEEHAVE_CONFIG": "/c", "BEEHEST_STATE_DIR": filepath.Join(home, newStateRel)}

	err := config.CheckOldNames(env, "", &bytes.Buffer{})

	require.ErrorIs(t, err, config.ErrRefused)
	require.Equal(t, "BEEHAVE_AGENTS_MAX_RUN_BUDGET_USD is set, and beehest reads BEEHEST_AGENTS_MAX_RUN_BUDGET_USD now. Set BEEHEST_AGENTS_MAX_RUN_BUDGET_USD to the same value and unset BEEHAVE_AGENTS_MAX_RUN_BUDGET_USD.\n"+
		"BEEHAVE_CONFIG is set, and beehest reads BEEHEST_CONFIG now. Set BEEHEST_CONFIG to the same value and unset BEEHAVE_CONFIG.", err.Error(), "one refusal lists every variable in name order")
}

func TestCheckOldNames_AVariableOfTheOldNameBesideTheNewNameWarnsAndTheNewOneWins(t *testing.T) { //nolint:paralleltest // sets HOME
	home := homeDir(t)
	makeFolders(t, home, newConfigRel, newStateRel)

	var warn bytes.Buffer

	env := map[string]string{"BEEHAVE_POOL_WEEK_MAX": "1", "BEEHEST_POOL_WEEK_MAX": "2"}

	require.NoError(t, config.CheckOldNames(env, "", &warn))
	require.Equal(t, "warning: BEEHAVE_POOL_WEEK_MAX is set, and beehest ignores it. It uses BEEHEST_POOL_WEEK_MAX.\n", warn.String())
}

func TestCheckOldNames_OtherVariablesAndEmptyOldVariablesAreSilent(t *testing.T) { //nolint:paralleltest // sets HOME
	home := homeDir(t)
	makeFolders(t, home, newConfigRel, newStateRel)

	env := map[string]string{"BEEHAVE_AGENTS_PER_LOGIN": "", "BEEHAVE": "1", "XBEEHAVE_A": "1", "BEEHEST_AGENTS_PER_LOGIN": "1"}

	var warn bytes.Buffer

	require.NoError(t, config.CheckOldNames(env, "", &warn))
	require.Empty(t, warn.String())
}

func TestCheckOldNames_AMissingHomeFolderDoesNotLookForAnOldFolderInTheWorkingFolder(t *testing.T) {
	cwd := t.TempDir()
	makeFolders(t, cwd, oldFolderBesideNothing)
	t.Chdir(cwd)
	t.Setenv("HOME", "")

	var warn bytes.Buffer

	require.NoError(t, config.CheckOldNames(map[string]string{}, "", &warn), "a default folder that cannot be found has no old folder to look for")
	require.Empty(t, warn.String())
}

func TestCheckOldNames_AMissingHomeFolderLeavesTheRefusalToTheCommandThatNeedsIt(t *testing.T) {
	t.Setenv("HOME", "")

	var warn bytes.Buffer

	require.NoError(t, config.CheckOldNames(map[string]string{}, "", &warn), "no home folder, so no default folder has an old folder beside it")
	require.NoError(t, config.CheckOldNames(map[string]string{}, "/chosen", &warn))
	require.Empty(t, warn.String())
}
