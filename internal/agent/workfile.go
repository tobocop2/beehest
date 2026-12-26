package agent

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/tobocop2/beehest/internal/fstree"
)

// workFileLimit is the largest file of a work folder that the engine reads.
const workFileLimit = 1 << 20

// StatWorkEntry returns the path and the information of the entry rel below the work folder dir, and follows no link in rel. A missing entry is fs.ErrNotExist.
// A link is fstree.ErrNotRegular, and so is a part before the last one that is no folder. On an error, path is the part that the error is about.
func StatWorkEntry(dir, rel string) (string, fs.FileInfo, error) {
	path := dir

	var info fs.FileInfo

	for part := range strings.SplitSeq(filepath.ToSlash(rel), "/") {
		if info != nil && !info.IsDir() {
			return path, nil, fmt.Errorf("%s: %w", path, fstree.ErrNotRegular)
		}

		path = filepath.Join(path, part)

		var err error
		if info, err = statNoLink(path); err != nil {
			return path, nil, err
		}
	}

	return path, info, nil
}

// statNoLink returns the information of the entry at path, and fstree.ErrNotRegular for a link.
func statNoLink(path string) (fs.FileInfo, error) {
	info, err := os.Lstat(path)
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s: %w", path, fstree.ErrNotRegular)
	}

	return info, err
}

// ReadWorkFile reads the file rel below the work folder dir. A process of a step can write that folder, so it follows no link, never waits for a pipe and
// refuses a file of more than workFileLimit bytes. A missing file is fs.ErrNotExist. On an error, path is the part that the error is about.
func ReadWorkFile(dir, rel string) (string, []byte, error) {
	path, _, err := StatWorkEntry(dir, rel)
	if err != nil {
		return path, nil, err
	}

	raw, err := fstree.ReadRegular(path, workFileLimit)

	return path, raw, err
}

// Absent reports whether err of StatWorkEntry or ReadWorkFile says that there is no such entry.
func Absent(err error) bool { return errors.Is(err, fs.ErrNotExist) }
