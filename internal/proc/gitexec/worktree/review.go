package worktree

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/fstree"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// Review is the step of an item that needs a checkout. NoEdits is true for a step that edits nothing, and Sandboxed for a step that runs in a sandbox.
// At is the commit of the checkout. It is empty for the head of the item. State names the state folder of the run, and is empty for a run that recorded none.
type Review struct {
	Project, Item, Call string
	State               string
	At                  string
	NoEdits, Sandboxed  bool
}

// stateFolderPrefix starts the name of the folder of one state folder below the root of the checkouts.
const stateFolderPrefix = "state-"

// Reviews makes the checkouts of the steps that edit nothing. Root is the folder that holds them. Source returns the clone of a project.
type Reviews struct {
	Root   string
	Source func(project string) Source
}

// Checkout returns the folder that a step with no edits works in: a fresh detached worktree at the commit At, or at the head of the item, made with the code of the gate copy,
// and the function that discards it. The step cannot move a branch or leave a file in the worktree of the item. Any other step, and a project with no repository, works in dir.
func (r Reviews) Checkout(ctx context.Context, request Review, dir string) (string, func(), error) {
	if !request.NoEdits || !isRepository(dir) {
		return dir, func() {}, nil
	}

	clone := r.Source(request.Project)

	if err := request.held(ctx, dir, clone); err != nil {
		return "", nil, err
	}

	tmp, err := r.emptyFolder(ctx, request, dir, clone)
	if err != nil {
		return "", nil, err
	}

	return copyForReview(ctx, dir, tmp, cmp.Or(request.At, headRevision), clone, !request.Sandboxed)
}

// CheckoutAt returns a detached worktree of the repository of dir at the commit At of the request, and the function that discards it. folder makes the empty folder that holds it.
// The command that runs there may write it.
func CheckoutAt(ctx context.Context, request Review, dir string, clone Source, folder func() (string, error)) (string, func(), error) {
	if err := request.held(ctx, dir, clone); err != nil {
		return "", nil, err
	}

	tmp, err := folder()
	if err != nil {
		return "", nil, fmt.Errorf("make the folder for the checkout: %w", err)
	}

	return copyForReview(ctx, dir, tmp, request.At, clone, false)
}

// MissingCommitError is the refusal of a step that reads a commit which the clone of its item does not hold.
type MissingCommitError struct {
	Item, At string
	// Project is the project of the item. It is empty when the maker does not know it.
	Project string
	// Lead says which clone lacks the commit and what needs it. Empty means the clone of the item and a step that reads the commit.
	Lead string
	// Next is the sentence that names the commands which work. Empty means a cancel of the item and a new run.
	Next string
	Err  error
}

func (e *MissingCommitError) Error() string {
	next := cmp.Or(e.Next, fmt.Sprintf("Start the item again: beehest cancel %s, then %s", e.Item, strings.TrimSpace("beehest run "+e.Item+" "+e.Project)))

	lead := cmp.Or(e.Lead, fmt.Sprintf("the clone of item %s does not hold the commit %s that the step reads", e.Item, e.At))

	return fmt.Sprintf("%s. %s: %v", lead, next, e.Err)
}

// Unwrap returns the error of git.
func (e *MissingCommitError) Unwrap() error { return e.Err }

// held fails when the clone of the item does not hold the commit At. A review with no commit reads the head of the item, which the clone holds.
func (r Review) held(ctx context.Context, dir string, clone Source) error {
	if r.At == "" {
		return nil
	}

	if _, err := gitIn(proc.WithReadOnly(ctx), clone.Git.Runner(dir, 0), "cat-file", "-e", r.At+"^{commit}"); err != nil {
		return &MissingCommitError{Item: r.Item, At: r.At, Err: err}
	}

	return nil
}

// copyForReview adds the detached worktree of the review at the revision at in tmp and returns its folder and the function that discards it. A copy that fails leaves nothing in tmp.
// Only the first call of that function discards: after it, the folder and the name of the git record can belong to another copy.
// A step with no sandbox gets a checkout with no write bit (readOnly), because only the sandbox can deny the write.
func copyForReview(ctx context.Context, dir, tmp, at string, clone Source, readOnly bool) (string, func(), error) {
	copied, release, err := disposableTreeAt(ctx, dir, tmp, at, clone)
	leave := func() {
		if release != nil {
			release()
		}

		Discard(context.WithoutCancel(ctx), tmp, dir, clone)
	}

	if err == nil && readOnly {
		err = fstree.ReadOnly(copied.WorkTree)
	}

	if err != nil {
		leave()

		return "", nil, fmt.Errorf("make the checkout of the step: %w", err)
	}

	return copied.WorkTree, sync.OnceFunc(leave), nil
}

// emptyFolder makes the folder of the checkout of the step and leaves it empty: a checkout that an earlier run of the step left there is discarded first.
func (r Reviews) emptyFolder(ctx context.Context, request Review, dir string, clone Source) (string, error) {
	tmp, err := r.Folder(request)
	if err != nil {
		return "", fmt.Errorf("make the folder for the checkout of the review: %w", err)
	}

	Discard(ctx, tmp, dir, clone)

	if err = os.MkdirAll(tmp, ownerOnly); err != nil {
		return "", fmt.Errorf("make the folder for the checkout of the review: %w", err)
	}

	return tmp, nil
}

// Folder returns the folder of the checkout of one step of one item. The path is the same on every run of that step, so a rerun that resumes
// the session of the CLI starts in the working directory that holds the session. The root is a folder that only the owner can write.
// Each state folder of the owner has its own folder below the root, because two of them give one item the same names.
func (r Reviews) Folder(request Review) (string, error) {
	root := r.Root
	if err := os.Mkdir(root, ownerOnly); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}

	if err := fstree.TrustedRoot(root, os.Getuid()); err != nil {
		return "", err
	}

	if request.State != "" {
		root = filepath.Join(root, stateFolderPrefix+model.SafeName(request.State))
	}

	return filepath.Join(root, model.SafeName(request.Project), model.SafeName(request.Item), model.SafeName(cmp.Or(request.Call, "step"))), nil
}

// Detached adds and drops the detached worktrees that a program of the owner runs in. Root is the folder of the worktrees of the items. Clones holds the
// clones and their lock. Check checks the disk floor of a project before a worktree is made. Absent fails when the folder of a new worktree exists.
type Detached struct {
	Root   string
	Clones Clones
	Check  func(ctx context.Context, project string) error
	Absent func(dir string) error
}

// Detach adds a detached worktree of the project at sha, named name, and returns its folder.
func (w Detached) Detach(ctx context.Context, project config.Project, name, sha string) (string, error) {
	dir := filepath.Join(w.Root, model.SafeName(project.Name), model.SafeName(name))

	if err := w.Check(ctx, project.Name); err != nil {
		return dir, fmt.Errorf("add the worktree %s: %w", name, err)
	}

	err := w.Clones.Hold(ctx, project.Name, func(clone string) error {
		if err := w.Clones.Clone(ctx, project, clone); err != nil {
			return err
		}

		return w.addAt(ctx, clone, dir, name, sha)
	})

	return dir, err
}

// addAt adds a detached worktree of the clone at sha, in the absent folder dir.
func (w Detached) addAt(ctx context.Context, clone, dir, name, sha string) error {
	if err := w.Absent(dir); err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(dir), ownerOnly); err != nil {
		return fmt.Errorf("make the folder for the worktree %s: %w", name, err)
	}

	return w.Clones.Run(ctx, clone, "worktree", "add", "--force", "--detach", dir, sha)
}

// Drop removes the worktree dir that Detach added.
func (w Detached) Drop(ctx context.Context, project, dir string) error {
	return w.Clones.Hold(ctx, project, func(clone string) error {
		return w.Clones.Run(ctx, clone, "worktree", "remove", "--force", dir)
	})
}
