package gemini

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// skillFile is the file of a skill, in any case: a case-insensitive disk reads skill.md as SKILL.md.
const skillFile = "SKILL.md"

var (
	frontmatter = regexp.MustCompile(`(?s)^---\r?\n(.*?)\r?\n---`)
	nameLine    = regexp.MustCompile(`(?mi)^[ \t]*name[ \t]*:(.*)$`)
	// unsafeInName is the characters that Gemini replaces in the name of a skill.
	unsafeInName = regexp.MustCompile(`[:\\/<>*?"|]`)
)

// workSkillFolders returns the folders of the work folder that a trusted Gemini loads skills from.
func workSkillFolders(dir string) []string {
	return []string{filepath.Join(dir, settingsFolder, skillsFolder), filepath.Join(dir, ".agents", skillsFolder)}
}

// sameNamedSkill returns the skill file of the work folder dir that Gemini would load in place of one of the skills of the run, or "" for none.
// A skill file that cannot be read as UTF-8 text counts as one, because its name is unknown.
func sameNamedSkill(dir string, skills []string) string {
	if len(skills) == 0 {
		return ""
	}

	var declared []string
	for _, source := range skills {
		names, _ := skillNames(filepath.Join(source, skillFile))
		declared = append(declared, append(names, filepath.Base(source))...)
	}

	for _, folder := range workSkillFolders(dir) {
		for _, file := range skillFiles(folder) {
			names, readable := skillNames(file)
			if !readable || slices.ContainsFunc(names, func(n string) bool { return slices.Contains(declared, n) }) {
				return file
			}
		}
	}

	return ""
}

// skillFiles returns the skill files of folder: the one at its top and the one of each folder in it.
func skillFiles(folder string) []string {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return nil
	}

	var files []string

	for _, entry := range entries {
		path := filepath.Join(folder, entry.Name())
		if strings.EqualFold(entry.Name(), skillFile) {
			files = append(files, path)

			continue
		}

		files = append(files, namedSkillFiles(path)...)
	}

	return files
}

// namedSkillFiles returns the skill files of one folder, or none when path is no folder.
func namedSkillFiles(path string) []string {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil
	}

	var files []string

	for _, entry := range entries {
		if strings.EqualFold(entry.Name(), skillFile) {
			files = append(files, filepath.Join(path, entry.Name()))
		}
	}

	return files
}

// skillNames returns each name that Gemini can read from the front matter of the skill file, and false when the file cannot be read as UTF-8 text.
// Gemini reads the front matter as YAML, and line by line when that fails, so both readings count.
func skillNames(file string) ([]string, bool) {
	raw, err := os.ReadFile(file) //nolint:gosec // a skill file of the work folder or of the skills of the run
	if errors.Is(err, fs.ErrNotExist) {
		return nil, true
	}

	// Gemini also decodes UTF-16 and UTF-32, which hold zero bytes.
	if err != nil || bytes.IndexByte(raw, 0) >= 0 {
		return nil, false
	}

	found := frontmatter.FindSubmatch(bytes.TrimPrefix(raw, []byte("\uFEFF")))
	if found == nil {
		return nil, true
	}

	return frontmatterNames(found[1]), true
}

// frontmatterNames returns the names of a front matter.
func frontmatterNames(text []byte) []string {
	var names []string

	var parsed struct {
		Name string `yaml:"name"`
	}

	if yaml.Unmarshal(text, &parsed) == nil && parsed.Name != "" {
		names = append(names, parsed.Name)
	}

	for _, line := range nameLine.FindAllSubmatch(text, -1) {
		names = append(names, strings.Trim(strings.TrimSpace(string(line[1])), `"'`))
	}

	for i, name := range names {
		names[i] = unsafeInName.ReplaceAllString(name, "-")
	}

	return names
}

// skillRefusal says why a run does not start with a skill of the work folder that stands in place of a declared one.
func skillRefusal(file string) string {
	return "the work folder holds a Gemini skill that would be used in place of a skill that the step declares: " + file +
		". The step did not start. Rename or remove that skill."
}
