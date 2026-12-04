package config

import (
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	oldVariablePrefix = "BEEHAVE_"
	newVariablePrefix = "BEEHEST_"
	// oldFolderName is the name of the config folder and of the state folder under beehave, the old name of beehest.
	oldFolderName = "beehave"
)

// CheckOldNames finds what the rename to beehest left on the old names. It reads each old name only to say so and changes nothing.
// An old variable or an old default folder that stands alone is refused, with the old value, the new value and the command that fixes it.
// When the old and the new value both exist, the old one gets one line on warn and beehest uses the new one.
// A config folder chosen by configFlag or BEEHEST_CONFIG, and a state folder chosen by BEEHEST_STATE_DIR, switch its folder check off.
func CheckOldNames(env map[string]string, configFlag string, warn io.Writer) error {
	found := findOldNames(env, configFlag)

	if len(found.refused) > 0 {
		return refuse("%s", strings.Join(found.refused, "\n"))
	}

	for _, line := range found.warned {
		// A failed write to stderr has no recovery.
		_, _ = fmt.Fprintf(warn, "warning: %s\n", line)
	}

	return nil
}

// findOldNames reads the variables and the default folders and returns what it found. A folder that the user chose is not read.
func findOldNames(env map[string]string, configFlag string) notes {
	var found notes

	found.addVariables(env)

	configChosen := configFlag != "" || env[ConfigDirVariable] != ""
	found.addDefault(configChosen, "config folder", "", func() (string, error) { return FolderPath(env, "") })
	found.addDefault(env[stateDirVar] != "", "state folder", " Finish or cancel the open runs with the old build, and stop it.", func() (string, error) { return StateDir(env) })

	return found
}

// addDefault checks the old folder that sits beside the default folder that resolve returns. A folder that the user chose is not checked.
// A default folder that cannot be found, because the home folder is unknown, has no old folder beside it to check. The command that needs the folder refuses that itself.
func (n *notes) addDefault(chosen bool, kind, advice string, resolve func() (string, error)) {
	if chosen {
		return
	}

	current, err := resolve()
	if err != nil {
		return
	}

	n.addFolder(kind, current, advice)
}

// notes holds the lines that the check says: the refusals and the warnings.
type notes struct {
	refused []string
	warned  []string
}

// addVariables checks each BEEHAVE_* variable that holds a value against its BEEHEST_* name.
func (n *notes) addVariables(env map[string]string) {
	for _, name := range slices.Sorted(maps.Keys(env)) {
		suffix, old := strings.CutPrefix(name, oldVariablePrefix)
		if !old || env[name] == "" {
			continue
		}

		current := newVariablePrefix + suffix
		if env[current] == "" {
			n.refused = append(n.refused, fmt.Sprintf("%s is set, and beehest reads %s now. Set %s to the same value and unset %s.", name, current, current, name))

			continue
		}

		n.warned = append(n.warned, fmt.Sprintf("%s is set, and beehest ignores it. It uses %s.", name, current))
	}
}

// addFolder checks the old folder that sits beside the default folder current. The advice follows the command in a refusal.
func (n *notes) addFolder(kind, current, advice string) {
	old := filepath.Join(filepath.Dir(current), oldFolderName)
	if !exists(old) {
		return
	}

	if exists(current) {
		n.warned = append(n.warned, fmt.Sprintf("the old %s %s still exists, and beehest ignores it. It uses %s.", kind, old, current))

		return
	}

	n.refused = append(n.refused, fmt.Sprintf("the %s %s is the folder of the old name beehave, and %s does not exist.%s Run: mv %s %s", kind, old, current, advice, old, current))
}

func exists(path string) bool {
	_, err := os.Stat(path)

	return err == nil
}
