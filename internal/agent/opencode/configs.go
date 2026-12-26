package opencode

import (
	"cmp"
	"path/filepath"
)

// configFiles returns the files with keys or provider settings that OpenCode can read: the login and the config of the runner folder, the global config and the
// .opencode folder of the home folder, and the config of the work folder. Some of them can be missing.
func configFiles(env map[string]string, configDir, dir string) []string {
	var files []string

	if configDir != "" {
		files = append(files, filepath.Join(configDir, seededConfig, "auth.json"))
	}

	for _, folder := range configFolders(env, configDir, dir) {
		for _, name := range []string{"opencode.json", "opencode.jsonc", "config.json"} {
			files = append(files, filepath.Join(folder, name))
		}
	}

	return files
}

// configFolders returns the folders that OpenCode can read a config file from.
func configFolders(env map[string]string, configDir, dir string) []string {
	var folders []string

	if configDir != "" {
		folders = append(folders, filepath.Join(configDir, seededConfig))
	}

	home := env["HOME"]
	if global := cmp.Or(env["XDG_CONFIG_HOME"], under(home, ".config")); global != "" {
		folders = append(folders, filepath.Join(global, seededConfig))
	}

	for _, folder := range []string{under(home, ".opencode"), under(dir, ".opencode"), dir} {
		if folder != "" {
			folders = append(folders, folder)
		}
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
