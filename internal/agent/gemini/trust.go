package gemini

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
)

// trustVar makes Gemini trust the work folder of the run. A run with no terminal does not start in a folder that Gemini does not trust.
const trustVar = "GEMINI_CLI_TRUST_WORKSPACE"

// settingsName is the name of a settings file in settingsFolder.
const settingsName = "settings.json"

// workConfig returns the file or folder of the work folder dir that a trusted Gemini loads as configuration and that can change what the run does, or "" for none:
// the settings of the project, with their hooks and servers, and its own agents. The .env files are closed by the sandbox.
func workConfig(dir string) string {
	for _, name := range []string{settingsName, "agents"} {
		path := filepath.Join(dir, settingsFolder, name)

		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			return path
		}
	}

	return ""
}

// configRefusal says why a sandboxed run does not start with a configuration in its work folder.
func configRefusal(path string) string {
	return "a step with a sandbox makes the work folder trusted for Gemini, so Gemini would load " + path +
		", which can change what the step does. The step did not start. Remove it, or set sandbox = \"off\" in the project."
}

// authSettings is the part of the settings of Gemini that names the login method.
type authSettings struct {
	Security struct {
		Auth struct {
			SelectedType string `json:"selectedType"`
		} `json:"auth"`
	} `json:"security"`
}

// jsonComment matches a comment, or a string, which is kept: Gemini reads its settings as JSON with comments.
var jsonComment = regexp.MustCompile(`("(?:\\.|[^"\\])*")|//[^\n]*|/\*(?s:.*?)\*/`)

// readAuth returns the login method of a settings file.
func readAuth(file string) (authSettings, error) {
	var own authSettings

	raw, err := os.ReadFile(file) //nolint:gosec // the settings file of the runner
	if err == nil {
		err = json.Unmarshal(jsonComment.ReplaceAll(raw, []byte("$1")), &own)
	}

	return own, err
}

// loginSettings returns the settings file of a sandboxed run: the login method of the settings of the runner in configDir, and no other value of them.
// It is "" for a runner that names no method, and it returns why it cannot read the settings of the runner, or "".
func loginSettings(configDir string) (string, string) {
	if configDir == "" {
		return "", ""
	}

	file := filepath.Join(configDir, settingsFolder, settingsName)

	own, err := readAuth(file)
	if errors.Is(err, fs.ErrNotExist) {
		return "", ""
	}

	if err != nil {
		return "", "beehest cannot read the login method in the Gemini settings of the runner, " + file + ". The step did not start."
	}

	if own.Security.Auth.SelectedType == "" {
		return "", ""
	}
	out, _ := json.Marshal(own) //nolint:errcheck,errchkjson // a struct of strings always encodes

	return string(out) + "\n", ""
}
