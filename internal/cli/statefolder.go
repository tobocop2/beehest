package cli

import (
	"maps"
	"slices"

	"github.com/tobocop2/beehest/internal/check/shell"
	"github.com/tobocop2/beehest/internal/config"
)

// checkStateOutsideSource refuses a state folder that lies inside the source folder of a project, after it resolves the links of both paths.
func checkStateOutsideSource(projects map[string]config.Project, state string, env map[string]string) error {
	return refuseStateInside(projects, state, env, shell.FoldsCase)
}

// refuseStateInside is checkStateOutsideSource with the judgement of case folding passed in.
func refuseStateInside(projects map[string]config.Project, state string, env map[string]string, foldsCase func(string) bool) error {
	realState := shell.RealPath(state)

	for _, name := range slices.Sorted(maps.Keys(projects)) {
		source := projects[name].Source
		realSource := shell.RealPath(source)

		if shell.Inside(realState, realSource, foldsCase(realSource)) {
			return config.StateInsideSource(state, source, name, env)
		}
	}

	return nil
}
