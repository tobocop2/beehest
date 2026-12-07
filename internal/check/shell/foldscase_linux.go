//go:build linux

package shell

import "golang.org/x/sys/unix"

// fsCasefoldFL is FS_CASEFOLD_FL of linux/fs.h: the folder folds case, as set by chattr +F on ext4 and f2fs.
const fsCasefoldFL = 0x40000000

// foldsCase asks the kernel whether the folder dir ignores case: the casefold flag of the folder, or a file system type that never tells case apart.
// A folder that cannot be opened answers no.
func foldsCase(dir string) bool {
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return false
	}

	defer func() {
		_ = unix.Close(fd) // the descriptor is read only, so a failed close changes no answer
	}()

	fsType, typeErr := fileSystemType(fd)

	return foldsAnswer(folderFlags(fd), fsType, typeErr)
}

// folderFlags returns the inode flags of the open folder, or none when the file system keeps no flags.
func folderFlags(fd int) uint32 {
	var flags uint32

	if got, err := unix.IoctlGetUint32(fd, unix.FS_IOC_GETFLAGS); err == nil {
		flags = got
	}

	return flags
}

// fileSystemType returns the type number of the file system of the open folder.
func fileSystemType(fd int) (int64, error) {
	var st unix.Statfs_t

	err := unix.Fstatfs(fd, &st)

	return int64(st.Type), err
}

// foldsAnswer says yes for the casefold flag, and for the file system types that always ignore case. A type that the kernel did not give counts for nothing.
func foldsAnswer(flags uint32, fsType int64, typeErr error) bool {
	return flags&fsCasefoldFL != 0 || (typeErr == nil && alwaysFolds(fsType))
}

// alwaysFolds reports whether a file system type ignores case in every folder: vfat and msdos (MSDOS_SUPER_MAGIC) and exfat (EXFAT_SUPER_MAGIC), the magic numbers of linux/magic.h.
// ntfs3 is left out: its Linux driver tells case apart unless it is mounted with the nocase option.
func alwaysFolds(fsType int64) bool {
	return fsType == unix.MSDOS_SUPER_MAGIC || fsType == unix.EXFAT_SUPER_MAGIC
}
