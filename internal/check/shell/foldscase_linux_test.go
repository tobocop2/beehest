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

func TestFoldsAnswer_SaysNoOnlyForAKnownCaseSensitiveTypeWithNoCaseFlag(t *testing.T) {
	t.Parallel()

	errNoType := errors.New("no type")

	for name, c := range map[string]struct {
		flags   uint32
		fsType  int64
		typeErr error
		want    bool
	}{
		"casefold_flag_on_ext4":      {fsCasefoldFL, unix.EXT4_SUPER_MAGIC, nil, true},
		"casefold_flag_among_others": {fsCasefoldFL | 0x10, unix.EXT4_SUPER_MAGIC, nil, true},
		"casefold_flag_no_type":      {fsCasefoldFL, 0, errNoType, true},
		"no_flag_on_ext4":            {0x10, unix.EXT4_SUPER_MAGIC, nil, false},
		"xfs":                        {0, unix.XFS_SUPER_MAGIC, nil, false},
		"btrfs":                      {0, unix.BTRFS_SUPER_MAGIC, nil, false},
		"tmpfs":                      {0, unix.TMPFS_MAGIC, nil, false},
		"f2fs":                       {0, unix.F2FS_SUPER_MAGIC, nil, false},
		"overlayfs":                  {0, unix.OVERLAYFS_SUPER_MAGIC, nil, false},
		"bcachefs":                   {0, unix.BCACHEFS_SUPER_MAGIC, nil, false},
		"procfs":                     {0, unix.PROC_SUPER_MAGIC, nil, false},
		"sysfs":                      {0, unix.SYSFS_MAGIC, nil, false},
		"cgroup2":                    {0, unix.CGROUP2_SUPER_MAGIC, nil, false},
		"devpts":                     {0, unix.DEVPTS_SUPER_MAGIC, nil, false},
		"ramfs":                      {0, unix.RAMFS_MAGIC, nil, false},
		"vfat":                       {0, unix.MSDOS_SUPER_MAGIC, nil, true},
		"exfat":                      {0, unix.EXFAT_SUPER_MAGIC, nil, true},
		"cifs":                       {0, unix.CIFS_SUPER_MAGIC, nil, true},
		"nfs":                        {0, unix.NFS_SUPER_MAGIC, nil, true},
		"btrfs_sign_extended":        {0, unix.BTRFS_SUPER_MAGIC - 1<<32, nil, false},
		"f2fs_sign_extended":         {0, unix.F2FS_SUPER_MAGIC - 1<<32, nil, false},
		"unknown_type":               {0, 0x12345678, nil, true},
		"known_type_with_an_error":   {0, unix.EXT4_SUPER_MAGIC, errNoType, true},
	} {
		assert.Equal(t, c.want, foldsAnswer(c.flags, c.fsType, c.typeErr), name)
	}
}

func TestFoldsCase_AFolderOfProcfsHasNoFlagsAndANonFoldingTypeAnswersNo(t *testing.T) {
	t.Parallel()

	assert.False(t, FoldsCase("/proc"))
}

func TestFolderFlags_TheFolderOfTheTestsHasNoCaseFlag(t *testing.T) {
	t.Parallel()

	fd, err := unix.Open(".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	require.NoError(t, err)

	t.Cleanup(func() { require.NoError(t, unix.Close(fd)) })

	assert.Zero(t, folderFlags(fd)&fsCasefoldFL)
}

func TestFoldsCase_AFolderThatCannotBeOpenedAnswersYes(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root opens every folder: this test needs a folder that the user cannot open")
	}

	closed := t.TempDir()
	require.NoError(t, exectest.ChmodFolder(closed, 0o300))
	t.Cleanup(func() { require.NoError(t, exectest.ChmodFolder(closed, 0o700)) })

	assert.True(t, foldsCase(closed))
}
