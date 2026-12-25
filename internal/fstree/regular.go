package fstree

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"syscall"
)

// ErrNotRegular is the refusal of a path that is not a regular file: a folder or a special file, and a link where the caller follows none.
var ErrNotRegular = errors.New("not a regular file")

// ErrTooLarge is the refusal of a file that holds more bytes than the caller reads.
var ErrTooLarge = errors.New("the file is too large")

// ReadRegular reads the regular file at path in a folder that another process can write. A link at that name is ErrNotRegular, and a file of more than
// limit bytes is ErrTooLarge.
func ReadRegular(path string, limit int64) ([]byte, error) {
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s: %w", path, ErrNotRegular)
	}

	return readRegular(path, syscall.O_NOFOLLOW, limit)
}

// ReadLinkedRegular reads the regular file at path of any size, and follows a link at that name.
func ReadLinkedRegular(path string) ([]byte, error) { return readRegular(path, 0, math.MaxInt64-1) }

// readRegular opens path with the extra flag and reads it only when it is a regular file, so it never waits for the writer of a named pipe.
func readRegular(path string, flag int, limit int64) ([]byte, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|flag, 0) //nolint:gosec // the caller names the file
	if err != nil {
		return nil, err
	}

	defer file.Close()

	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: %w", path, ErrNotRegular)
	}

	// One byte more than the limit shows that the file is too large.
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s: %w", path, ErrTooLarge)
	}

	return data, err
}
