package gitexec

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/fstree"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec/internal/gitbin"
)

// exitRefused is the exit code of a pinned call that git did not run: the folder is unknown, the clone config cannot be read, or it holds a setting
// outside the allow list.
const exitRefused = 128

const (
	dotGit    = ".git"
	records   = "worktrees"
	gitdirRef = "gitdir"
	// maxRecordBytes is the most bytes of a gitdir file, which holds one path.
	maxRecordBytes = 64 << 10
)

// ErrUnknownRepository is the error for a folder that is neither a clone nor a worktree that a clone of the engine holds a record of.
var ErrUnknownRepository = errors.New("the folder is not a clone or a worktree that beehest made")

// Repository is a git repository that the engine names: its git dir, its common dir and its work tree.
type Repository struct {
	GitDir    string
	CommonDir string
	WorkTree  string
}

// SettingError is the refusal of a clone whose config holds settings outside the allow list.
type SettingError struct {
	Clone string
	Keys  []string
}

// Error names the settings and the command that removes them.
func (e *SettingError) Error() string {
	return fmt.Sprintf("the git config of %s holds %s, which beehest does not allow, so beehest runs no git there. Remove each with git config --unset <setting> in %s.",
		e.Clone, strings.Join(e.Keys, ", "), e.Clone)
}

// refused is the result of a call that git did not run, with the reason err.
func refused(err error) model.CommandResult {
	return model.CommandResult{ExitCode: exitRefused, Stderr: err.Error(), SetupErr: err}
}

// env returns the variables that name the repository to git.
func (r Repository) env() []string {
	return []string{"GIT_DIR=" + r.GitDir, "GIT_COMMON_DIR=" + r.CommonDir, "GIT_WORK_TREE=" + r.WorkTree}
}

// check refuses the repository when checkFolder refuses its git folder, or when its config holds a setting outside the allow list. The listing reads no
// include and starts no program.
func (r Repository) check(ctx context.Context, timeout time.Duration) error {
	if err := checkFolder(ctx, r.CommonDir, timeout); err != nil {
		return err
	}

	return checkConfig(ctx, filepath.Join(r.CommonDir, "config"), r.WorkTree, filepath.Dir(r.CommonDir), timeout)
}

// checkFolder refuses the git folder common when checkEntry refuses an entry of it. The engine works only in a git folder of plain files and folders.
// The walk ends with ctx and after timeout, where zero means no limit.
func checkFolder(ctx context.Context, common string, timeout time.Duration) error {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)

		defer cancel()
	}

	return filepath.WalkDir(common, func(path string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return fmt.Errorf("look at the git folder of %s: %w", filepath.Dir(common), ctx.Err())
		}

		return checkEntry(common, path, entry, err)
	})
}

// checkEntry refuses a link, a named pipe and a folder that cannot be read. An entry that is gone is no reason to stop. It leaves out the hooks, a link at
// that name too, because no call reads them. It leaves out the content of each folder of the object store, where git makes each file under a new name. The
// socket of a file monitor may be there.
func checkEntry(common, path string, entry fs.DirEntry, err error) error {
	clone, hooks := filepath.Dir(common), filepath.Join(common, "hooks")

	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("beehest cannot read %s in the git folder of %s, so it runs no git there. Make the folder readable, for example with chmod 700", path, clone)
	case path != hooks && entry.Type()&(fs.ModeSymlink|fs.ModeNamedPipe) != 0:
		return fmt.Errorf("the git folder of %s holds a link or a named pipe, so beehest runs no git there. Remove %s", clone, path)
	case entry.IsDir() && (path == hooks || filepath.Dir(path) == filepath.Join(common, "objects")):
		return fs.SkipDir
	}

	return nil
}

// configCommand is the git command that reads the config files.
const configCommand = "config"

// CheckBare refuses the bare repository dir when its config holds a setting outside the allow list. A repository with no config file yet passes.
func CheckBare(ctx context.Context, dir string, timeout time.Duration) error {
	config := filepath.Join(dir, "config")
	if _, err := os.Stat(config); errors.Is(err, os.ErrNotExist) {
		return nil
	}

	return checkConfig(ctx, config, dir, dir, timeout)
}

// checkConfig lists the keys of the config file in the folder from and refuses the ones outside the allow list. name is the repository in the messages.
func checkConfig(ctx context.Context, config, from, name string, timeout time.Duration) error {
	listing := gitbin.Run(proc.WithReadOnly(ctx), start(New(from, timeout).ExecRunner, false),
		[]string{configCommand, "--file", config, "--list", "--null", "--no-includes"})

	if listing.ExitCode != 0 {
		return fmt.Errorf("read the git settings of %s: %s", name, strings.TrimSpace(listing.Stderr))
	}

	if outside := outsideKeys(listing.Stdout); len(outside) > 0 {
		return &SettingError{Clone: name, Keys: outside}
	}

	return nil
}

// outsideKeys returns each key of a listing that is not on the allow list, once. Each entry of the listing is a key, a newline and the value, and ends with a
// NUL byte, because a subsection can hold a space and a value can hold a newline.
func outsideKeys(listing string) []string {
	var outside []string

	for entry := range strings.FieldsFuncSeq(listing, func(r rune) bool { return r == 0 }) {
		key, value, _ := strings.Cut(entry, "\n")
		if !allowed(key, value) && !slices.Contains(outside, key) {
			outside = append(outside, key)
		}
	}

	return outside
}

// allowed reports whether git clone, git worktree add, a local identity or the engine writes key with value. Every other setting is refused. The hooks
// folder is allowed only as the empty place that model.GitHooksValue names, so a setting cannot name a folder that holds a hook.
func allowed(key, value string) bool {
	if key == strings.ToLower(model.GitHooksKey) {
		return value == model.GitHooksValue
	}

	switch key {
	case "core.repositoryformatversion", "core.filemode", "core.bare", "core.logallrefupdates", "core.ignorecase", "core.precomposeunicode",
		"core.symlinks", "extensions.objectformat", "extensions.refstorage", "extensions.relativeworktrees", "user.name", "user.email":
		return true
	}

	return allowedSubsection(key)
}

// allowedSubsection reports whether key names a remote or branch setting that git clone and git worktree add write.
func allowedSubsection(key string) bool {
	section, rest, _ := strings.Cut(key, ".")
	cut := strings.LastIndex(rest, ".")

	if cut <= 0 {
		return false
	}

	switch section + rest[cut:] {
	case "remote.url", "remote.fetch", "branch.remote", "branch.merge":
		return true
	}

	return false
}

// Repositories finds the repository of a folder among the clones in one folder.
type Repositories struct {
	root string
}

// NewRepositories returns the finder for the clones in root.
func NewRepositories(root string) Repositories {
	return Repositories{root: root}
}

// Clone returns the repository of the clone at dir, which must be a folder of the root.
func (r Repositories) Clone(dir string) (Repository, error) {
	root, err := filepath.EvalSymlinks(r.root)
	if err != nil {
		return Repository{}, fmt.Errorf("find the clones: %w", err)
	}

	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || filepath.Dir(resolved) != root {
		return Repository{}, fmt.Errorf("%w: %s", ErrUnknownRepository, dir)
	}

	git := filepath.Join(resolved, dotGit)
	if info, err := os.Lstat(git); err != nil || !info.IsDir() {
		return Repository{}, fmt.Errorf("%w: %s", ErrUnknownRepository, dir)
	}

	return Repository{GitDir: git, CommonDir: git, WorkTree: resolved}, nil
}

// Of returns the repository of dir: a clone of the root, or a linked worktree whose record one clone holds. It reads the records of the clones and never
// a file in dir.
func (r Repositories) Of(dir string) (Repository, error) {
	if repo, err := r.Clone(dir); err == nil {
		return repo, nil
	}

	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return Repository{}, fmt.Errorf("%w: %s", ErrUnknownRepository, dir)
	}

	found := r.records(filepath.Join(resolved, dotGit))
	if len(found) != 1 {
		return Repository{}, fmt.Errorf("%w: %s", ErrUnknownRepository, dir)
	}

	found[0].WorkTree = resolved

	return found[0], nil
}

// records returns the worktree records of the clones whose gitdir file names gitfile.
func (r Repositories) records(gitfile string) []Repository {
	var found []Repository

	for _, clone := range entriesOf(r.root) {
		common := filepath.Join(r.root, clone.Name(), dotGit)

		for _, entry := range entriesOf(filepath.Join(common, records)) {
			record := filepath.Join(common, records, entry.Name())

			named, err := fstree.ReadRegular(filepath.Join(record, gitdirRef), maxRecordBytes)
			if err == nil && resolvedFrom(record, strings.TrimSpace(string(named))) == gitfile {
				found = append(found, Repository{GitDir: record, CommonDir: common})
			}
		}
	}

	return found
}

// resolvedFrom returns the .git file that the gitdir file of record names. Git writes a relative name, from the record, when worktree.useRelativePaths
// is set. A relative name whose file is gone names nothing.
func resolvedFrom(record, named string) string {
	if filepath.IsAbs(named) {
		return named
	}

	resolved, err := filepath.EvalSymlinks(filepath.Join(record, named))
	if err != nil {
		return ""
	}

	return resolved
}

// entriesOf returns the entries of dir, or none when dir cannot be read: a root or a clone that cannot be read holds no record.
func entriesOf(dir string) []os.DirEntry {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}

	return entries
}
