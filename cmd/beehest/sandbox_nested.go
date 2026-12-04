package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// dependencyFolder is the name of a folder of installed packages.
const dependencyFolder = "node_modules"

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
	if filepath.Dir(path) == dir && filepath.Base(path) != dependencyFolder {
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
	case dependencyFolder:
		return packageHooks(path, true), entry.IsDir()
	case ".husky", ".githooks":
		return denyable(path), true
	case ".claude":
		return append(settingsIn(path), existing(filepath.Join(path, "hooks"))...), false
	}

	return nil, false
}

// packageHooks returns the hooks folder of each git repository that is a package of a dependency folder, as exact paths. It reads the folder once, and each
// scope folder (a name that starts with @) once when scopes is true. A package that is a real folder is entered for its own dependency folder, and the pnpm
// store folder is read as a list of dependency folders, so the cost follows the number of packages and not the files in them. A link is listed as a path
// and never entered below the top, in a package, a scope folder or the store: the sandbox denies the target of a link path, and the real folder is listed where it lies.
func packageHooks(folder string, scopes bool) []string { return dependencyHooks(folder, scopes, true) }

// dependencyHooks reads one dependency folder. The top flag is true for the folder that the walk found and for what it holds directly, and false below a package.
func dependencyHooks(folder string, scopes, top bool) []string {
	if !top && !realDir(folder) {
		return nil
	}

	entries, _ := os.ReadDir(folder) //nolint:errcheck // a folder that cannot be read has no entries to list, as for the walk above

	var out []string

	for _, entry := range entries {
		real := entry.Type()&fs.ModeSymlink == 0
		if real || top {
			out = append(out, entryHooks(filepath.Join(folder, entry.Name()), entry.Name(), top, real, scopes)...)
		}
	}

	return out
}

// entryHooks returns the hooks of one entry of a dependency folder: a scope folder is read as a dependency folder, a real pnpm store is read as a store, and
// any other entry is a package, which is entered for its own dependency folder when it is a real folder.
func entryHooks(path, name string, top, real, scopes bool) []string {
	switch {
	case scopes && strings.HasPrefix(name, "@"):
		return dependencyHooks(path, false, top)
	case scopes && name == ".pnpm" && real:
		return storeHooks(path)
	case real:
		return append(existing(filepath.Join(path, ".git", "hooks")), dependencyHooks(filepath.Join(path, dependencyFolder), true, false)...)
	}

	return existing(filepath.Join(path, ".git", "hooks"))
}

// realDir reports whether the path is a folder that is not a link, so that the walk never leaves the real tree below a package.
func realDir(path string) bool {
	info, err := os.Lstat(path)

	return err == nil && info.IsDir()
}

// storeHooks returns the hooks of the packages in a pnpm store folder: each real folder of it holds one dependency folder. A link of the store is not entered, as a link
// below the top is not entered anywhere else.
func storeHooks(store string) []string {
	entries, _ := os.ReadDir(store) //nolint:errcheck // see dependencyHooks

	var out []string

	for _, entry := range entries {
		if entry.IsDir() {
			out = append(out, dependencyHooks(filepath.Join(store, entry.Name(), dependencyFolder), true, false)...)
		}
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
			out = append(out, denyable(filepath.Join(folder, entry.Name()))...)
		}
	}

	return out
}

// existing returns the path as a list of one when it exists, or none.
func existing(path string) []string {
	if _, err := os.Lstat(path); err != nil {
		return nil
	}

	return denyable(path)
}

// denyable returns the path as a list of one, or none when the path is a link that loops: bubblewrap cannot bind such a path, and it fails every shell call of the
// step. A link with no target, or one that leads through a file or a folder that cannot be read, stays on the list, because the sandbox starts and denies a write there.
func denyable(path string) []string {
	if _, err := os.Stat(path); errors.Is(err, syscall.ELOOP) {
		return nil
	}

	return []string{path}
}

// withoutLoops returns the exact write deny paths less each link that loops.
func withoutLoops(paths []string) []string {
	out := make([]string, 0, len(paths))

	for _, path := range paths {
		out = append(out, denyable(path)...)
	}

	return out
}

// withoutLoopPatterns returns the write deny patterns less each one that names a path that loops, or a path below a link that loops.
func withoutLoopPatterns(patterns []string) []string {
	out := make([]string, 0, len(patterns))

	for _, pattern := range patterns {
		if len(denyable(strings.TrimSuffix(pattern, "/**"))) > 0 {
			out = append(out, pattern)
		}
	}

	return out
}
