package gitexec

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/fstree"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec/internal/gitbin"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// alternates is the file of a git folder that names the object folders of other repositories.
const alternates = "objects/info/alternates"

// setting is a git setting of a project folder and the file or folder that git reads or starts for it.
type setting struct {
	name string
	path string
}

// checkReach refuses the project folder when one of its git settings names a path that the enforcer does not let git read. common is its git folder. Git
// itself would stop later, with an error that does not name the sandbox.
func (c call) checkReach(ctx context.Context, project, common string) error {
	for _, found := range append(alternatesOf(common), c.settingsOf(ctx, project)...) {
		if !c.reads(found.path) {
			return fmt.Errorf("git does not start in %s: %s names %s, and the sandbox does not let git read it. Give the project a source, or set sandbox = \"off\" in the project",
				project, found.name, found.path)
		}
	}

	return nil
}

// reads reports whether the enforcer lets the call read path. A path that is missing or not absolute stops no call here.
func (c call) reads(path string) bool {
	real, err := filepath.EvalSymlinks(path)
	if err != nil || !filepath.IsAbs(real) {
		return true
	}

	open := slices.Concat(sandbox.SystemRead(), c.tools.Git.Reads, c.tools.Git.Shared, c.write, c.read)

	return slices.ContainsFunc(open, func(folder string) bool { return inside(sandbox.RealPath(folder), real) })
}

// alternatesOf returns the object folders of other repositories that the git folder common names.
func alternatesOf(common string) (found []setting) {
	text, err := fstree.ReadRegular(filepath.Join(common, alternates), maxConfigBytes)
	if err != nil {
		return nil
	}

	for line := range strings.Lines(string(text)) {
		path := strings.TrimSpace(line)
		if path == "" || strings.HasPrefix(path, "#") {
			continue
		}

		if !filepath.IsAbs(path) {
			path = filepath.Join(common, "objects", path)
		}

		found = append(found, setting{name: alternates, path: path})
	}

	return found
}

// settingsOf returns the config files that git reads for the project folder and the programs of its filters. The listing follows each include, as git does,
// and starts no program.
func (c call) settingsOf(ctx context.Context, project string) []setting {
	spec := c.git
	spec.Dir = project
	listing := gitbin.Run(proc.WithReadOnly(ctx), spec, []string{configCommand, "--list", "--includes", "--show-origin", "--null"})

	var found []setting

	// Each entry is the origin, a NUL byte, the key, a newline, the value and a NUL byte.
	words := strings.Split(listing.Stdout, "\x00")
	for i := 0; i+1 < len(words); i += 2 {
		if path, ok := strings.CutPrefix(words[i], "file:"); ok && filepath.IsAbs(path) {
			found = append(found, setting{name: "include.path", path: path})
		}

		if key, value, _ := strings.Cut(words[i+1], "\n"); isFilter(key) {
			found = append(found, setting{name: key, path: programOf(value, spec.Only)})
		}
	}

	return found
}

// isFilter reports whether the setting key names the program of a filter.
func isFilter(key string) bool {
	name, ok := strings.CutPrefix(key, "filter.")

	return ok && slices.Contains([]string{"clean", "smudge", "process"}, name[strings.LastIndex(name, ".")+1:])
}

// programOf returns the path of the program that the shell command starts with the variables env, or "" when no file has that name.
func programOf(command string, env []string) string {
	word := firstWord(command)
	if rest, ok := strings.CutPrefix(word, "~/"); ok {
		return filepath.Join(variable(env, "HOME"), rest)
	}

	if strings.Contains(word, "/") || word == "" {
		return word
	}

	for _, folder := range filepath.SplitList(variable(env, "PATH")) {
		path := filepath.Join(folder, word)
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path
		}
	}

	return ""
}

// firstWord returns the first word of a shell command, without the quotes around it.
func firstWord(command string) string {
	command = strings.TrimSpace(command)
	if command != "" && strings.ContainsAny(command[:1], `"'`) {
		word, _, _ := strings.Cut(command[1:], command[:1])

		return word
	}

	word, _, _ := strings.Cut(command, " ")

	return word
}

// variable returns the value of name in env, or "".
func variable(env []string, name string) string {
	for _, pair := range env {
		if value, ok := strings.CutPrefix(pair, name+"="); ok {
			return value
		}
	}

	return ""
}
