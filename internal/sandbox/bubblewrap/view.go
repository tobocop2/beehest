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

// rootFolder is the root of the file system, and the text between two names of a path.
const rootFolder = string(filepath.Separator)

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

// runtimeReads returns the paths that a command needs and that lead through runtimeFolder: the resolver file, and each folder of the search path in env.
func (e Enforcer) runtimeReads(env []string) []string {
	var paths []string

	for _, pair := range env {
		if value, found := strings.CutPrefix(pair, "PATH="); found {
			paths = filepath.SplitList(value)
		}
	}

	return slices.DeleteFunc(append(paths, e.resolver), func(path string) bool {
		links, target := follow(path)

		return !slices.ContainsFunc(append(slices.Collect(maps.Keys(links)), target), func(step string) bool { return within(step, runtimeFolder) })
	})
}

// options returns the options of bubblewrap for a command with the plan, whose write paths are open in files, and the environment env. A read path that is a
// link counts with the path that it leads to.
func (e Enforcer) options(plan sandbox.Plan, files []*os.File, env []string) ([]string, error) {
	links := map[string]string{}
	plan.Read = followAll(plan.Read, links)

	hidden, err := e.hiddenSockets(plan)
	if err != nil {
		return nil, err
	}

	plan.Read = append(plan.Read, followAll(e.runtimeReads(env), links)...)

	return argsFor(plan, links, hidden, files), nil
}

// followAll returns the path that each path leads to, and adds the links in the private folders on the way to links. A path with no such link stays in the
// result too. No result lies behind an added link, because bubblewrap cannot mount there.
func followAll(paths []string, links map[string]string) []string {
	var out []string

	for _, path := range paths {
		found, target := follow(path)
		maps.DeleteFunc(found, func(link, _ string) bool { return !inPrivate(link) || slices.Contains(privateFolders(), link) })
		maps.Copy(links, found)

		if len(found) == 0 {
			out = append(out, path)
		}

		out = append(out, target)
	}

	return out
}

// follow returns each link on the way to path with the text of the link, and the path at the end. A path that is not absolute or does not exist is its own end.
func follow(path string) (links map[string]string, target string) {
	links = map[string]string{}

	if _, err := filepath.EvalSymlinks(path); err != nil || !filepath.IsAbs(path) {
		return links, filepath.Clean(path)
	}

	target = rootFolder
	for names := strings.Split(path, rootFolder); len(names) > 0; {
		target, names = followName(target, names, links)
	}

	return links, target
}

// followName goes from folder to the first of names, and returns the new folder and the names that remain. A link goes into links, and its text becomes the next names.
func followName(folder string, names []string, links map[string]string) (next string, rest []string) {
	step := filepath.Join(folder, names[0])

	text, err := os.Readlink(step)
	if err != nil {
		return step, names[1:]
	}

	links[step] = text
	if filepath.IsAbs(text) {
		folder = rootFolder
	}

	return folder, append(strings.Split(text, rootFolder), names[1:]...)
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
