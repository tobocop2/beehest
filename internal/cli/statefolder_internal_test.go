package cli

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/check/shell"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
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

func tempEnv(dir string) map[string]string { return map[string]string{"TMPDIR": dir} }

func TestCheckTempOutsideSource_RefusesATempFolderInsideTheSourceFolder(t *testing.T) {
	t.Parallel()

	source := t.TempDir()

	tests := []struct {
		name string
		temp string
	}{
		{"temp_in_source", filepath.Join(source, "tmp")},
		{"temp_deep_in_source", filepath.Join(source, "a", "b", "tmp")},
		{"temp_is_the_source", source},
		{"unclean_temp_path", source + "/x/../tmp"},
		{"trailing_slash", filepath.Join(source, "tmp") + "/"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := checkTempOutsideSource(projectsAt(source), tempEnv(tc.temp))

			require.ErrorIs(t, err, config.ErrRefused)
			require.EqualError(t, err, "the temporary folder "+tc.temp+" is inside the source folder "+source+" of project alpha. Set TMPDIR to a folder outside the source folder.")
		})
	}
}

func TestCheckTempOutsideSource_AcceptsATempFolderOutsideTheSourceFolder(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	source := filepath.Join(parent, "src")
	projects := projectsAt(source, "https://example.test/o/n.git", "")

	for _, temp := range []string{filepath.Join(parent, "tmp"), filepath.Join(parent, "src-x"), parent} {
		require.NoError(t, checkTempOutsideSource(projects, tempEnv(temp)), temp)
	}

	require.NoError(t, checkTempOutsideSource(nil, tempEnv(source)))
}

func TestCheckTempOutsideSource_NamesTheProjectWhoseSourceHoldsTheTempFolder(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	inside := filepath.Join(parent, "second")

	err := checkTempOutsideSource(projectsAt(filepath.Join(parent, "first"), inside), tempEnv(filepath.Join(inside, "tmp")))

	require.ErrorContains(t, err, "of project beta.")
}

func TestCheckTempOutsideSource_ResolvesALinkAndARelativeTempFolder(t *testing.T) {
	base := t.TempDir()
	source := filepath.Join(base, "src")
	require.NoError(t, os.MkdirAll(filepath.Join(source, "deep"), 0o700))
	toSource := filepath.Join(base, "to-source")
	require.NoError(t, os.Symlink(source, toSource))

	require.ErrorIs(t, checkTempOutsideSource(projectsAt(source), tempEnv(filepath.Join(toSource, "tmp"))), config.ErrRefused, "a link into the source")
	require.ErrorIs(t, checkTempOutsideSource(projectsAt(toSource), tempEnv(filepath.Join(source, "tmp"))), config.ErrRefused, "a source written as a link")

	t.Chdir(source)
	require.ErrorIs(t, checkTempOutsideSource(projectsAt(source), tempEnv("deep")), config.ErrRefused, "a relative folder under the working folder")

	t.Chdir(base)
	require.NoError(t, checkTempOutsideSource(projectsAt(source), tempEnv("elsewhere")), "a relative folder beside the source")
}

func TestTempFolder_AnEmptyTMPDIRIsTheDefaultFolder(t *testing.T) {
	source := t.TempDir()
	t.Chdir(source)

	for name, env := range map[string]map[string]string{"empty": tempEnv(""), "unset": {}} {
		temp, err := tempFolder(env)

		require.NoError(t, err, name)
		require.Equal(t, "/tmp", temp, name)
		require.NoError(t, checkTempOutsideSource(projectsAt(source), env), name)
	}
}

func TestTempFolder_ARelativeTMPDIRFailsWhenTheWorkingFolderIsGone(t *testing.T) {
	gone := t.TempDir()
	t.Chdir(gone)
	require.NoError(t, os.Remove(gone))

	_, err := tempFolder(tempEnv("rel"))

	require.Error(t, err)
	require.Error(t, checkTempOutsideSource(projectsAt(t.TempDir()), tempEnv("rel")))
}

func TestWorkingFolder_ANameThatNoFolderHasIsRefused(t *testing.T) {
	t.Parallel()

	removed := filepath.Join(t.TempDir(), "removed")

	_, err := workingFolder(func() (string, error) { return removed, nil })

	require.ErrorIs(t, err, fs.ErrNotExist)
}

func TestWorkingFolder_AFolderUnderAParentThatCannotBeSearchedIsTaken(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root searches a folder of any mode")
	}

	parent := filepath.Join(t.TempDir(), "closed")
	work := filepath.Join(parent, "work")
	require.NoError(t, os.MkdirAll(work, 0o700))
	require.NoError(t, exectest.ChmodFolder(parent, 0))
	t.Cleanup(func() { assert.NoError(t, exectest.ChmodFolder(parent, 0o700)) })

	got, err := workingFolder(func() (string, error) { return work, nil })

	require.NoError(t, err)
	assert.Equal(t, work, got)
}

func TestWorkingFolder_AFailedReadIsReported(t *testing.T) {
	t.Parallel()

	_, err := workingFolder(func() (string, error) { return "", fs.ErrPermission })

	require.ErrorIs(t, err, fs.ErrPermission)
}

func TestRefuseTempInside_ACaseFoldingFileSystemMakesTheSameFolderInWhateverCase(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	projects := projectsAt(filepath.Join(base, "src"))
	env := tempEnv(filepath.Join(base, "SRC", "tmp"))

	require.ErrorIs(t, refuseTempInside(projects, env, alwaysFolds), config.ErrRefused)
	require.NoError(t, refuseTempInside(projects, env, neverFolds))
}

func TestCheckTempOutsideSource_OnAFileSystemThatFoldsCaseRefusesTheSameFolderInOtherCase(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	source := filepath.Join(base, "src")
	require.NoError(t, os.Mkdir(source, 0o700))

	if !shell.FoldsCase(source) {
		t.Skip("this file system tells case apart: the case folding of the check runs on a file system that folds case, such as the default one on macOS")
	}

	require.ErrorIs(t, checkTempOutsideSource(projectsAt(source), tempEnv(filepath.Join(base, "SRC", "tmp"))), config.ErrRefused)
}

func TestCheckTempOutsideSource_NamesTheTempFolderAsWrittenWhenItIsReachedThroughALink(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	source := filepath.Join(base, "src")
	require.NoError(t, os.Mkdir(source, 0o700))
	toSource := filepath.Join(base, "lnk")
	require.NoError(t, os.Symlink(source, toSource))
	temp := filepath.Join(toSource, "tmp")

	err := checkTempOutsideSource(projectsAt(source), tempEnv(temp))

	require.EqualError(t, err, "the temporary folder "+temp+" is inside the source folder "+source+" of project alpha. Set TMPDIR to a folder outside the source folder.")
	require.NotContains(t, err.Error(), filepath.Join(source, "tmp"), "the resolved path stays out of the message")
}

func TestCheckTempOutsideSource_AcceptsASourceFolderInsideTheTempFolder(t *testing.T) {
	t.Parallel()

	temp := t.TempDir()
	env := tempEnv(temp)

	require.NoError(t, checkTempOutsideSource(projectsAt(filepath.Join(temp, "src")), env), "a source below the temporary folder")
	require.ErrorIs(t, checkTempOutsideSource(projectsAt(temp), env), config.ErrRefused, "a source that is the temporary folder itself")
}

// caseFoldingFolder is a folder of a file system that folds case, which a job makes and names in BEEHEST_TEST_CASEFOLD_DIR.
// A run with no such folder skips: the job that sets it fails when this test does not run.
func caseFoldingFolder(t *testing.T) string {
	t.Helper()

	dir := os.Getenv("BEEHEST_TEST_CASEFOLD_DIR") //nolint:forbidigo // the job that mounts the case-folding file system names its folder in this variable
	if dir == "" {
		t.Skip("BEEHEST_TEST_CASEFOLD_DIR is not set: the checks run on a real case-folding file system in the job that sets it")
	}

	return dir
}

func TestCheckOutsideSource_OnARealCaseFoldingFileSystemRefusesTheSameFolderInOtherCase(t *testing.T) {
	t.Parallel()

	root := caseFoldingFolder(t)
	base, err := os.MkdirTemp(root, "case-")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, os.RemoveAll(base)) })

	source := filepath.Join(base, "src")
	require.NoError(t, os.Mkdir(source, 0o700))

	// A plain stat, with no help from the probe under test: the source folder must be reachable in other case.
	_, err = os.Stat(filepath.Join(base, "SRC"))
	require.NoError(t, err, "the folder %s does not fold case: BEEHEST_TEST_CASEFOLD_DIR must be a folder of a file system that folds case", base)

	err = checkTempOutsideSource(projectsAt(source), tempEnv(filepath.Join(base, "SRC", "tmp")))
	require.ErrorIs(t, err, config.ErrRefused, "the temporary folder in other case")
	require.ErrorContains(t, err, "the temporary folder "+filepath.Join(base, "SRC", "tmp")+" is inside")

	err = checkStateOutsideSource(projectsAt(source), filepath.Join(base, "SRC", "state"), map[string]string{})
	require.ErrorIs(t, err, config.ErrRefused, "the state folder in other case")
	require.ErrorContains(t, err, "the state folder "+filepath.Join(base, "SRC", "state")+" is inside")

	require.NoError(t, checkTempOutsideSource(projectsAt(source), tempEnv(filepath.Join(base, "SRC-x", "tmp"))), "a folder that only starts with the same letters")
}

func TestCheckTempOutsideSource_ReadsADotDotAfterALinkAsTheOSDoes(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	source := filepath.Join(base, "src")
	require.NoError(t, os.MkdirAll(filepath.Join(source, "deep"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(base, "far", "sub"), 0o700))
	intoSource := filepath.Join(base, "into-source")
	require.NoError(t, os.Symlink(filepath.Join(source, "deep"), intoSource))
	outOfSource := filepath.Join(source, "out-of-source")
	require.NoError(t, os.Symlink(filepath.Join(base, "far", "sub"), outOfSource))

	err := checkTempOutsideSource(projectsAt(source), tempEnv(intoSource+"/../tmp"))

	require.ErrorIs(t, err, config.ErrRefused, "the parent of the link target is the source folder")
	require.ErrorContains(t, err, "the temporary folder "+intoSource+"/../tmp is inside")
	require.NoError(t, checkTempOutsideSource(projectsAt(source), tempEnv(outOfSource+"/../tmp")), "the parent of the link target lies outside the source folder")
}
