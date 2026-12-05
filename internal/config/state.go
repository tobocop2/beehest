package config

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

const stateDirMode os.FileMode = 0o700

// StateDir returns the state folder: BEEHEST_STATE_DIR (a leading ~ expands), else
// $XDG_STATE_HOME/beehest, else ~/.local/state/beehest. The path must be absolute; a relative
// XDG_STATE_HOME is ignored, as the XDG specification says.
func StateDir(env map[string]string) (string, error) {
	if dir := env[stateDirVar]; dir != "" {
		return absoluteStateDir(dir)
	}

	if base := env[xdgStateVar]; filepath.IsAbs(base) {
		return filepath.Join(base, stateAppDir), nil
	}

	return homeRelative(filepath.Join(defaultStateRel, stateAppDir))
}

func absoluteStateDir(dir string) (string, error) {
	expanded, err := expandHome(dir)
	if err != nil {
		return "", err
	}

	if !filepath.IsAbs(expanded) {
		return "", refuse("%s=%s is not an absolute path. Write the full path, for example ~/state/beehest.", stateDirVar, dir)
	}

	return expanded, nil
}

// EnsureStateDir creates the state folder at mode 0700. It refuses an existing folder, or a
// symlink to one, that another user owns or that the owner cannot read, write and enter, or that
// group or others can use.
func EnsureStateDir(dir string) error {
	return ensureStateDir(dir, os.Getuid())
}

func ensureStateDir(dir string, uid int) error {
	info, err := os.Stat(dir)

	switch {
	case err == nil:
		return checkStateDir(dir, info, uid)
	case errors.Is(err, fs.ErrNotExist):
		if err = os.MkdirAll(dir, stateDirMode); err != nil {
			return refuse("cannot create the state folder %s: %w. Check the parent folder, or set %s.", dir, err, stateDirVar)
		}

		return nil
	default:
		return refuse("cannot read the state folder %s: %w. Check the parent folder, or set %s.", dir, err, stateDirVar)
	}
}

func checkStateDir(dir string, info os.FileInfo, uid int) error {
	if !info.IsDir() {
		return refuse("%s is not a folder. Move it away, or set %s.", dir, stateDirVar)
	}

	// The platform stat type is the only place the owner is recorded.
	if stat, ok := info.Sys().(*syscall.Stat_t); ok && int(stat.Uid) != uid {
		return refuse("the state folder %s belongs to another user. Use a folder you own, or set %s.", dir, stateDirVar)
	}

	if mode := info.Mode().Perm(); mode != stateDirMode {
		return refuse("the state folder %s has mode %04o, and beehest needs 0700 (owner only). Run: chmod 700 %s", dir, mode, dir)
	}

	return nil
}

// CheckStateOutsideSource refuses a state folder that lies inside the source folder of a project. The lane clones and the trees of the items live under the state folder,
// so an owner session in the source folder would be a parent of every tree. Links in both paths are resolved first, and a folder that only starts with the same name is not inside.
func CheckStateOutsideSource(projects map[string]Project, state string, env map[string]string) error {
	realState := resolvedPath(state, filepath.EvalSymlinks)

	for _, name := range slices.Sorted(maps.Keys(projects)) {
		source := projects[name].Source
		if !filepath.IsAbs(source) {
			continue
		}

		if isInside(realState, resolvedPath(source, filepath.EvalSymlinks)) {
			return refuse("the state folder %s is inside the source folder %s of project %s. Set %s to a folder outside the source folder.", state, source, name, stateVarOf(env))
		}
	}

	return nil
}

// stateVarOf names the variable that made the state folder path: XDG_STATE_HOME when it did, BEEHEST_STATE_DIR otherwise.
func stateVarOf(env map[string]string) string {
	if env[stateDirVar] == "" && filepath.IsAbs(env[xdgStateVar]) {
		return xdgStateVar
	}

	return stateDirVar
}

// resolvedPath resolves the links of a path that may not exist yet: it resolves the nearest folder that exists and appends the rest. evalLinks resolves every link of a path.
func resolvedPath(path string, evalLinks func(string) (string, error)) string {
	if real, err := evalLinks(path); err == nil {
		return real
	}

	parent := filepath.Dir(path)
	if parent == path {
		return path
	}

	return filepath.Join(resolvedPath(parent, evalLinks), filepath.Base(path))
}

// isInside is true when path is folder or lies under it. Both paths are absolute and clean.
func isInside(path, folder string) bool {
	rel, err := filepath.Rel(folder, path)

	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
