//go:build linux

package shell

import "golang.org/x/sys/unix"

// fsCasefoldFL is FS_CASEFOLD_FL of linux/fs.h: the folder folds case, as set by chattr +F on ext4 and f2fs.
const fsCasefoldFL = 0x40000000

// magicMask keeps the 32 bits of a file system type number, which a 32-bit statfs reports as a negative number.
const magicMask = 0xffffffff

// foldsCase asks the kernel whether the folder dir ignores case: the case flag of the folder, or a file system type not known to tell case apart.
func foldsCase(dir string) bool {
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return true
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

	return int64(st.Type) & magicMask, err
}

// foldsAnswer says yes for the case flag, and for every file system type that is not known to tell case apart, and when the type is unknown.
func foldsAnswer(flags uint32, fsType int64, typeErr error) bool {
	return flags&fsCasefoldFL != 0 || typeErr != nil || !tellsCaseApart(fsType)
}

// tellsCaseApart reports whether a file system type is known to tell case apart in a folder with no case flag, by the magic numbers of linux/magic.h.
func tellsCaseApart(fsType int64) bool {
	switch fsType {
	case unix.EXT4_SUPER_MAGIC, unix.XFS_SUPER_MAGIC, unix.BTRFS_SUPER_MAGIC, unix.TMPFS_MAGIC, unix.F2FS_SUPER_MAGIC,
		unix.OVERLAYFS_SUPER_MAGIC, unix.BCACHEFS_SUPER_MAGIC, unix.PROC_SUPER_MAGIC, unix.SYSFS_MAGIC,
		unix.CGROUP2_SUPER_MAGIC, unix.DEVPTS_SUPER_MAGIC, unix.RAMFS_MAGIC:
		return true
	}

	return false
}
