package gemini

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/fstree"
)

// skillFile is the file of a skill, in any case: a case-insensitive disk reads skill.md as SKILL.md.
const skillFile = "SKILL.md"

var (
	// plainHead matches a skill file whose second line is its name in plain words. Group 1 is the name, and group 2 the other lines of the head. Its end is the
	// pattern that Gemini uses.
	plainHead = regexp.MustCompile(`^---\r?\nname: ([\p{L}\p{M}\p{N}._-]+(?: [\p{L}\p{M}\p{N}._-]+)*)\r?\n(\S(?s:.*?))\r?\n---[ \t]*(?:\r?\n|$)`)
	// nameLine matches a line that can hold a name.
	nameLine = regexp.MustCompile(`(?mi)^[ \t]*name[ \t]*:`)
)

// workSkillFolders returns the folders that a trusted Gemini loads skills from, relative to the work folder.
func workSkillFolders() []string {
	return []string{settingsFolder + "/" + skillsFolder, ".agents/" + skillsFolder}
}

// sameNamedSkill returns the path because of which a skill of the work folder dir can stand in place of one of the skills of the run, or "" for none. That is a
// skill file with the same name, a skill file of the work folder or of the run with no plain head, or a path of the skill folders that cannot be checked, such as
// a link.
func sameNamedSkill(dir string, skills []string) string {
	if len(skills) == 0 {
		return ""
	}

	files, unchecked := workSkills(dir)
	if unchecked != "" || len(files) == 0 {
		return unchecked
	}

	declared, unread := declaredNames(skills)
	if unread != "" {
		return unread
	}

	return shadowing(dir, files, declared)
}

// workSkills returns the skill files of the work folder dir, each relative to it. unchecked is a path of its skill folders that cannot be checked, or "".
func workSkills(dir string) (files []string, unchecked string) {
	for _, folder := range workSkillFolders() {
		found, unread := skillFiles(dir, folder)
		if unread != "" {
			return nil, unread
		}

		files = append(files, found...)
	}

	return files, ""
}

// declaredNames returns the name and the folder name of each skill of the run. unread is the skill file that has no plain head, or "".
func declaredNames(skills []string) (names []string, unread string) {
	for _, source := range skills {
		file := filepath.Join(source, skillFile)
		raw, _ := fstree.ReadLinkedRegular(file) //nolint:errcheck // a file that cannot be read has no plain head

		name, plain := skillName(raw)
		if !plain {
			return nil, file
		}

		names = append(names, name, filepath.Base(source))
	}

	return names, ""
}

// shadowing returns the path of the first of files, relative to the work folder dir, that can stand in place of one of the declared names, or "". Gemini finds a
// skill with no regard to case.
func shadowing(dir string, files, declared []string) string {
	for _, file := range files {
		path, raw, err := agent.ReadWorkFile(dir, file)

		name, plain := skillName(raw)
		if err != nil || !plain || slices.ContainsFunc(declared, func(d string) bool { return strings.EqualFold(d, name) }) {
			return path
		}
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

// skillName returns the name of a skill file with the text raw, and false when its head is not plain: it does not match plainHead, or holds a second name line.
// A capital I with a dot becomes the two characters that JavaScript makes of it in lower case, because strings.EqualFold does not match the two forms.
func skillName(raw []byte) (string, bool) {
	head := plainHead.FindSubmatch(raw)
	if head == nil || nameLine.Match(head[2]) {
		return "", false
	}

	return strings.ReplaceAll(string(head[1]), "\u0130", "i\u0307"), true
}

// skillRefusal says why a run does not start with a skill that can stand in place of a declared one because of path.
func skillRefusal(path string) string {
	return "Gemini could load another skill in place of one that this step declares, because of " + path + ". The step did not start. " +
		"Give each skill of the work folder a name of its own, and replace or remove a link, a pipe or a file over 1 MiB. " +
		"Start each skill file with the line \"---\" and the line \"name: my-skill\", with no quotes around the name. " +
		"Put the next key at the start of the third line, write no other \"name:\" line, and end the head with the line \"---\"."
}
