// Package workflow reads a Starlark workflow file with the files it loads, pins them by hash and checks them.
// It runs no workflow code and imports no workflow engine.
package workflow

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/model"
)

const (
	localPrefix    = "//"
	embeddedPrefix = "@beehest//"
	librarySuffix  = ".star"
	libraryFolder  = "lib"
)

//go:embed lib/*.star
var library embed.FS

// PinnedFile is one file of a run and its SHA-256, in hex. Path is relative to the folder of the workflow file, or starts with @beehest// for a library in the binary.
type PinnedFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// resolveModule turns the argument of a load into a file name: a path in the folder of the workflow, or a library in the binary.
func resolveModule(module string) (string, error) {
	if name, ok := strings.CutPrefix(module, embeddedPrefix); ok {
		if _, err := library.ReadFile(path.Join(libraryFolder, name)); err != nil || path.Base(name) != name {
			return "", fmt.Errorf("the binary has no library %q. %s", module, cmp.Or(newPlace(name), "Load a library such as "+embeddedPrefix+"queue.star"))
		}

		return module, nil
	}

	rel, local := strings.CutPrefix(module, localPrefix)
	if !local || !fs.ValidPath(rel) || !strings.HasSuffix(rel, librarySuffix) {
		return "", fmt.Errorf("cannot load %q. Load a file of the workflow folder such as \"%slib.star\", or a library such as \"%squeue.star\"", module, localPrefix, embeddedPrefix)
	}

	return rel, nil
}

// newPlace says where to load the functions of a library name that the binary does not hold. It returns an empty text for a name with no known place.
func newPlace(name string) string {
	switch name {
	case "review_fix.star":
		return `Load is_void, void_names and is_host_void from "@beehest//gate.star", and restart_steps, capped, kept_history, stopped_before and CLAIM_KEYS from "@beehest//guards.star". ` +
			`For each other name, copy examples/remediation/review_fix.star of the beehest repository into the folder of the workflow and load "//review_fix.star"`
	case "scope.star":
		return `Copy examples/remediation/scope.star of the beehest repository into the folder of the workflow and load "//scope.star"`
	default:
		return ""
	}
}

// readFile reads a pinned file by its name: from the folder, or from the binary.
func readFile(dir, name string) ([]byte, error) {
	if abs, ok := strings.CutPrefix(name, outsidePrefix); ok {
		return fs.ReadFile(os.DirFS(filepath.Dir(abs)), filepath.Base(abs))
	}

	if script, ok := strings.CutPrefix(name, scriptPrefix); ok {
		return fs.ReadFile(os.DirFS(repoRoot(dir)), script)
	}

	if lib, ok := strings.CutPrefix(name, embeddedPrefix); ok {
		return library.ReadFile(path.Join(libraryFolder, lib))
	}

	return fs.ReadFile(os.DirFS(dir), name)
}

func hashOf(data []byte) string {
	sum := sha256.Sum256(data)

	return hex.EncodeToString(sum[:])
}

// Pin reads the workflow file and every file it loads, and returns their hashes sorted by path. It runs no code.
func (c Checker) Pin(file string) ([]PinnedFile, error) {
	g := c.scan(file)
	if err := g.failure(); err != nil {
		return nil, err
	}

	pinned := make([]PinnedFile, 0, len(g.units))
	for name, u := range g.units {
		pinned = append(pinned, PinnedFile{Path: name, SHA256: hashOf(u.data)})
	}

	scripts, err := g.pinScripts()
	if err != nil {
		return nil, err
	}

	pinned = append(pinned, scripts...)

	slices.SortFunc(pinned, func(a, b PinnedFile) int { return strings.Compare(a.Path, b.Path) })

	return pinned, nil
}

// failure joins the problems that the scan found, and returns nil when it found none.
func (g *graph) failure() error {
	errs := make([]error, len(g.found))
	for i, d := range g.found {
		errs[i] = d
	}

	return errors.Join(errs...)
}

// pinScripts returns the hashes of the scripts that the command calls of the workflow run, in the repository and outside it.
func (g *graph) pinScripts() ([]PinnedFile, error) {
	inside, outside := g.scripts()
	pinned := make([]PinnedFile, 0, len(inside)+len(outside))

	for _, name := range inside {
		data, err := readFile(g.dir, scriptPrefix+name)
		if err != nil {
			return nil, fmt.Errorf("read the script %s: %w", name, err)
		}

		pinned = append(pinned, PinnedFile{Path: scriptPrefix + name, SHA256: hashOf(data)})
	}

	return append(pinned, pinOutside(outside)...), nil
}

// pinOutside returns the hashes of the files outside the repository that start with a shebang line. A compiled program, such as a system tool,
// is not a script of the workflow and can change with the system. A file that does not read is left to the run, as before.
func pinOutside(paths []string) []PinnedFile {
	var pinned []PinnedFile

	for _, abs := range paths {
		data, err := readFile("", outsidePrefix+abs)
		if err != nil || !bytes.HasPrefix(data, []byte(shebang)) {
			continue
		}

		pinned = append(pinned, PinnedFile{Path: outsidePrefix + abs, SHA256: hashOf(data)})
	}

	return pinned
}

// Sources holds the bytes of the files that a run pinned. A run executes these bytes and no others.
type Sources struct {
	main    string
	dir     string
	data    map[string][]byte
	modules map[string]starlark.StringDict
}

// readPinned reads a pinned file and compares its hash with the pin.
func readPinned(dir string, p PinnedFile) ([]byte, error) {
	shown := strings.TrimPrefix(p.Path, outsidePrefix)

	data, err := readFile(dir, p.Path)
	if err != nil {
		// A library is part of the binary, so no file can be restored.
		if strings.HasPrefix(p.Path, embeddedPrefix) {
			if _, gone := resolveModule(p.Path); gone != nil {
				return nil, fmt.Errorf("read %s: %w", shown, gone)
			}
		}

		return nil, fmt.Errorf("read %s: %w. Restore the file, or cancel the run and start again", shown, err)
	}

	if got := hashOf(data); got != p.SHA256 {
		return nil, fmt.Errorf("%s changed since the run started: it had hash %s and has hash %s. Restore the file, or cancel the run and start again", shown, p.SHA256, got)
	}

	return data, nil
}

// Open reads each pinned file once and compares its hash with the pin. A file that changed is an error, and nothing runs.
func Open(file string, pinned []PinnedFile) (*Sources, error) {
	dir := filepath.Dir(file)
	s := &Sources{main: filepath.Base(file), dir: dir, data: map[string][]byte{}, modules: map[string]starlark.StringDict{}}

	for _, p := range pinned {
		data, err := readPinned(dir, p)
		if err != nil {
			return nil, err
		}

		s.data[p.Path] = data
	}

	if _, ok := s.data[s.main]; !ok {
		return nil, fmt.Errorf("the run did not pin %s. Cancel the run and start again", s.main)
	}

	return s, nil
}

// Entry runs the top level of the workflow file on thread and returns its function name, which is main for an item that a user started
// and the entry of a spawn call for an item that spawn started. Loads are served from the pinned bytes.
func (s *Sources) Entry(thread *starlark.Thread, predeclared starlark.StringDict, name string) (starlark.Value, error) { //nolint:ireturn // a global of a file can be any value
	thread.Load = func(t *starlark.Thread, module string) (starlark.StringDict, error) {
		return s.load(t, module, predeclared)
	}

	globals, err := s.exec(thread, s.main, predeclared)
	if err != nil {
		return nil, err
	}

	entry, ok := globals[name]
	if !ok {
		return nil, fmt.Errorf("%s defines no function %s; add def %s(item)", s.main, name, name)
	}

	return entry, nil
}

// Defines reports whether the workflow file has a function of that name at the top level. It reads the globals that Entry made, so it is false before Entry ran.
func (s *Sources) Defines(name string) bool {
	_, ok := s.modules[s.main][name].(starlark.Callable)

	return ok
}

func (s *Sources) load(thread *starlark.Thread, module string, predeclared starlark.StringDict) (starlark.StringDict, error) {
	name, err := resolveModule(module)
	if err != nil {
		return nil, err
	}

	if done, ok := s.modules[name]; ok {
		return done, nil
	}

	if _, ok := s.data[name]; !ok {
		return nil, fmt.Errorf("the run did not pin %q. Cancel the run and start again", module)
	}

	return s.exec(thread, name, predeclared)
}

func (s *Sources) exec(thread *starlark.Thread, name string, predeclared starlark.StringDict) (starlark.StringDict, error) {
	globals, err := starlark.ExecFileOptions(model.StarlarkFileOptions(), thread, name, s.data[name], predeclared)
	if err != nil {
		return nil, err
	}

	globals.Freeze()
	s.modules[name] = globals

	return globals, nil
}
