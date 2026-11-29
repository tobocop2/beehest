// Package fstree removes a folder tree that holds read-only folders.
package fstree

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// ownerOnly is the mode that Remove gives each folder of the tree before its second removal.
const ownerOnly = 0o700

// Remove removes path with all it holds. When that fails, it gives the owner write and search rights on every folder and tries again, because the Go
// command extracts its module cache read-only.
func Remove(path string) error {
	if os.RemoveAll(path) == nil {
		return nil
	}

	//nolint:errcheck // a folder that cannot change mode makes the second removal fail, and that failure is returned
	_ = filepath.WalkDir(path, func(p string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.IsDir() {
			return err
		}

		return os.Chmod(p, ownerOnly) //nolint:gosec // the folder is inside a tree that the caller removes
	})

	return os.RemoveAll(path)
}

// writeBits is the owner, group and other write bits of a file mode.
const writeBits = 0o222

// ReadOnly takes the write bits from every file and folder of the tree under root, links excluded: a link keeps its target, which can lie outside the tree.
// The walk and each chmod go through a root opened on the tree, so a link that a process puts in the tree during the walk cannot lead a chmod out of it.
// The owner can give the bits back, so the mode keeps out a careless write and does not isolate a hostile one.
func ReadOnly(root string) error {
	scope, err := os.OpenRoot(root)
	if err != nil {
		return err
	}

	return errors.Join(fs.WalkDir(scope.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.Type()&fs.ModeSymlink != 0 {
			return err
		}

		info, err := entry.Info()
		if err == nil {
			err = scope.Chmod(name, info.Mode().Perm()&^writeBits)
		}

		return err
	}), scope.Close())
}
