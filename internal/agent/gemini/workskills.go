package gemini

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/fstree"
)

// skillFile is the file of a skill, in any case: a case-insensitive disk reads skill.md as SKILL.md.
const skillFile = "SKILL.md"

var (
	nameLine = regexp.MustCompile(`(?mi)^[ \t]*name[ \t]*:(.*)$`)
	// plainLine matches a line that is blank or one plain key with its value, and plainName a name that is one plain word, in quotes or not.
	plainLine = regexp.MustCompile(`^(?:[ \t]*|[A-Za-z0-9_-]+:(?:[ \t].*)?)$`)
	plainName = regexp.MustCompile(`^(?:"[A-Za-z0-9 _.:-]*"|'[A-Za-z0-9 _.:-]*'|[A-Za-z0-9_.-][A-Za-z0-9 _.:-]*)?$`)
	// unsafeInName is the characters that Gemini replaces in the name of a skill.
	unsafeInName = regexp.MustCompile(`[:\\/<>*?"|]`)
)

// otherLineBreaks is the characters at which the YAML of Gemini and the YAML that reads the head here can break a line, or trim a name, in different ways.
const otherLineBreaks = "\u0085\u2028\u2029\ufeff"

// workSkillFolders returns the folders that a trusted Gemini loads skills from, relative to the work folder.
func workSkillFolders() []string {
	return []string{settingsFolder + "/" + skillsFolder, ".agents/" + skillsFolder}
}

// sameNamedSkill returns the path of the work folder dir that can put a skill of its own in place of one of the skills of the run, or "" for none. That is a
// skill file with the same name, one whose name cannot be decided, and a path of the skill folders that cannot be checked, such as a link.
func sameNamedSkill(dir string, skills []string) string {
	if len(skills) == 0 {
		return ""
	}

	declared := declaredNames(skills)

	for _, folder := range workSkillFolders() {
		files, unchecked := skillFiles(dir, folder)
		if unchecked != "" {
			return unchecked
		}

		for _, file := range files {
			if path := shadowing(dir, file, declared); path != "" {
				return path
			}
		}
	}

	return ""
}

// declaredNames returns each name of the skills of the run.
func declaredNames(skills []string) []string {
	var declared []string

	for _, source := range skills {
		raw, _ := fstree.ReadLinkedRegular(filepath.Join(source, skillFile)) //nolint:errcheck // a skill with no file still has the name of its folder
		names, _ := skillNames(raw)
		declared = append(declared, append(names, filepath.Base(source))...)
	}

	return declared
}

// shadowing returns the path of the skill file of the work folder dir when it can stand in place of one of the declared names, or "".
func shadowing(dir, file string, declared []string) string {
	path, raw, err := agent.ReadWorkFile(dir, file)

	names, decided := skillNames(raw)
	if err != nil || !decided || slices.ContainsFunc(names, func(n string) bool { return slices.Contains(declared, n) }) {
		return path
	}

	return ""
}

// skillFiles returns the skill files of folder below the work folder dir, each relative to dir: the one at its top and the one of each folder in it. unchecked is
// a path there that cannot be checked, or "".
func skillFiles(dir, folder string) (files []string, unchecked string) {
	entries, unchecked := workEntries(dir, folder)

	for _, entry := range entries {
		found, unread := entrySkillFiles(dir, folder+"/"+entry.Name(), entry)
		if unread != "" {
			return nil, unread
		}

		files = append(files, found...)
	}

	return files, unchecked
}

// entrySkillFiles returns the skill files that the entry at path of a skills folder gives, and the path that stops the listing, or "".
func entrySkillFiles(dir, path string, entry fs.DirEntry) ([]string, string) {
	switch {
	case strings.EqualFold(entry.Name(), skillFile):
		return []string{path}, ""
	case entry.Type()&fs.ModeSymlink != 0:
		return nil, filepath.Join(dir, path)
	case entry.IsDir():
		return namedSkillFiles(dir, path)
	default:
		return nil, ""
	}
}

// namedSkillFiles returns the skill files of one folder below the work folder dir, and the path that stops the listing, or "".
func namedSkillFiles(dir, folder string) (files []string, unchecked string) {
	entries, unchecked := workEntries(dir, folder)

	for _, entry := range entries {
		if strings.EqualFold(entry.Name(), skillFile) {
			files = append(files, folder+"/"+entry.Name())
		}
	}

	return files, unchecked
}

// workEntries returns the entries of the folder rel below the work folder dir, none for a missing folder. unchecked is the path that stops the listing, or "".
func workEntries(dir, rel string) (entries []os.DirEntry, unchecked string) {
	path, info, err := agent.StatWorkEntry(dir, rel)

	switch {
	case agent.Absent(err):
		return nil, ""
	case err != nil || !info.IsDir():
		return nil, path
	}

	if entries, err = os.ReadDir(path); err != nil {
		return nil, path
	}

	return entries, ""
}

// skillNames returns each name that Gemini can read from a skill file with the text raw, and false when the names cannot be decided: the file is no UTF-8
// text, or its frontmatter does not end, or holds one of otherLineBreaks, or is no YAML and holds more than plain lines.
func skillNames(raw []byte) ([]string, bool) {
	// Gemini also decodes UTF-16 and UTF-32, which hold zero bytes.
	if bytes.IndexByte(raw, 0) >= 0 {
		return nil, false
	}

	head := agent.ReadFrontmatter(string(raw))

	switch {
	case !head.Opened:
		return nil, true
	case !head.Closed || strings.ContainsAny(head.Head, otherLineBreaks):
		return nil, false
	}

	return frontmatterNames(head.Head)
}

// frontmatterNames returns the names of a frontmatter. Gemini reads it as YAML, and line by line when that fails, so both readings count.
func frontmatterNames(head string) ([]string, bool) {
	var parsed struct {
		Name string `yaml:"name"`
	}

	readable := yaml.Unmarshal([]byte(head), &parsed) == nil

	names, decided := lineNames(head, !readable)
	if !decided {
		return nil, false
	}

	if readable && parsed.Name != "" {
		names = append(names, parsed.Name)
	}

	for i, name := range names {
		names[i] = unsafeInName.ReplaceAllString(name, "-")
	}

	return names, true
}

// lineNames returns the names of the name lines of a frontmatter. With plainOnly, which is for a head that is no YAML, it returns false when a line or a name
// is not a plain one.
func lineNames(head string, plainOnly bool) ([]string, bool) {
	var names []string

	for line := range strings.SplitSeq(head, "\n") {
		if plainOnly && !plainLine.MatchString(line) {
			return nil, false
		}

		if found := nameLine.FindStringSubmatch(line); found != nil {
			value := strings.TrimSpace(found[1])
			if plainOnly && !plainName.MatchString(value) {
				return nil, false
			}

			names = append(names, strings.Trim(value, `"'`))
		}
	}

	return names, true
}

// skillRefusal says why a run does not start with a skill of the work folder that stands in place of a declared one.
func skillRefusal(file string) string {
	return "the work folder holds a Gemini skill, or a path of a skill folder that beehest cannot check, which could be used in place of a skill that the step declares: " +
		file + ". The step did not start. Rename or remove it."
}
