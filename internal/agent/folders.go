package agent

import (
	"path/filepath"
	"slices"
)

// FoldersOf returns the folders that hold the files, each once, in sorted order. A launch opens these folders to a CLI for the files of Spec.Write.
func FoldersOf(files []string) []string {
	folders := make([]string, 0, len(files))

	for _, file := range files {
		folders = append(folders, filepath.Dir(file))
	}

	slices.Sort(folders)

	return slices.Compact(folders)
}
