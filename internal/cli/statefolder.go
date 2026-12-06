package cli

import (
	"maps"
	"path/filepath"
	"slices"

	"github.com/tobocop2/beehest/internal/check/shell"
	"github.com/tobocop2/beehest/internal/config"
)

// defaultTempFolder is the temporary folder when TMPDIR is unset or empty, as os.TempDir has it.
const defaultTempFolder = "/tmp"

// checkStateOutsideSource refuses a state folder that lies inside the source folder of a project, after it resolves the links of both paths.
func checkStateOutsideSource(projects map[string]config.Project, state string, env map[string]string) error {
	return refuseStateInside(projects, state, env, shell.FoldsCase)
}

// refuseStateInside is checkStateOutsideSource with the judgement of case folding passed in.
func refuseStateInside(projects map[string]config.Project, state string, env map[string]string, foldsCase func(string) bool) error {
	return refuseInside(projects, state, foldsCase, func(source, name string) error {
		return config.StateInsideSource(state, source, name, env)
	})
}

// checkTempOutsideSource refuses the temporary folder of env when it lies inside the source folder of a project.
func checkTempOutsideSource(projects map[string]config.Project, env map[string]string) error {
	temp, err := tempFolder(env)
	if err != nil {
		return err
	}

	return refuseInside(projects, temp, shell.FoldsCase, func(source, name string) error {
		return config.TempInsideSource(temp, source, name)
	})
}

// tempFolder is the absolute temporary folder of env: TMPDIR when it is not empty, else /tmp. A relative TMPDIR is made absolute against the working folder.
func tempFolder(env map[string]string) (string, error) {
	dir := env["TMPDIR"]
	if dir == "" {
		return defaultTempFolder, nil
	}

	return filepath.Abs(dir)
}

// refuseInside returns the refusal of the first project, in name order, whose source folder holds folder after both paths resolve their links.
func refuseInside(projects map[string]config.Project, folder string, foldsCase func(string) bool, refusal func(source, name string) error) error {
	realFolder := shell.RealPath(folder)

	for _, name := range slices.Sorted(maps.Keys(projects)) {
		source := projects[name].Source
		realSource := shell.RealPath(source)

		if shell.Inside(realFolder, realSource, foldsCase(realSource)) {
			return refusal(source, name)
		}
	}

	return nil
}
