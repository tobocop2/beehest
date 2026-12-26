package agent

import (
	"encoding/json"
	"os"
	"regexp"
)

// quoted matches a string of a config file, with the colon that follows it when the string is a key. A file that is no valid JSON matches too.
var quoted = regexp.MustCompile(`"(?:\\.|[^"\\\n])*"(\s*:)?`)

// configValues returns the texts of the config files of a run that its error output must not keep: each file as a whole, so a CLI that prints the file or a
// line of it shows none, and each string value. A file that cannot be read adds nothing.
func configValues(spec Spec, p Profile) []string {
	if p.Configs == nil {
		return nil
	}

	var values []string

	for _, file := range p.Configs(spec.Env, spec.ConfigFolder, spec.Dir) {
		raw, err := os.ReadFile(file) //nolint:gosec // a config file of the CLI, named by its profile
		if err != nil {
			continue
		}

		values = append(append(values, string(raw)), stringValues(string(raw))...)
	}

	return values
}

// stringValues returns each string of the text of a config file that is not a key.
func stringValues(text string) []string {
	var values []string

	for _, match := range quoted.FindAllStringSubmatch(text, -1) {
		var value string
		if match[1] == "" && json.Unmarshal([]byte(match[0]), &value) == nil {
			values = append(values, value)
		}
	}

	return values
}
