package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Tests reach files through these helpers, not through the os functions that they replace, so the path of each write is opened below a root of the file system and no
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

	closeErr := fsRoot.Close()
	if err != nil {
		// The error of the call goes back as it is: os.IsNotExist and the other checks of the os package do not look inside a joined error.
		return got, err
	}

	return got, closeErr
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

// readFileAt is os.ReadFile below a root of the file system.
func readFileAt(path string) ([]byte, error) {
	return withFSRoot(path, func(root *os.Root, rel string) ([]byte, error) {
		return root.ReadFile(rel)
	})
}

// openAt is os.Open below a root of the file system. The file stays open after the root closes.
func openAt(path string) (*os.File, error) {
	return withFSRoot(path, func(root *os.Root, rel string) (*os.File, error) {
		return root.Open(rel)
	})
}

// readDirAt is os.ReadDir below a root of the file system.
func readDirAt(path string) ([]os.DirEntry, error) {
	return withFSRoot(path, func(root *os.Root, rel string) ([]os.DirEntry, error) {
		return fs.ReadDir(root.FS(), rel)
	})
}

// statAt is os.Stat below a root of the file system.
func statAt(path string) (os.FileInfo, error) {
	return withFSRoot(path, func(root *os.Root, rel string) (os.FileInfo, error) {
		return root.Stat(rel)
	})
}

// removeAt is os.Remove below a root of the file system.
func removeAt(path string) error {
	_, err := withFSRoot(path, func(root *os.Root, rel string) (struct{}, error) {
		return struct{}{}, root.Remove(rel)
	})

	return err
}

// removeAllAt is os.RemoveAll below a root of the file system.
func removeAllAt(path string) error {
	_, err := withFSRoot(path, func(root *os.Root, rel string) (struct{}, error) {
		return struct{}{}, root.RemoveAll(rel)
	})

	return err
}

// chmodAt is os.Chmod below a root of the file system.
func chmodAt(path string, mode os.FileMode) error {
	_, err := withFSRoot(path, func(root *os.Root, rel string) (struct{}, error) {
		return struct{}{}, root.Chmod(rel, mode)
	})

	return err
}

// symlinkAt is os.Symlink below a root of the file system. The target is stored as it is.
func symlinkAt(target, path string) error {
	_, err := withFSRoot(path, func(root *os.Root, rel string) (struct{}, error) {
		return struct{}{}, root.Symlink(target, rel)
	})

	return err
}

// renameAt is os.Rename below a root of the file system.
func renameAt(from, to string) error {
	abs, err := filepath.Abs(to)
	if err != nil {
		return err
	}

	_, err = withFSRoot(from, func(root *os.Root, rel string) (struct{}, error) {
		return struct{}{}, root.Rename(rel, strings.TrimPrefix(abs, string(filepath.Separator)))
	})

	return err
}

// linkAt is os.Link below a root of the file system.
func linkAt(from, to string) error {
	abs, err := filepath.Abs(from)
	if err != nil {
		return err
	}

	_, err = withFSRoot(to, func(root *os.Root, rel string) (struct{}, error) {
		return struct{}{}, root.Link(strings.TrimPrefix(abs, string(filepath.Separator)), rel)
	})

	return err
}
