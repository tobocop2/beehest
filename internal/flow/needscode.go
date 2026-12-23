package flow

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
)

// errNoCode is the refusal of a call with a host whose program is a file of the repository.
var errNoCode = errors.New("a program on a build host gets no code")

// scriptShells are the programs whose first argument is a script when it is no flag.
var scriptShells = []string{"sh", "bash", "dash", "zsh"} //nolint:gochecknoglobals // a constant list

// needsCode refuses the words of a program that name a file by a relative path, for a job on a build host that gets no code.
// It knows three forms: a program with a slash, the script of a shell, and any word that starts with ./ or ../. Another form, such as make, is not known before the run.
func needsCode(words []string) error {
	word := repositoryFile(words)
	if word == "" {
		return nil
	}

	return fmt.Errorf("%w, and it needs the file %s. For a command, add at = <the result of gate>.head, which runs it in a clone at that commit. For a gate, remove run, so that the gate of the project runs, or remove host. A file that is on the build host needs an absolute path", errNoCode, word)
}

// repositoryFile returns the first word that names a file by a relative path, or an empty text.
func repositoryFile(words []string) string {
	if len(words) == 0 {
		return ""
	}

	if strings.Contains(words[0], "/") && !path.IsAbs(words[0]) {
		return words[0]
	}

	if script := shellScript(words); script != "" {
		return script
	}

	below := slices.IndexFunc(words, func(word string) bool { return strings.HasPrefix(word, "./") || strings.HasPrefix(word, "../") })
	if below < 0 {
		return ""
	}

	return words[below]
}

// shellScript returns the script with a relative path that a shell runs, or an empty text for any other words.
func shellScript(words []string) string {
	if len(words) < 2 || !slices.Contains(scriptShells, path.Base(words[0])) {
		return ""
	}

	if strings.HasPrefix(words[1], "-") || path.IsAbs(words[1]) {
		return ""
	}

	return words[1]
}
