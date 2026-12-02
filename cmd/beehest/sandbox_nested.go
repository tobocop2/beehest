package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

		hooks, skip := hooksBelow(dir, path, entry)
		found = append(found, hooks...)

		if skip && entry.IsDir() {
			return fs.SkipDir
		}

		return nil
	})

	slices.Sort(found)

	return found
}

// hooksBelow returns the hook paths of hooksOf, less those that the closed paths already hold: the ones of an entry at the top of the work folder, except
// the hooks of a dependency folder.
func hooksBelow(dir, path string, entry fs.DirEntry) ([]string, bool) {
	hooks, skip := hooksOf(path, entry)
	if filepath.Dir(path) == dir && filepath.Base(path) != "node_modules" {
		return nil, skip
	}

	return hooks, skip
}

// hooksOf returns the hook paths that an entry is or holds, and whether the walk can skip the entry: a git folder holds no other hook path, a dependency
// folder holds only the hooks of its packages, and a hook folder holds a path of no interest.
func hooksOf(path string, entry fs.DirEntry) ([]string, bool) {
	switch filepath.Base(path) {
	case ".git":
		return existing(filepath.Join(path, "hooks")), entry.IsDir()
	case "node_modules":
		return packageHooks(path, true), entry.IsDir()
	case ".husky", ".githooks":
		return []string{path}, true
	case ".claude":
		return append(settingsIn(path), existing(filepath.Join(path, "hooks"))...), false
	}

	return nil, false
}

// packageHooks returns the hooks folder of each git repository that is a package of a dependency folder, as exact paths. It reads the folder once, and each
// scope folder (a name that starts with @) once when scopes is true, and enters no package, so its cost does not grow with the files of the dependencies. A
// scope folder inside a scope folder holds no package, so a link that loops through scope folders ends. A repository deeper in a package is not listed.
func packageHooks(folder string, scopes bool) []string {
	entries, _ := os.ReadDir(folder) //nolint:errcheck // a folder that cannot be read has no entries to list, as for the walk above

	var out []string

	for _, entry := range entries {
		pkg := filepath.Join(folder, entry.Name())
		if scopes && strings.HasPrefix(entry.Name(), "@") {
			out = append(out, packageHooks(pkg, false)...)

			continue
		}

		out = append(out, existing(filepath.Join(pkg, ".git", "hooks"))...)
	}

	return out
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
