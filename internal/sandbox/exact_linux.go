package sandbox

import (
	"strings"

	"golang.org/x/sys/unix"
)

// openNoLink opens the clean absolute path one name after the other, so it follows no link on any kernel. The descriptor names the path and gives no read of it.
func openNoLink(path string) (int, error) {
	fd, err := unix.Open("/", unix.O_PATH|unix.O_CLOEXEC, 0)

	for name := range strings.FieldsFuncSeq(path, func(r rune) bool { return r == '/' }) {
		if err != nil {
			return -1, err
		}

		fd, err = openIn(fd, name)
	}

	return fd, err
}

// openIn opens name in folder and closes folder. A name that is a link gives ErrLinkedPath.
func openIn(folder int, name string) (int, error) {
	fd, err := unix.Openat(folder, name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	_ = unix.Close(folder) // the descriptor names a path and holds no data

	if err != nil {
		return -1, err
	}

	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err == nil && info.Mode&unix.S_IFMT != unix.S_IFLNK {
		return fd, nil
	}

	_ = unix.Close(fd) // see above

	return -1, ErrLinkedPath
}
