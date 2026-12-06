package landlock

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"golang.org/x/sys/unix"

	"github.com/tobocop2/beehest/internal/sandbox"
)

// namedLimit is the number of files that the note of a refused start lists before it counts the rest.
const namedLimit = 5

// note is the text that a step prints when it did not start. It is an error whose text is the whole message.
type note string

func (n note) Error() string { return string(n) }

// hit is a file that a deny pattern names.
type hit struct{ path, pattern string }

// refuseDenied returns a note when a file matches a pattern, and nil when none does. The patterns were checked by the plan. Landlock rules only add access to
// a folder and cannot take a file away from it, so the one safe answer is not to start. A folder that cannot be listed refuses the start as well. A file that
// the command makes after it started is not looked for. A file that is open by the except list is not a hit.
func refuseDenied(patterns, except []string) error {
	hits, err := hitsOf(patterns, except)
	if err != nil || len(hits) == 0 {
		return err
	}

	return foundNote(hits)
}

// hitsOf returns the files that the patterns name and that are not open, each file once with the first pattern that names it.
func hitsOf(patterns, except []string) ([]hit, error) {
	var hits []hit

	for _, pattern := range patterns {
		paths, err := matching(pattern)
		if err != nil {
			return nil, note(fmt.Sprintf("The step did not start. Beehest cannot look for the files of the deny pattern %s, because %v. Make the folder readable or remove it, then run the step again.", pattern, err))
		}

		for _, path := range paths {
			if !openFile(path, except) && !slices.ContainsFunc(hits, func(h hit) bool { return h.path == path }) {
				hits = append(hits, hit{path, pattern})
			}
		}
	}

	return hits, nil
}

// openFile reports whether a file is a regular file with one link whose whole name is in the except list, in ASCII case only. A link, a pipe, a device or a file with
// a second hard link is not open, because a link can point to a secret.
func openFile(path string, except []string) bool {
	if !slices.ContainsFunc(except, func(name string) bool { return sandbox.EqualASCIIFold(name, filepath.Base(path)) }) {
		return false
	}

	var st unix.Stat_t

	err := unix.Lstat(path, &st)

	return err == nil && st.Mode&unix.S_IFMT == unix.S_IFREG && st.Nlink == 1
}

// matching returns the paths of the files that match the pattern. The search does not follow a link below the folder of the pattern, and it follows one in
// the folder itself, as the work folder of a step may be a link. A name matches in any case, because the product refuses a .env file in any case. A file
// that is a link counts as a file, so a link named .env is refused.
func matching(pattern string) ([]string, error) {
	folder, rest := sandbox.SplitPattern(pattern)
	root := cmp.Or(sandbox.UnquoteGlob(folder), "/")

	info, err := os.Lstat(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil || rest == "" {
		return literal(root, info, err)
	}

	return walk(root, rest)
}

// walk returns the paths of the files below root that match the glob part of a pattern, in the order of their names.
func walk(root, rest string) ([]string, error) {
	var found []string

	err := doublestar.GlobWalk(os.DirFS(root), rest, func(path string, _ fs.DirEntry) error {
		found = append(found, filepath.Join(root, path))

		return nil
	}, doublestar.WithFilesOnly(), doublestar.WithNoFollow(), doublestar.WithFailOnIOErrors(), doublestar.WithCaseInsensitive())

	slices.Sort(found)

	return found, err
}

// literal returns the path of a pattern that has no glob segment: the path itself when it is a file or a link, and nothing when it is a folder.
func literal(path string, info fs.FileInfo, err error) ([]string, error) {
	if err != nil || info.IsDir() {
		return nil, err
	}

	return []string{path}, nil
}

// foundNote is the note for files that match: it names at most namedLimit files with the pattern of each, then counts the rest.
func foundNote(hits []hit) note {
	list := listOf(hits)

	lead := fmt.Sprintf("The work folder holds %d files that a deny pattern names: %s.", len(hits), list)
	if len(hits) == 1 {
		lead = "The work folder holds one file that a deny pattern names: " + list + "."
	}

	return note(lead + " Landlock cannot close a file inside a folder that the step may read, so the step did not start. Move the files out of the work folder or delete them, then run the step again.")
}

// listOf returns the first namedLimit files in the order of their paths, each with its pattern, and the count of the rest.
func listOf(hits []hit) string {
	slices.SortFunc(hits, func(a, b hit) int { return strings.Compare(a.path, b.path) })

	shown := hits[:min(len(hits), namedLimit)]
	names := make([]string, len(shown))

	for i, h := range shown {
		names[i] = fmt.Sprintf("%s (pattern %s)", h.path, h.pattern)
	}

	list := strings.Join(names, ", ")
	if more := len(hits) - len(shown); more > 0 {
		list += fmt.Sprintf(" and %d more", more)
	}

	return list
}
