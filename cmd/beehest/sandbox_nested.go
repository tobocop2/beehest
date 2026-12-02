package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// nestedHooks returns the hook and agent settings paths below the top of the work folder that exist now, as exact paths: a .husky or .githooks folder,
// the hooks folder of a .git folder or a .claude folder, and each .claude/settings*.json file. The pattern deny holds for a path of any depth where the
// sandbox reads patterns, and on Linux the sandbox binds only exact paths and the top of the folder. A path that a step makes later is not in the list.
func nestedHooks(dir string) []string {
	var found []string

	_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error { //nolint:errcheck // an unreadable folder holds no path to deny; the pattern deny still names it
		if err != nil {
			return nil //nolint:nilerr // see above
		}

		hooks, skip := hooksOf(path, entry)
		if filepath.Dir(path) != dir {
			found = append(found, hooks...)
		}

		if skip && entry.IsDir() {
			return fs.SkipDir
		}

		return nil
	})

	slices.Sort(found)

	return found
}

// hooksOf returns the hook paths that an entry is or holds, and whether the walk can skip the entry: a git folder holds no other hook path, a
// dependency folder holds none that the CLI reads, and a hook folder holds a path of no interest.
func hooksOf(path string, entry fs.DirEntry) ([]string, bool) {
	switch filepath.Base(path) {
	case ".git":
		return existing(filepath.Join(path, "hooks")), entry.IsDir()
	case "node_modules":
		return nil, entry.IsDir()
	case ".husky", ".githooks":
		return []string{path}, true
	case ".claude":
		return append(settingsIn(path), existing(filepath.Join(path, "hooks"))...), false
	}

	return nil, false
}

// settingsIn returns the settings*.json files of a .claude folder. The pattern meets the entry names only, so a glob character in the path of the folder
// changes nothing. A folder that cannot be read holds no listed file.
func settingsIn(folder string) []string {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return nil
	}

	var out []string

	for _, entry := range entries {
		if match, _ := filepath.Match("settings*.json", entry.Name()); match { //nolint:errcheck // the pattern is fixed and valid
			out = append(out, filepath.Join(folder, entry.Name()))
		}
	}

	return out
}

// existing returns the path as a list of one when it exists, or none.
func existing(path string) []string {
	if _, err := os.Lstat(path); err != nil {
		return nil
	}

	return []string{path}
}
