//go:build linux

package shell

import (
	"errors"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/tobocop2/beehest/internal/exectest"
)

func TestFoldsAnswer_SaysYesForTheCasefoldFlagAndForTheFileSystemsThatNeverTellCaseApart(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		flags   uint32
		fsType  int64
		typeErr error
		want    bool
	}{
		"casefold_flag_on_ext4":      {fsCasefoldFL, unix.EXT4_SUPER_MAGIC, nil, true},
		"casefold_flag_among_others": {fsCasefoldFL | 0x10, unix.EXT4_SUPER_MAGIC, nil, true},
		"casefold_flag_no_type":      {fsCasefoldFL, 0, errors.New("no type"), true},
		"no_flag_on_ext4":            {0x10, unix.EXT4_SUPER_MAGIC, nil, false},
		"vfat":                       {0, unix.MSDOS_SUPER_MAGIC, nil, true},
		"exfat":                      {0, unix.EXFAT_SUPER_MAGIC, nil, true},
		"vfat_type_with_an_error":    {0, unix.MSDOS_SUPER_MAGIC, errors.New("no type"), false},
		"tmpfs":                      {0, unix.TMPFS_MAGIC, nil, false},
	} {
		assert.Equal(t, c.want, foldsAnswer(c.flags, c.fsType, c.typeErr), name)
	}
}

func TestFoldsCase_AFolderThatTheKernelCannotAskAboutAnswersFromItsFileSystemType(t *testing.T) {
	t.Parallel()

	// The folder /proc has no flags to read: the ioctl fails and the file system type decides.
	assert.False(t, FoldsCase("/proc"))
}

func TestFoldsCase_TheFolderOfTheTestsReadsItsFlagsAndAnswersNoOnAFileSystemThatTellsCaseApart(t *testing.T) {
	t.Parallel()

	assert.False(t, FoldsCase("."))
}

func TestFoldsCase_AFolderThatCannotBeOpenedAnswersNo(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root opens every folder: this test needs a folder that the user cannot open")
	}

	closed := t.TempDir()
	require.NoError(t, exectest.ChmodFolder(closed, 0o300))
	t.Cleanup(func() { require.NoError(t, exectest.ChmodFolder(closed, 0o700)) })

	assert.False(t, foldsCase(closed))
}
