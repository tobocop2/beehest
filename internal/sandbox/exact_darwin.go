package sandbox

import (
	"errors"

	"golang.org/x/sys/unix"
)

// openNoLink opens the clean absolute path. The kernel refuses a link at any name of it.
func openNoLink(path string) (int, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW_ANY|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ELOOP) {
		return -1, ErrLinkedPath
	}

	return fd, err
}
