package shell

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

// Protection holds the setting of the kind protected-path: the directories no command may write in, and the directory the command starts in.
// Dirs are absolute paths; Base is the working directory of the command and is absolute too.
type Protection struct {
	Dirs []string
	Base string
	// Private says the repository is private, so the kind laptop-copy finds nothing. False means public or unknown.
	Private bool
	// IgnoresCase says whether the file system of a protected directory ignores case. A nil function probes the file system once for each directory.
	IgnoresCase func(dir string) bool
}

const (
	maxExpansions = 8
	metaChars     = "$`*?[{"
)

// protector holds the protected directories as the caller wrote them and with their symbolic links resolved.
// Each directory is held twice, as written and with its links resolved, and it knows whether its file system ignores case.
type protector struct {
	dirs []guarded
}

type guarded struct {
	dir  string
	fold bool
}

func newProtector(p Protection) *protector {
	if len(p.Dirs) == 0 {
		return nil
	}

	g := &protector{}

	for _, dir := range p.Dirs {
		g.dirs = append(g.dirs, guard(p, dir)...)
	}

	return g
}

// guard returns the directory as written and with its links resolved, both with the case setting of its file system.
func guard(p Protection, dir string) []guarded {
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(p.Base, dir)
	}

	dir = filepath.Clean(dir)

	ignoresCase := p.IgnoresCase
	if ignoresCase == nil {
		ignoresCase = FoldsCase
	}

	fold := ignoresCase(dir)

	return []guarded{{dir, fold}, {RealPath(dir), fold}}
}

// FoldsCase reports whether names in a directory, or the name of the directory, ignore case: a name with its case swapped names the same file in the same folder.
// A directory that does not exist is judged by its nearest parent that does.
// The probe swaps one name at a time in its own folder, so a folder that folds case inside a tree that does not still answers yes.
// A name with no letter cannot be swapped: the probe then tries the next name, and ends at the root, which is its own parent.
func FoldsCase(dir string) bool {
	cur := filepath.Clean(dir)

	for {
		if _, err := os.Lstat(cur); err != nil && filepath.Dir(cur) != cur {
			cur = filepath.Dir(cur)

			continue
		}

		inside, insideProbed := foldsInside(cur)
		named, namedProbed := foldsNamed(cur)

		if inside || named || insideProbed || namedProbed || filepath.Dir(cur) == cur {
			return inside || named
		}

		cur = filepath.Dir(cur)
	}
}

// foldsInside swaps the case of the first entry of dir that has a letter, and reports whether the swapped name is the same file.
// The second result is false when dir holds no entry with a letter, so nothing was probed.
func foldsInside(dir string) (bool, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, false
	}

	for _, entry := range entries {
		name := entry.Name()
		swapped := strings.Map(swapCase, name)
		// An entry that is gone since the read (a temporary file) proves nothing, so the next entry decides.
		info, err := os.Lstat(filepath.Join(dir, name))

		if swapped == name || err != nil {
			continue
		}

		other, otherErr := os.Lstat(filepath.Join(dir, swapped))

		return otherErr == nil && os.SameFile(info, other), true
	}

	return false, false
}

// foldsNamed swaps the case of the last name of the path, in its own folder, and reports whether the swapped name is the same file.
// The second result is false when the name has no letter, so nothing was probed.
func foldsNamed(name string) (bool, bool) {
	parent, last := filepath.Dir(name), filepath.Base(name)

	swapped := strings.Map(swapCase, last)
	if swapped == last {
		return false, false
	}

	return sameFile(name, filepath.Join(parent, swapped)), true
}

// sameFile reports whether both paths exist and name the same file, without following a link at the end.
func sameFile(name, other string) bool {
	info, err := os.Lstat(name)
	otherInfo, otherErr := os.Lstat(other)

	return err == nil && otherErr == nil && os.SameFile(info, otherInfo)
}

func swapCase(r rune) rune {
	switch {
	case unicode.IsUpper(r):
		return unicode.ToLower(r)
	case unicode.IsLower(r):
		return unicode.ToUpper(r)
	}

	return r
}

// maxLinkHops bounds the dangling links that RealPath follows, so a loop of links ends.
const maxLinkHops = 40

// RealPath resolves the symbolic links of the longest part of the path that exists, and keeps the rest as written.
// A link whose target does not exist yet is followed to that target, so a path through it names the place where a write lands.
// A .. after a link goes to the parent of the real folder of the link, as the OS reads it, because the walk never folds the name first.
func RealPath(name string) string {
	if resolved, err := filepath.EvalSymlinks(name); err == nil {
		return resolved
	}

	return realPath(name, 0)
}

func realPath(name string, hops int) string {
	rest := ""
	cur := name

	for cur != "/" && cur != "." {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(resolved, rest)
		}

		if target, ok := danglingTarget(cur, hops); ok && hops < maxLinkHops {
			return realPath(joinRaw(target, rest), hops+1)
		}

		parent, last := splitLast(cur)
		rest = joinRaw(last, rest)
		cur = parent
	}

	return filepath.Clean(name)
}

// splitLast splits a path at its last separator and leaves every .. as written, so the resolver sees a .. that follows a link.
func splitLast(name string) (string, string) {
	trimmed := strings.TrimRight(name, "/")
	cut := strings.LastIndex(trimmed, "/")

	switch {
	case cut < 0:
		return ".", trimmed
	case cut == 0:
		return "/", trimmed[1:]
	}

	return trimmed[:cut], trimmed[cut+1:]
}

// joinRaw joins two paths with one separator and folds no ..
func joinRaw(head, tail string) string {
	if tail == "" {
		return head
	}

	return strings.TrimRight(head, "/") + "/" + tail
}

// danglingTarget returns the absolute place that the link at name points to, and false when name is not a link.
// A relative target starts at the real folder of the link, because a .. in it folds in that folder and not in the folder of the name.
func danglingTarget(name string, hops int) (string, bool) {
	target, err := os.Readlink(name)
	if err != nil {
		return "", false
	}

	if !filepath.IsAbs(target) {
		parent, _ := splitLast(name)
		target = joinRaw(realPath(parent, hops+1), target)
	}

	return target, true
}

// Inside reports whether name is dir or below it.
// With fold, the compare ignores case.
func Inside(name, dir string, fold bool) bool {
	if fold {
		name, dir = strings.ToLower(name), strings.ToLower(dir)
	}

	return name == dir || strings.HasPrefix(name, strings.TrimSuffix(dir, "/")+"/")
}

// holds reports whether an absolute path is in a protected directory.
func (g *protector) holds(name string) bool {
	lexical, real := filepath.Clean(name), RealPath(name)

	return slices.ContainsFunc(g.dirs, func(held guarded) bool {
		return Inside(lexical, held.dir, held.fold) || Inside(real, held.dir, held.fold)
	})
}

// reaches reports whether a directory is protected or holds a protected directory. A glob under the directory can name a protected path.
func (g *protector) reaches(dir string) bool {
	if g.holds(dir) {
		return true
	}

	lexical, real := filepath.Clean(dir), RealPath(dir)

	return slices.ContainsFunc(g.dirs, func(held guarded) bool {
		return Inside(held.dir, lexical, held.fold) || Inside(held.dir, real, held.fold)
	})
}

// whereFrom returns the absolute path that a word names for a command that runs in cwd, or false when no static read can tell:
// a variable, a glob or a relative path from an unknown directory. The directory cwd is "" when no static read can tell.
func (s *scanner) whereFrom(cwd, word string) (string, bool) {
	word = s.expandPlain(word)

	if strings.HasPrefix(word, "~") || strings.ContainsAny(word, metaChars) {
		return "", false
	}

	switch {
	case path.IsAbs(word):
		return path.Clean(word), true
	case cwd == "":
		return "", false
	}

	return path.Join(cwd, word), true
}

// expandPlain replaces the variables that the command text set to a plain value.
func (s *scanner) expandPlain(word string) string {
	for range maxExpansions {
		next := varRef.ReplaceAllStringFunc(word, func(ref string) string {
			match := varRef.FindStringSubmatch(ref)
			if value, ok := s.plain[match[1]+match[2]]; ok {
				return value
			}

			return ref
		})
		if next == word {
			break
		}

		word = next
	}

	return word
}

// touches reports whether a word names a protected path. A word with a glob is read up to its first glob: a path that may reach a protected directory counts.
// A word that no static read can place (a variable the command did not set, a substitution, a path from an unknown directory) is a write the check cannot judge, so it counts and marks the command as blind.
func (s *scanner) touches(word string) bool { return s.touchesFrom(s.cwd, word) }

// touchesFrom is touches for a command that runs in cwd.
func (s *scanner) touchesFrom(cwd, word string) bool {
	word = s.expandPlain(word)

	if unsettled(word) {
		s.blind = true

		return true
	}

	if abs, ok := s.whereFrom(cwd, word); ok {
		return s.prot.holds(abs)
	}

	abs, ok := s.whereFrom(cwd, globStem(word))
	if !ok {
		s.blind = true

		return true
	}

	return s.prot.reaches(abs)
}

// unsettled reports whether a word still holds a variable or a substitution after the plain variables are expanded.
func unsettled(word string) bool { return strings.ContainsAny(word, "$`") }

// globStem returns the directory part of a word before its first glob. A word with no glob returns itself.
func globStem(word string) string {
	at := strings.IndexAny(word, metaChars)
	if at < 0 {
		return word
	}

	stem := word[:at]
	stem = stem[:strings.LastIndex(stem, "/")+1]

	if stem == "" {
		stem = "."
	}

	return stem
}
