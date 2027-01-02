package main

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/check/shell"
	"github.com/tobocop2/beehest/internal/config"
)

// gateWriteNote says why the sandbox_read paths and the gate_allow_write paths of the projects stop a step, a gate or a command of the project name, or
// returns "". read holds the sandbox_read paths of that project.
func gateWriteNote(projects map[string]config.Project, name string, read []string, home string) string {
	for _, writer := range slices.Sorted(maps.Keys(projects)) {
		for _, write := range gateWritesOf(projects[writer], home) {
			if at := slices.IndexFunc(read, func(path string) bool { return passesBelow(path, write) }); at >= 0 {
				return fmt.Sprintf("The project lists the sandbox_read path %s, which lies below the gate_allow_write path %s of the project %s, or leads through a path below it. "+
					"The step did not start. List the gate_allow_write folder itself.", read[at], write, writer)
			}
		}
	}

	return sharedWriteNote(projects, name, home)
}

// sharedWriteNote says why a gate_allow_write path of the project name that is not a folder cannot stand beside the sandbox_read paths of all projects, or
// returns "".
func sharedWriteNote(projects map[string]config.Project, name, home string) string {
	for _, write := range gateWritesOf(projects[name], home) {
		for _, reader := range slices.Sorted(maps.Keys(projects)) {
			for _, read := range expandAll(projects[reader].SandboxRead, home) {
				if next := sharedPlace(read, shell.RealPath(write)); next != "" {
					return fmt.Sprintf("The project %s lists the gate_allow_write path %s, which is not a folder on this machine and can be the same place as the sandbox_read path %s of the project %s. "+
						"The step did not start. %s", name, write, read, reader, next)
				}
			}
		}
	}

	return ""
}

// sharedPlace returns the next step when write is a file that the path read leads through, or when write and a path on the way of read are both missing below
// one folder. It returns "" in each other case. It compares no missing names, because a disk can read two spellings as one name.
func sharedPlace(read, write string) string {
	info, err := os.Lstat(write)

	switch {
	case err != nil && slices.ContainsFunc(namesPassed(read), func(name string) bool { return isAbsent(name) && samePlace(nearest(name), nearest(write)) }):
		return "Make the folder " + write + "."
	case err == nil && !info.IsDir() && slices.ContainsFunc(namesPassed(read), func(name string) bool { return samePlace(name, write) }):
		return "Remove the path from one of the lists."
	}

	return ""
}

// gateWritesOf returns the gate_allow_write paths of the project that are not relative. A relative path lies in the work folder, which has rules of its own.
func gateWritesOf(project config.Project, home string) []string {
	return slices.DeleteFunc(expandAll(project.GateAllowWrite, home), func(path string) bool { return !filepath.IsAbs(path) })
}

// passesBelow reports whether path lies below the folder, or leads through a path below it.
func passesBelow(path, folder string) bool {
	place := shell.RealPath(folder)

	return slices.ContainsFunc(namesPassed(path), func(name string) bool { return liesBelow(name, place) })
}

// liesBelow reports whether a folder above path is the place folder.
func liesBelow(path, folder string) bool {
	up := filepath.Dir(path)

	return up != path && (samePlace(up, folder) || liesBelow(up, folder))
}

// samePlace reports whether two paths name one file or folder: by their names without case, which also holds for a path that is missing, or by the identity
// that the system gives them. It follows no link at the last name.
func samePlace(a, b string) bool {
	one, errOne := os.Lstat(a)
	two, errTwo := os.Lstat(b)

	return strings.EqualFold(a, b) || errOne == nil && errTwo == nil && os.SameFile(one, two)
}

// isAbsent reports whether the system finds nothing at path.
func isAbsent(path string) bool {
	_, err := os.Lstat(path)

	return err != nil
}

// nearest returns path when it exists, or the first folder above it that exists.
func nearest(path string) string {
	for isAbsent(path) && path != filepath.Dir(path) {
		path = filepath.Dir(path)
	}

	return path
}

// maxLinks is the most links that namesPassed follows. The system follows fewer, so a path with more opens nothing.
const maxLinks = 255

// namesPassed returns each name that the system reads on its way to the absolute path, in order: each folder above it, and the same for the target of each link.
// The folder that holds a name has its links resolved.
func namesPassed(path string) (names []string) {
	at, rest, links := "/", strings.Split(path, "/"), 0
	for len(rest) > 0 {
		next := filepath.Join(at, rest[0])
		names, rest = append(names, next), rest[1:]

		target, err := os.Readlink(next)
		if err != nil || links == maxLinks {
			at = next

			continue
		}

		if filepath.IsAbs(target) {
			at = "/"
		}

		rest, links = append(strings.Split(target, "/"), rest...), links+1
	}

	return names
}
