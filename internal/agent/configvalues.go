package agent

import (
	"encoding/json"
	"fmt"
	"regexp"

	"github.com/tobocop2/beehest/internal/fstree"
)

var (
	// pair matches a key of a config file with a string value. A file that is no valid JSON matches too.
	pair = regexp.MustCompile(`("(?:\\.|[^"\\\n])*")\s*:\s*("(?:\\.|[^"\\\n])*")`)
	// secretKey matches the name of a key whose value is a secret.
	secretKey = regexp.MustCompile(`(?i)key|token|secret|passw|auth|credential|cookie|access|refresh`)
	// secretBlock matches an object whose values are all secrets: the headers of a request and the variables of a program.
	secretBlock = regexp.MustCompile(`"(?:headers|environment|env)"\s*:\s*\{(?:"(?:\\.|[^"\\\n])*"|[^{}"])*\}`)
)

// withHidden returns the spec with what the error output of its run must not keep: the values of secret keys in the config files of the CLI, and the config that
// the CLI prints. A file of the user that cannot be read adds nothing. It returns why the run cannot start when a config file of the work folder is there and
// cannot be read safely, or "".
func withHidden(spec Spec, p Profile) (Spec, string) {
	values, problem := workValues(spec.Dir, p.WorkConfigs)
	if problem != "" {
		return spec, problem
	}

	spec.hidden, spec.echo = append(userValues(spec, p), values...), p.Echo

	return spec, ""
}

// ConfigRedactor returns a redactor of the secret values in the config files that the CLI of spec reads. It is for the text of a provider, which can repeat the
// key of a call. The run does not start when a config file of the work folder cannot be read, so such a file adds nothing here.
func ConfigRedactor(spec Spec) func(string) string {
	if spec.Adapter == nil {
		return Redactor()
	}

	p := spec.Adapter.Profile()
	values, _ := workValues(spec.Dir, p.WorkConfigs)

	return Redactor(append(userValues(spec, p), values...)...)
}

// userValues returns the secret values of the config files of the user. A file of the user can be a link, and the read never waits for a pipe.
func userValues(spec Spec, p Profile) []string {
	if p.Configs == nil {
		return nil
	}

	var values []string

	for _, file := range p.Configs(spec.Env, spec.ConfigFolder) {
		if raw, err := fstree.ReadLinkedRegular(file); err == nil {
			values = append(values, secretValues(string(raw))...)
		}
	}

	return values
}

// workValues returns the secret values of the config files of the work folder dir, or why one of them stops the run.
func workValues(dir string, files []string) ([]string, string) {
	var values []string

	for _, rel := range files {
		path, raw, err := ReadWorkFile(dir, rel)

		switch {
		case err == nil:
			values = append(values, secretValues(string(raw))...)
		case !Absent(err):
			return nil, fmt.Sprintf("the step did not start, because beehest reads the config files of the work folder and %s is not a plain file or folder that it can read. "+
				"Replace it with a plain file or folder of at most 1 MiB, or remove it.", path)
		}
	}

	return values, ""
}

// secretValues returns each string of the text of a config file that is the value of a secret key or lies in a secret block.
func secretValues(text string) []string {
	var matches [][]string

	for _, match := range pair.FindAllStringSubmatch(text, -1) {
		if secretKey.MatchString(match[1]) {
			matches = append(matches, match)
		}
	}

	for _, block := range secretBlock.FindAllString(text, -1) {
		matches = append(matches, pair.FindAllStringSubmatch(block, -1)...)
	}

	return decoded(matches)
}

// decoded returns the value of each match of pair.
func decoded(matches [][]string) []string {
	var values []string

	for _, match := range matches {
		var value string
		if json.Unmarshal([]byte(match[2]), &value) == nil {
			values = append(values, value)
		}
	}

	return values
}
