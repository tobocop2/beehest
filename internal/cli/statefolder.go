package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/tobocop2/beehest/internal/check/shell"
	"github.com/tobocop2/beehest/internal/config"
)

// defaultTempFolder is the temporary folder when TMPDIR is unset or empty, as os.TempDir has it.
const defaultTempFolder = "/tmp"

// folderChecks returns the checks of the folders that the start of a run and doctor both make, in the order in which both name a fault:
// a run stops at the first one that fails, and doctor reports each.
func folderChecks(projects map[string]config.Project, env map[string]string) []check {
	return []check{
		{"state folder outside the sources", func() error {
			state, err := config.StateDir(env)
			if err != nil {
				return err
			}

			return checkStateOutsideSource(projects, state, env)
		}},
		{"temporary folder outside the sources", func() error {
			return checkTempOutsideSource(projects, env)
		}},
	}
}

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
	return refuseTempInside(projects, env, shell.FoldsCase)
}

// refuseTempInside is checkTempOutsideSource with the judgement of case folding passed in.
func refuseTempInside(projects map[string]config.Project, env map[string]string, foldsCase func(string) bool) error {
	temp, err := tempFolder(env)
	if err != nil {
		return err
	}

	return refuseInside(projects, temp, foldsCase, func(source, name string) error {
		return config.TempInsideSource(temp, source, name)
	})
}

// tempFolder is the absolute temporary folder of env: TMPDIR when it is not empty, else /tmp. A relative TMPDIR is joined to the working folder.
// The path is not cleaned, so a .. after a link still reaches shell.RealPath, which reads it as the OS does.
func tempFolder(env map[string]string) (string, error) {
	dir := env["TMPDIR"]

	switch {
	case dir == "":
		return defaultTempFolder, nil
	case filepath.IsAbs(dir):
		return dir, nil
	}

	work, err := workingFolder(os.Getwd)
	if err != nil {
		return "", fmt.Errorf("find the working folder for the relative TMPDIR %s: %w", dir, err)
	}

	return work + string(filepath.Separator) + dir, nil
}

// workingFolder is the folder that getwd names, unless no such folder exists: macOS still names a working folder that was removed.
// Any other error of the read of the folder passes: a parent that cannot be searched does not stop the use of a relative path.
func workingFolder(getwd func() (string, error)) (string, error) {
	work, err := getwd()
	if err != nil {
		return "", err
	}

	if _, err := os.Stat(work); errors.Is(err, fs.ErrNotExist) {
		return "", err
	}

	return work, nil
}

// refuseInside returns the refusal of the first project, in name order, whose source folder holds folder after both paths resolve their links.
// The refusal gets the source as written and the project name. The caller names the folder as it wrote it.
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
