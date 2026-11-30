package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Tests write files through these helpers, not through os.MkdirAll, os.Mkdir, os.WriteFile and os.OpenFile, so the path of each write is opened below a root of the file system and no
// computed path is taken as a raw argument. The helpers keep the signatures of the os functions that they replace.

// withFSRoot opens the root of the file system and calls do with the absolute path of path, made relative to that root.
func withFSRoot[T any](path string, do func(root *os.Root, rel string) (T, error)) (T, error) {
	var zero T

	abs, err := filepath.Abs(path)
	if err != nil {
		return zero, err
	}

	fsRoot, err := os.OpenRoot(string(filepath.Separator))
	if err != nil {
		return zero, err
	}

	rel := strings.TrimPrefix(abs, string(filepath.Separator))
	if rel == "" {
		rel = "."
	}

	got, err := do(fsRoot, rel)

	return got, errors.Join(err, fsRoot.Close())
}

// mkdirAllAt is os.MkdirAll below a root of the file system.
func mkdirAllAt(path string, mode os.FileMode) error {
	_, err := withFSRoot(path, func(root *os.Root, rel string) (struct{}, error) {
		return struct{}{}, root.MkdirAll(rel, mode)
	})

	return err
}

// mkdirAt is os.Mkdir below a root of the file system.
func mkdirAt(path string, mode os.FileMode) error {
	_, err := withFSRoot(path, func(root *os.Root, rel string) (struct{}, error) {
		return struct{}{}, root.Mkdir(rel, mode)
	})

	return err
}

// writeFileAt is os.WriteFile below a root of the file system.
func writeFileAt(path string, data []byte, mode os.FileMode) error {
	_, err := withFSRoot(path, func(root *os.Root, rel string) (struct{}, error) {
		return struct{}{}, root.WriteFile(rel, data, mode)
	})

	return err
}

// openFileAt is os.OpenFile below a root of the file system. The file stays open after the root closes.
func openFileAt(path string, flag int, mode os.FileMode) (*os.File, error) {
	return withFSRoot(path, func(root *os.Root, rel string) (*os.File, error) {
		return root.OpenFile(rel, flag, mode)
	})
}
