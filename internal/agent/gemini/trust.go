package gemini

import (
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"regexp"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/fstree"
)

// trustVar makes Gemini trust the work folder of the run. A run with no terminal does not start in a folder that Gemini does not trust.
const trustVar = "GEMINI_CLI_TRUST_WORKSPACE"

// settingsName is the name of a settings file in settingsFolder.
const settingsName = "settings.json"

// serverMethod is the login method with which Gemini calls the model server of a runner, and serverLogin the settings that name it.
const (
	serverMethod = "gemini-api-key"
	serverLogin  = `{"security":{"auth":{"selectedType":"` + serverMethod + `"}}}`
)

// workConfig returns the file or folder of the work folder dir that a trusted Gemini loads as configuration and that can change what the run does, or "" for none:
// the settings of the project, with their hooks and servers, its own agents and its own commands. A path that cannot be checked counts too.
func workConfig(dir string) string {
	for _, name := range []string{settingsName, "agents", "commands"} {
		if path, _, err := agent.StatWorkEntry(dir, settingsFolder+"/"+name); !agent.Absent(err) {
			return path
		}
	}

	return ""
}

// otherEnvFile returns the .env file of the work folder dir that is no plain file, such as a link, or "" for none. The sandbox keeps a plain .env file
// closed to the run.
func otherEnvFile(dir string) string {
	for _, name := range []string{".env", settingsFolder + "/.env"} {
		path, info, err := agent.StatWorkEntry(dir, name)
		if !agent.Absent(err) && (err != nil || !info.Mode().IsRegular() && !info.IsDir()) {
			return path
		}
	}

	return ""
}

// envRefusal says why a sandboxed run does not start with such a .env file.
func envRefusal(path string) string {
	return "a step with a sandbox makes the work folder trusted for Gemini, and " + path +
		" is not a plain file that the sandbox keeps closed. The step did not start. Replace it with a plain file or remove it."
}

// configRefusal says why a sandboxed run does not start with a configuration in its work folder.
func configRefusal(path string) string {
	return "a step with a sandbox makes the work folder trusted for Gemini, and " + path +
		" can hold configuration that changes what the step does. The step did not start. Remove it, or set sandbox = \"off\" in the project."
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

	raw, err := fstree.ReadLinkedRegular(file)
	if err == nil {
		err = json.Unmarshal(jsonComment.ReplaceAll(raw, []byte("$1")), &own)
	}

	return own, err
}

// unreadableSettings says why a sandboxed run does not start with settings of the runner that cannot be read.
func unreadableSettings(file string) string {
	return "beehest cannot read the login method in the Gemini settings of the runner, " + file +
		". The step did not start. Correct that file, or set config_dir of the runner to a folder with settings that can be read."
}

// serverSettings says why Gemini with the settings of the runner in configDir does not call a model server, or returns "".
func serverSettings(configDir string) string {
	file := filepath.Join(configDir, settingsFolder, settingsName)

	own, err := readAuth(file)
	switch {
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return "beehest cannot read the login method in " + file + ". Correct that file, so that it is JSON such as " + serverLogin
	case own.Security.Auth.SelectedType != serverMethod:
		return "Gemini calls the server at base_url only with the login method " + serverMethod + ", and " + file +
			" does not name it. Set it in that file, such as " + serverLogin
	}

	return ""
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
		return "", unreadableSettings(file)
	}

	if own.Security.Auth.SelectedType == "" {
		return "", ""
	}
	out, _ := json.Marshal(own) //nolint:errcheck,errchkjson // a struct of strings always encodes

	return string(out) + "\n", ""
}
