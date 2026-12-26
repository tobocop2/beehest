package opencode

import (
	"cmp"
	"path/filepath"
	"regexp"

	"github.com/tobocop2/beehest/internal/agent"
)

// withConfigs returns the profile with the config files that OpenCode reads, of the user and of the work folder, and with the marks of the config that OpenCode
// prints in the error of a config that it cannot parse. The line that names the kind and the place of that error stays. In the error of a config of the wrong
// shape, the expected kind and the name of the key stay, and the value that OpenCode quotes does not.
func withConfigs(p agent.Profile) agent.Profile {
	p.Configs = configFiles
	p.WorkConfigs = []string{"opencode.json", "opencode.jsonc", ".opencode/opencode.json", ".opencode/opencode.jsonc"}
	p.Echo = &agent.Echo{
		Begin: "--- JSONC Input ---",
		Keep:  regexp.MustCompile(`^[A-Za-z]+ at line \d+, column \d+$`),
		// The name of the key is the last word, when it can be no part of a value: a quoted value ends in a quote or a bracket.
		Quote: regexp.MustCompile(`^(↳ Expected .*?, got ).*?((?: [A-Za-z0-9_.-]+)?\r?\n?)$`),
	}

	return p
}

// configFiles returns the files of the user with keys or provider settings that OpenCode can read: the login and the config of the runner folder, the global
// config and the .opencode folder of the home folder. Some of them can be missing.
func configFiles(env map[string]string, configDir string) []string {
	var files []string

	if configDir != "" {
		files = append(files, filepath.Join(configDir, seededConfig, "auth.json"))
	}

	for _, folder := range configFolders(env, configDir) {
		for _, name := range []string{"opencode.json", "opencode.jsonc", "config.json"} {
			files = append(files, filepath.Join(folder, name))
		}
	}

	return files
}

// configFolders returns the folders of the user that OpenCode can read a config file from.
func configFolders(env map[string]string, configDir string) []string {
	var folders []string

	if configDir != "" {
		folders = append(folders, filepath.Join(configDir, seededConfig))
	}

	home := env["HOME"]
	if global := cmp.Or(env["XDG_CONFIG_HOME"], under(home, ".config")); global != "" {
		folders = append(folders, filepath.Join(global, seededConfig))
	}

	if folder := under(home, ".opencode"); folder != "" {
		folders = append(folders, folder)
	}

	return folders
}

// under returns name below folder, or "" for no folder.
func under(folder, name string) string {
	if folder == "" {
		return ""
	}

	return filepath.Join(folder, name)
}
