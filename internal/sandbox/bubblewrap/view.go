package bubblewrap

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/sandbox"
)

// runtimeFolder is the folder where the services of a host keep their sockets: the user manager and the buses of systemd, and the container engines.
const runtimeFolder = "/run"

// socketTable is the file in which the kernel lists the unix sockets of the network space of beehest, one on a line, with the path at the end.
const socketTable = "/proc/net/unix"

// resolverFile names the servers of the name lookup. On many hosts it is a link into runtimeFolder.
const resolverFile = "/etc/resolv.conf"

// settledAge is the age from which a socket is hidden. Bubblewrap fails when a path that it must hide is gone, as the socket of a short command soon is.
const settledAge = time.Minute

// privateFolders are the folders that the command gets new and empty, because a read only bind does not stop a connect to a socket of the host.
func privateFolders() []string { return []string{privateTmp, runtimeFolder} }

// inPrivate reports whether path is one of the private folders or lies inside one.
func inPrivate(path string) bool {
	return slices.ContainsFunc(privateFolders(), func(dir string) bool { return within(path, dir) })
}

// runtimeReads returns the paths in runtimeFolder that a command needs: the target of the resolver file, and each folder of the search path in env.
func (e Enforcer) runtimeReads(env []string) []string {
	var paths []string

	for _, pair := range env {
		if value, found := strings.CutPrefix(pair, "PATH="); found {
			paths = filepath.SplitList(value)
		}
	}

	if target, err := filepath.EvalSymlinks(e.resolver); err == nil {
		paths = append(paths, target)
	}

	return slices.DeleteFunc(paths, func(path string) bool { return !within(filepath.Clean(path), runtimeFolder) })
}

// options returns the options of bubblewrap for a command with the plan and the environment env. A read path that is a link counts with the path that it leads to.
func (e Enforcer) options(plan sandbox.Plan, env []string) ([]string, error) {
	plan.Read = withTargets(plan.Read)

	hidden, err := e.hiddenSockets(plan)
	if err != nil {
		return nil, err
	}

	plan.Read = append(plan.Read, e.runtimeReads(env)...)

	return argsFor(plan, hidden), nil
}

// withTargets returns the paths and, after them, the path that each one leads to.
func withTargets(paths []string) []string {
	out := slices.Clone(paths)

	for _, path := range paths {
		if target, err := filepath.EvalSymlinks(path); err == nil && target != path {
			out = append(out, target)
		}
	}

	return out
}

// hiddenSockets returns the real path of each settled socket of the host outside the private folders and the paths of the plan. A socket that beehest cannot
// reach is left out, because the command runs as the same user. A system with no socket table has none.
func (e Enforcer) hiddenSockets(plan sandbox.Plan) ([]string, error) {
	table, err := os.ReadFile(e.sockets)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s cannot close the sockets of this machine, so the step did not start: %w", Program, err)
	}

	open := slices.Concat(plan.Read, plan.Write)
	hidden := map[string]bool{}

	for line := range strings.Lines(string(table)) {
		_, path, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " /")

		socket, found := settledSocket("/" + path)
		if found && !inPrivate(socket) && !slices.ContainsFunc(open, func(dir string) bool { return within(socket, filepath.Clean(dir)) }) {
			hidden[socket] = true
		}
	}

	return slices.Sorted(maps.Keys(hidden)), nil
}

// settledSocket returns the real path of the unix socket at path, and false when beehest finds no socket of settledAge there.
func settledSocket(path string) (string, bool) {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", false
	}

	info, err := os.Lstat(target)

	return target, err == nil && info.Mode()&fs.ModeSocket != 0 && info.ModTime().Add(settledAge).Before(time.Now())
}
