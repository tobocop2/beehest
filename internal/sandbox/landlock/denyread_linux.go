package landlock

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// namedLimit is the number of file names that the note of a refused start lists before it counts the rest.
const namedLimit = 5

// globCharacters are the characters that make a segment of a deny pattern a pattern.
const globCharacters = `*?[{\`

// note is the text that a step prints when it did not start. It is an error whose text is the whole message.
type note string

func (n note) Error() string { return string(n) }

// refuseDenied returns a note when a file under the folder of a deny pattern matches a pattern, and nil when none does. Landlock rules only add access to a
// folder and cannot take a file away from it, so the one safe answer is not to start. A folder that cannot be listed refuses the start as well. A file that the
// command makes after it started is not looked for.
func (e Enforcer) refuseDenied(patterns []string) error {
	if i := slices.IndexFunc(patterns, func(pattern string) bool { return !doublestar.ValidatePattern(pattern) }); i >= 0 {
		return note(fmt.Sprintf("The step did not start. The deny pattern %s is not a valid pattern, so Beehest cannot look for the files that it names. Correct the pattern, then run the step again.", patterns[i]))
	}

	found, err := e.matchingAll(patterns)
	if err != nil || len(found) == 0 {
		return err
	}

	return foundNote(found)
}

// matchingAll returns the files under the folders of the patterns that match one of them, each as a path relative to its folder.
func (e Enforcer) matchingAll(patterns []string) ([]string, error) {
	var found []string

	for _, root := range patternRoots(patterns) {
		names, err := e.matching(root, patterns)
		if err != nil {
			return nil, err
		}

		found = append(found, names...)
	}

	return found, nil
}

// patternRoots returns the folders to walk for the patterns: the part of each pattern before its first glob segment, each folder once.
func patternRoots(patterns []string) []string {
	var roots []string

	for _, pattern := range patterns {
		parts := strings.Split(pattern, "/")
		fixed := 0

		for fixed < len(parts)-1 && !strings.ContainsAny(parts[fixed], globCharacters) {
			fixed++
		}

		root := filepath.Join("/", strings.Join(parts[:fixed], "/"))
		if !slices.Contains(roots, root) {
			roots = append(roots, root)
		}
	}

	return roots
}

// matching returns the files under root that match one of the patterns, as paths relative to root, in the order of the walk. The walk does not follow links.
func (e Enforcer) matching(root string, patterns []string) ([]string, error) {
	var found []string

	err := e.walk(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return unlistable(path, err)
		}

		if !entry.IsDir() && matchesAny(patterns, path) {
			found = append(found, strings.TrimPrefix(strings.TrimPrefix(path, root), "/"))
		}

		return nil
	})

	return found, err
}

// matchesAny reports whether path matches one of the patterns. refuseDenied checked each pattern first.
func matchesAny(patterns []string, path string) bool {
	return slices.ContainsFunc(patterns, func(pattern string) bool { return doublestar.MatchUnvalidated(pattern, path) })
}

// unlistable is the note for a folder that the walk cannot read.
func unlistable(folder string, err error) note {
	return note(fmt.Sprintf("The step did not start. Beehest cannot list %s to look for files whose names start with .env, because %v. Make the folder readable or remove it, then run the step again.", folder, err))
}

// foundNote is the note for files that match: it names at most namedLimit files, then counts the rest.
func foundNote(names []string) note {
	shown := names[:min(len(names), namedLimit)]
	list := strings.Join(shown, ", ")

	if more := len(names) - len(shown); more > 0 {
		list += fmt.Sprintf(" and %d more", more)
	}

	lead := fmt.Sprintf("The work folder holds %d files whose names start with .env: %s.", len(names), list)
	if len(names) == 1 {
		lead = fmt.Sprintf("The work folder holds one file whose name starts with .env: %s.", list)
	}

	return note(lead + " Landlock cannot close a file inside a folder that the step may read, so the step did not start. Move the files out of the work folder or delete them, then run the step again.")
}

// walkTree is the walk of a folder tree that an enforcer uses.
func walkTree(root string, fn fs.WalkDirFunc) error { return filepath.WalkDir(root, fn) }
