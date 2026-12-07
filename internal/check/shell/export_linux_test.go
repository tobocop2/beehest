//go:build linux

package shell

import "golang.org/x/sys/unix"

// FolderTypeListed returns the file system type number of a folder, and whether the probe knows that type to tell case apart.
func FolderTypeListed(dir string) (int64, bool) {
	var st unix.Statfs_t

	err := unix.Statfs(dir, &st)
	fsType := int64(st.Type) & magicMask

	return fsType, err == nil && tellsCaseApart(fsType)
}
