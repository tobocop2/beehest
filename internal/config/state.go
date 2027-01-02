package config

import (
	"cmp"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/tobocop2/beehest/internal/model"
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

// CheckStateDir refuses the state folder that EnsureStateDir refuses, and writes nothing. A folder that is not there passes when a run can make it.
func CheckStateDir(dir string) error {
	missing, err := lookAtStateDir(dir, os.Getuid())
	if !missing {
		return err
	}

	return canMake(dir)
}

// canMake refuses the folder dir, which is not there, when a run cannot make it. It writes nothing.
func canMake(dir string) error {
	// The nearest name that is there decides. The root folder is there, so the walk ends.
	path := dir
	for {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			break
		}

		path = filepath.Dir(path)
	}

	if _, err := os.Stat(path); err != nil {
		return refuse("cannot create the state folder %s: %s is a link to nothing. Remove the link or create its target, or set %s.", dir, path, stateDirVar)
	}

	if err := unix.Access(path, unix.W_OK|unix.X_OK); err != nil {
		denied := &fs.PathError{Op: "mkdir in", Path: path, Err: err}

		return refuse("cannot create the state folder %s: %w. Check the parent folder, or set %s.", dir, denied, stateDirVar)
	}

	return nil
}

func ensureStateDir(dir string, uid int) error {
	missing, err := lookAtStateDir(dir, uid)
	if !missing {
		return err
	}

	if err = os.MkdirAll(dir, stateDirMode); err != nil {
		// canMake names the cause in the words of doctor. The second text is for a fault that it cannot see, such as a full disk.
		return cmp.Or(canMake(dir), refuse("cannot create the state folder %s: %w. Check the parent folder, or set %s.", dir, err, stateDirVar))
	}

	return nil
}

// lookAtStateDir says whether the state folder is missing, or why what is there cannot be the state folder.
func lookAtStateDir(dir string, uid int) (missing bool, err error) {
	info, err := os.Stat(dir)

	switch {
	case err == nil:
		return false, checkStateDir(dir, info, uid)
	case errors.Is(err, fs.ErrNotExist):
		return true, nil
	default:
		return false, refuse("cannot read the state folder %s: %w. Check the parent folder, or set %s.", dir, err, stateDirVar)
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
		return refuse("the state folder %s has mode %04o, and beehest needs 0700 (owner only). Run: chmod 700 %s", dir, mode, model.ShellQuote(dir))
	}

	return nil
}

// StateInsideSource is the refusal for a state folder that lies inside the source folder of a project. It names XDG_STATE_HOME when that variable made the path.
func StateInsideSource(state, source, project string, env map[string]string) error {
	variable := stateDirVar
	if env[stateDirVar] == "" && filepath.IsAbs(env[xdgStateVar]) {
		variable = xdgStateVar
	}

	return refuse("the state folder %s is inside the source folder %s of project %s. Set %s to a folder outside the source folder.", state, source, project, variable)
}

// TempInsideSource is the refusal for a temporary folder that lies inside the source folder of a project.
func TempInsideSource(temp, source, project string) error {
	return refuse("the temporary folder %s is inside the source folder %s of project %s. Set TMPDIR to a folder outside the source folder.", temp, source, project)
}
