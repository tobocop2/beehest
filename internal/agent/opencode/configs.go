package opencode

import (
	"cmp"
	"path/filepath"

	"github.com/tobocop2/beehest/internal/agent"
)

// refusedConfig stands in the error output of a run for what OpenCode prints of a config that it does not accept. A step with a sandbox reads the config of the
// runner folder, and each other step reads the config of the home folder.
const refusedConfig = "beehest: OpenCode does not accept its config. To see its full message, run `opencode debug config` in the work folder, outside beehest. " +
	"For a step with a sandbox, set XDG_CONFIG_HOME to the config_dir of the runner for that command."

// withConfigs returns the profile with the config files that OpenCode reads, of the user and of the work folder, and with the start of the lines in which
// OpenCode prints a config: the whole text of one that it cannot parse, and the values of one of the wrong shape.
func withConfigs(p agent.Profile) agent.Profile {
	p.Configs = configFiles
	p.WorkConfigs = []string{"opencode.json", "opencode.jsonc", ".opencode/opencode.json", ".opencode/opencode.jsonc"}
	p.Echo = &agent.Echo{Begin: []string{"--- JSONC Input ---", "↳"}, Instead: refusedConfig}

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
