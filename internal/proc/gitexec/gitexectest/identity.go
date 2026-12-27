package gitexectest

import (
	"os"
	"path/filepath"
	"regexp"
)

// configMode is the mode of a config file that the owner alone reads.
const configMode = 0o600

// FollowIdentityNote does what a text says about the config file of a clone: it removes the name and the email from the file that the text names.
// It returns that file, or "" for a text that names none.
func FollowIdentityNote(text string) (string, error) {
	named := regexp.MustCompile(`If the file (\S+) holds one, remove it there with a text editor`).FindStringSubmatch(text)
	if named == nil {
		return "", nil
	}

	file := filepath.Clean(named[1])

	held, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}

	values := regexp.MustCompile(`(?m)^\s*(name|email)\s*=.*\n`)

	return file, os.WriteFile(file, values.ReplaceAll(held, nil), configMode) //nolint:gosec // G703: a test gives the text, which names a file of its own clone
}
