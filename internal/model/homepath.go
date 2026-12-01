package model

import (
	"path/filepath"
	"strings"
)

// StartAt starts a relative path at the work folder.
func StartAt(path, dir string) string {
	if filepath.IsAbs(path) {
		return path
	}

	return filepath.Join(dir, path)
}

// ExpandHome replaces a leading ~ with the home folder.
func ExpandHome(path, home string) string {
	if path == "~" {
		return home
	}

	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		return filepath.Join(home, rest)
	}

	return path
}
