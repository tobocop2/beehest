package gomod

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"go/version"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	// readOnly is the GOFLAGS value of the download of all: go changes no module file.
	readOnly = "-mod=readonly"
	// modMode is the GOFLAGS value in which a plain download adds a go.mod line that go.sum lacks.
	modMode = "-mod=mod"
	// prunedFrom is the first go line whose go.mod lists every module that provides a package of the build.
	prunedFrom = "go1.17"
	// explicitCopy and plainCopy are the folders of the two spare copies, beside the folder of the download of all.
	explicitCopy = "detect-explicit"
	plainCopy    = "detect-plain"
)

// probe is one go mod download in a spare copy of the original module files, with its own GOFLAGS.
type probe struct {
	g    goCommand
	root *os.Root
	args []string
}

// pruned reports whether the go line names Go 1.17 or later. A go.mod with no go line reads as Go 1.16.
func pruned(goLine string) bool {
	return version.Compare("go"+goLine, prunedFrom) >= 0
}

// arguments returns the module@version argument of each requirement of the go.mod, after a -- so that no path of an agent-written go.mod reads as a flag.
func (m *modFile) arguments() []string {
	args := append(make([]string, 0, len(m.Require)+1), "--")
	for _, require := range m.Require {
		args = append(args, require.Path+"@"+require.Version)
	}

	return args
}

// with returns the command in the folder dir with flags as its GOFLAGS.
func (g goCommand) with(dir, flags string) goCommand {
	env := slices.DeleteFunc(slices.Clone(g.env), func(entry string) bool { return strings.HasPrefix(entry, "GOFLAGS=") })

	return goCommand{binary: g.binary, dir: dir, env: append(env, "GOFLAGS="+flags)}
}

// spec is the folder of a spare copy and the go mod download that runs in it with flags as GOFLAGS.
type spec struct {
	folder, flags string
	args          []string
}

// specsOf returns the explicit download of each requirement of the go.mod and the plain download, which finds the two kinds of missing line: a zip
// line that only a named module saves, and a go.mod line that only a build list load adds.
func specsOf(main *modFile) []spec {
	download := []string{"mod", "download"}

	return []spec{
		{explicitCopy, readOnly, append(slices.Clone(download), main.arguments()...)},
		{plainCopy, modMode, download},
	}
}

// probes makes the spare copies and returns one probe for each, or none for a main module that is a workspace or has a go line before 1.17. It runs
// before the download of all, so each copy holds the original files.
func (t *tree) probes(g goCommand, main *modFile) ([]probe, string) {
	if main == nil || !pruned(main.Go) {
		return nil, ""
	}

	var probes []probe

	for _, spec := range specsOf(main) {
		dir := filepath.Join(filepath.Dir(t.copy), spec.folder)

		root, note := t.spare(dir)
		if note != "" {
			return nil, note
		}

		probes = append(probes, probe{g: g.with(dir, spec.flags), root: root, args: spec.args})
	}

	return probes, ""
}

// spare copies the folder copy into the new folder dir and opens it, or returns the note of a failure. The tree closes the root with its own.
func (t *tree) spare(dir string) (*os.Root, string) {
	copied := os.CopyFS(dir, os.DirFS(t.copy))
	root, opened := os.OpenRoot(dir)
	t.spares = append(t.spares, root)

	if err := cmp.Or(copied, opened); err != nil {
		return nil, failed(fmt.Sprintf("a spare copy of the module files cannot be made (%v)", err))
	}

	return root, ""
}

// settled reports whether no probe changes the go.sum of its copy, so the build needs no go.sum line that the committed file lacks. With no probe it
// reports false, so the checksum files are written back as they always were.
func (t *tree) settled(ctx context.Context, probes []probe) bool {
	old := t.sums["go.sum"]

	return len(probes) > 0 && !slices.ContainsFunc(probes, func(p probe) bool { return p.changed(ctx, old) })
}

// changed runs the probe and reports whether it failed or changed the go.sum of its copy from old. A failed probe cannot say that the build needs no line.
func (p probe) changed(ctx context.Context, old sum) bool {
	if _, note := p.g.run(ctx, p.args...); note != "" {
		return true
	}

	data, err := p.root.ReadFile("go.sum")

	return err == nil && (!old.found || !bytes.Equal(data, old.data))
}
