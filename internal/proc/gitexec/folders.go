package gitexec

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/tobocop2/beehest/internal/fstree"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// Folders keeps, for each project folder with no clone, the git folder outside it that git may write. A run keeps the folder that GitFolder returned before
// its first step. The zero Folders is ready, and every guard of one program shares one.
type Folders struct {
	mu   sync.Mutex
	kept map[string]string
	// passed holds each project folder whose settings the enforcer of the machine can follow (see checkReach).
	passed map[string]bool
}

// Keep sets the git folder of the project folder dir.
func (f *Folders) Keep(dir, folder string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.kept == nil {
		f.kept = map[string]string{}
	}

	f.kept[dir] = folder
}

// of returns the kept git folder of the project folder dir. A folder that no run kept, as in a run of an earlier build, is read once and kept.
func (f *Folders) of(dir string) string {
	f.mu.Lock()
	folder, found := f.kept[dir]
	f.mu.Unlock()

	if !found {
		folder = GitFolder(dir)
		f.Keep(dir, folder)
	}

	return folder
}

// checkOnce runs check for the project folder dir until it gives no error.
func (f *Folders) checkOnce(dir string, check func() error) error {
	f.mu.Lock()
	passed := f.passed[dir]
	f.mu.Unlock()

	if passed {
		return nil
	}

	err := check()
	if err == nil {
		f.pass(dir)
	}

	return err
}

// pass keeps that the check of the project folder dir gave no error.
func (f *Folders) pass(dir string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.passed == nil {
		f.passed = map[string]bool{}
	}

	f.passed[dir] = true
}

// projectFolder is the context key of the folder that WithProjectFolder stores.
type projectFolder struct{}

// WithProjectFolder returns a context for the git calls in a copy of the project folder dir, which use the git folder of dir.
func WithProjectFolder(ctx context.Context, dir string) context.Context {
	return context.WithValue(ctx, projectFolder{}, dir)
}

// foldersOf returns the real path of the work folder dir and the project folder that it is a copy of, or its own path again.
func foldersOf(ctx context.Context, dir string) (tree, project string, err error) {
	if tree, err = filepath.EvalSymlinks(dir); err != nil {
		return "", "", err
	}

	project, err = projectFolderOf(ctx, tree)

	return tree, project, err
}

// projectFolderOf returns the real path of the folder that WithProjectFolder stored in ctx, or tree when it stored none.
func projectFolderOf(ctx context.Context, tree string) (string, error) {
	dir, ok := ctx.Value(projectFolder{}).(string)
	if !ok {
		return tree, nil
	}

	return filepath.EvalSymlinks(dir)
}

// folderCall returns the call that spec starts in the folder of a project with no clone. The owner names that folder, so it can be a link: the call works in
// the folder that the link leads to. The call writes its work folder, the project folder that the work folder is a copy of, and the git folder that the run
// kept. It reads the top folder of the repository. A project with its sandbox off runs git with no enforcer.
func (r Runner) folderCall(ctx context.Context, spec proc.ExecRunner) (call, error) {
	tree, project, err := foldersOf(ctx, spec.Dir)
	if err != nil {
		return call{}, err
	}

	spec.Dir = tree
	made := call{git: spec, write: []string{tree, project}}

	if r.guard.off != nil && r.guard.off(r.project) {
		return made, nil
	}

	if made.tools, err = r.guard.toolsOf(ctx, r.project); err != nil {
		return call{}, err
	}

	return r.guard.folders.open(ctx, made, project)
}

// open returns made with the git folder of the project folder project, or an error when the enforcer cannot follow the git settings of that folder.
func (f *Folders) open(ctx context.Context, made call, project string) (call, error) {
	top := topOf(project)
	if top == "" {
		return made, nil
	}

	made.read = []string{top}
	common := filepath.Join(top, dotGit)

	if folder := f.of(project); folder != "" {
		var err error
		if common, err = sandbox.ExactPath(folder); err != nil {
			return call{}, err
		}

		made.write = append(made.write, common)
	}

	return made, f.checkOnce(project, func() error { return made.checkReach(ctx, project, common) })
}

// topOf returns the nearest folder, from dir up, that holds a git folder or the .git file of one, as git looks for it, or "" when there is none.
func topOf(dir string) string {
	for {
		dot := filepath.Join(dir, dotGit)
		if info, err := os.Lstat(dot); err == nil && (!info.IsDir() || holdsHead(dot)) {
			return dir
		}

		above := filepath.Dir(dir)
		if above == dir {
			return ""
		}

		dir = above
	}
}

// holdsHead reports whether folder has the HEAD file that each git folder has.
func holdsHead(folder string) bool {
	_, err := os.Lstat(filepath.Join(folder, headFile))

	return err == nil
}

// isFolder reports whether path is a folder, and not a link to one.
func isFolder(path string) bool {
	info, err := os.Lstat(path)

	return err == nil && info.IsDir()
}

// inside reports whether path is folder or lies below it. Both are real paths.
func inside(folder, path string) bool {
	return path == folder || strings.HasPrefix(path, strings.TrimSuffix(folder, "/")+"/")
}

// GitFolder returns the git folder outside dir that git writes for a call in dir, or "" when there is none or dir holds it. dir is a folder of a repository, a
// linked worktree, a submodule, or a repository with a separate git folder. A .git file can name any folder, so the folder that it names must name dir in
// turn, or be a separate git folder that names no work tree. A run reads all this before its first step.
func GitFolder(dir string) string {
	tree, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return ""
	}

	top := topOf(tree)
	if top == "" {
		return ""
	}

	folder := filepath.Join(top, dotGit)
	if !isFolder(folder) {
		folder = folderNamedBy(folder)
	}

	if folder == "" || inside(tree, folder) {
		return ""
	}

	return folder
}

// folderNamedBy returns the git folder that the .git file dot names, or "" when that folder belongs to another work tree.
func folderNamedBy(dot string) string {
	named := namedBy(dot)
	if named == "" {
		return ""
	}

	if common := filepath.Dir(filepath.Dir(named)); filepath.Base(filepath.Dir(named)) == records && holdsHead(common) {
		if gitfileOf(named) == dot {
			return common
		}

		return ""
	}

	return separateFolder(named, dot)
}

// separateFolder returns named, the folder that the .git file dot names, when it is a git folder whose config names the folder of dot or no work tree, or "".
func separateFolder(named, dot string) string {
	config, err := fstree.ReadRegular(filepath.Join(named, configFile), maxConfigBytes)
	if err != nil || !holdsHead(named) {
		return ""
	}

	if tree := valueOf(string(config), "worktree"); tree != "" {
		if resolvedFrom(named, tree) == filepath.Dir(dot) {
			return named
		}

		return ""
	}

	if filepath.Base(named) == dotGit || valueOf(string(config), "bare") == "true" {
		return ""
	}

	return named
}

// valueOf returns the last value of key in the text of a config that git wrote, or "".
func valueOf(config, key string) string {
	found := ""

	for line := range strings.Lines(config) {
		if name, value, ok := strings.Cut(line, "="); ok && strings.EqualFold(strings.TrimSpace(name), key) {
			found = strings.Trim(strings.TrimSpace(value), `"`)
		}
	}

	return found
}

// namedBy returns the real path of the folder that the .git file dot names, by an absolute path or by one from the folder of dot, or "" when it names none.
func namedBy(dot string) string {
	text, err := fstree.ReadRegular(dot, maxRecordBytes)
	if err != nil {
		return ""
	}

	named, ok := strings.CutPrefix(strings.TrimSpace(string(text)), "gitdir: ")
	if !ok {
		return ""
	}

	if !filepath.IsAbs(named) {
		named = filepath.Join(filepath.Dir(dot), named)
	}

	folder, err := filepath.EvalSymlinks(named)
	if err != nil {
		return ""
	}

	return folder
}

// gitfileOf returns the .git file that the gitdir file of record names, or "" when it cannot be read.
func gitfileOf(record string) string {
	named, err := fstree.ReadRegular(filepath.Join(record, gitdirRef), maxRecordBytes)
	if err != nil {
		return ""
	}

	return resolvedFrom(record, strings.TrimSpace(string(named)))
}
