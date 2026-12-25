package sandbox

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ErrLinkedPath is the refusal of a write path whose last name is a symbolic link.
var ErrLinkedPath = errors.New("a write path must not be a symbolic link")

// ExactPath returns the real path of path for the write list of a plan. It follows the links of the folder that holds path and refuses a link at the last
// name, so a folder that was replaced by a link never opens the place that the link leads to. The last name itself can be missing.
func ExactPath(path string) (string, error) {
	folder, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return "", err
	}

	exact := filepath.Join(folder, filepath.Base(path))

	info, err := os.Lstat(exact)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}

	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%s: %w", exact, ErrLinkedPath)
	}

	return exact, nil
}

// OpenExact opens the file or the folder at path and follows no symbolic link, at the last name or before it, so what an enforcer opens for the command is
// the exact path that the plan names. A path that is not absolute names nothing, and the error is then fs.ErrNotExist, as for a path that is missing.
func OpenExact(path string) (*os.File, error) {
	if !filepath.IsAbs(path) {
		return nil, &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
	}

	fd, err := openNoLink(filepath.Clean(path))
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}

	return os.NewFile(uintptr(fd), path), nil
}

// RealPath returns the path that path leads to, for a path that the owner names and no step can replace. A path that does not exist stays as it is.
func RealPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}

	return path
}

// exactWrites returns the plan with the exact path of each path of Write and DenyWrite (see ExactPath), so the command does not start when one is a link.
// A write path that a link leads to stays readable by its first name too, because the command can use that name.
func (p Plan) exactWrites() (Plan, error) {
	write, err := exactPaths(p.Write)
	if err != nil {
		return p, err
	}

	closed, err := exactPaths(p.DenyWrite)
	if err != nil {
		return p, err
	}

	named := slices.DeleteFunc(slices.Clone(p.Write), func(path string) bool { return slices.Contains(write, path) })
	p.Read, p.Write, p.DenyWrite = slices.Concat(p.Read, named), write, closed

	return p, nil
}

// exactPaths returns the exact path of each path. A path in a folder that does not exist stays as it is.
func exactPaths(paths []string) ([]string, error) {
	var out []string

	for _, path := range paths {
		exact, err := ExactPath(path)
		if errors.Is(err, fs.ErrNotExist) {
			exact, err = path, nil
		}

		if err != nil {
			return nil, err
		}

		out = append(out, exact)
	}

	return out, nil
}

// ClosedWrites returns the paths of DenyWrite that exist and lie in a folder of Write, sorted: the ones that an enforcer with mounts must bind read only.
// A path outside every folder of Write is closed without a rule.
func (p Plan) ClosedWrites() []string {
	var out []string

	for _, path := range p.DenyWrite {
		if _, err := os.Lstat(path); err == nil && inOneOf(path, p.Write) {
			out = append(out, path)
		}
	}

	slices.Sort(out)

	return out
}

// Holders returns each folder between an outermost folder of Write and a path of DenyWrite in it, sorted. A command that moves one can put another folder in its
// place, and the closed path then names nothing.
func (p Plan) Holders() []string {
	var out []string

	for _, path := range p.DenyWrite {
		for folder := filepath.Dir(path); folder != filepath.Dir(folder) && inOneOf(filepath.Dir(folder), p.Write); folder = filepath.Dir(folder) {
			out = append(out, folder)
		}
	}

	slices.Sort(out)

	return slices.Compact(out)
}

// FixedFolders returns the folders of the plan that the command can write and must not move or remove, sorted: each outermost folder of Write and each folder
// of Holders. A command that moves one can put another folder or a link in its place, and the plan then names the wrong folder.
func (p Plan) FixedFolders() []string {
	out := p.Holders()

	for _, path := range p.Write {
		path = filepath.Clean(path)
		inside := path != filepath.Dir(path) && inOneOf(filepath.Dir(path), p.Write)

		if info, err := os.Lstat(path); err == nil && info.IsDir() && !inside {
			out = append(out, path)
		}
	}

	slices.Sort(out)

	return slices.Compact(out)
}

// inOneOf reports whether path is one of folders or lies inside one.
func inOneOf(path string, folders []string) bool {
	return slices.ContainsFunc(folders, func(folder string) bool {
		folder = strings.TrimSuffix(filepath.Clean(folder), "/")

		return path == folder || strings.HasPrefix(path, folder+"/")
	})
}
