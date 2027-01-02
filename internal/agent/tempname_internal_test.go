package agent

import (
	"math"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/fstree"
)

// maxPid is the largest process id of Linux (pid_max of a 64-bit kernel is 4194304).
const maxPid = 4194304

func TestTempPath_TheLongestTemporaryFolderKeepsTheCLIHomeUnderItsLimit(t *testing.T) {
	t.Parallel()

	temp := filepath.Join(shortTemp, userTempName(math.MaxUint32), fstree.Name(maxPid, fstree.Attempts-1))
	home := temp + "/claude-" + strconv.FormatUint(math.MaxUint32, 10)

	assert.LessOrEqual(t, len(home), cliTempLimit,
		"Claude Code 2.1.330 sets the TMPDIR of the shell to /tmp/claude-<uid> when <CLAUDE_CODE_TMPDIR>/claude-<uid> is over 44 bytes, which leaves the Go cache of the step in a folder that nothing removes: %s", home)
}

func TestUserTempName_WritesTheUidInBase36(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "b0", userTempName(0))
	assert.Equal(t, "bdx", userTempName(501))
	assert.Equal(t, filepath.Join(shortTemp, userTempName(os.Getuid())), StepTemps())
}

func TestUsageTempRoot_IsNotTheFolderOfTheRunsAndTheLongestPathKeepsTheCLIHomeUnderItsLimit(t *testing.T) {
	t.Parallel()

	assert.Equal(t, filepath.Join("/tmp", "u"+strconv.FormatInt(int64(os.Getuid()), 36)), UsageTempRoot(""))
	assert.Equal(t, filepath.Join("/x", "u"+strconv.FormatInt(int64(os.Getuid()), 36)), UsageTempRoot("/x"))
	assert.NotEqual(t, filepath.Join(shortTemp, userTempName(os.Getuid())), UsageTempRoot(""), "a set of folders on the root of the runs would remove the folder of a live read")

	home := filepath.Join(shortTemp, "u"+strconv.FormatInt(math.MaxUint32, 36), fstree.Name(maxPid, 0), "claude-"+strconv.FormatUint(math.MaxUint32, 10))
	assert.LessOrEqual(t, len(home), cliTempLimit, home)
}

func TestMakeTemp_MakesAFolderInTheRootAndTheReturnedFunctionRemovesIt(t *testing.T) {
	t.Parallel()

	temp, remove, err := MakeTemp(filepath.Join(t.TempDir(), "root"), nil)
	require.NoError(t, err)
	assert.DirExists(t, temp)

	remove()

	assert.NoDirExists(t, temp)
}

func TestMakeTemp_ARootThatIsAFileIsAnError(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	_, _, err := MakeTemp(file, nil)

	require.Error(t, err)
}
