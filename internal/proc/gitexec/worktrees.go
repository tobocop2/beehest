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

	"github.com/tobocop2/beehest/internal/fstree"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// movedRef is the file of a worktree record that holds the next content of its gitdir file while the engine moves the folder.
const movedRef = "gitdir.beehest"

// treeMode is the mode of the folder of a new worktree.
const treeMode = 0o700

// noteMode is the mode of the movedRef file.
const noteMode = 0o600

// errNoRecord is the refusal of a move of a folder that no single record of the clone names.
var errNoRecord = errors.New("no single worktree record of the clone names the folder")

// add makes the empty folder of the new worktree and lets git fill it, so git needs no right on the folder that holds the worktrees of other items. The
// folder is the first absolute path of args.
func (c call) add(ctx context.Context, args []string) model.CommandResult {
	at := slices.IndexFunc(args, filepath.IsAbs)
	if at < 0 {
		return c.run(ctx, args)
	}

	if err := c.settle(); err != nil {
		return refused(err)
	}

	tree, made, err := makeTree(args[at])
	if err != nil {
		return refused(err)
	}

	out := c.run(ctx, args, tree)
	if out.ExitCode != 0 && made {
		_ = os.Remove(tree) // a folder that git filled in part is not empty and stays, as git leaves it
	}

	return out
}

// makeTree makes the empty folder at path and the folders above it. It returns the exact path, and whether this call made the folder.
func makeTree(path string) (string, bool, error) {
	if err := os.MkdirAll(filepath.Dir(path), treeMode); err != nil {
		return "", false, fmt.Errorf("make the folder that holds the worktree: %w", err)
	}

	tree, err := sandbox.ExactPath(path)
	if err != nil {
		return "", false, err
	}

	err = os.Mkdir(tree, treeMode)
	if err != nil && !errors.Is(err, fs.ErrExist) {
		return "", false, fmt.Errorf("make the folder of the worktree: %w", err)
	}

	return tree, err == nil, nil
}

// move renames the folder of a worktree and writes its new place in its record. The words are the folder and its new path. The new place goes into movedRef
// before the rename, so settle can end a move that stopped half way.
func (c call) move(words []string) model.CommandResult {
	if len(words) != 2 || c.clone == "" {
		return refused(errors.New("a move of a worktree takes the folder and its new path, in a project with a clone"))
	}

	from, errFrom := sandbox.ExactPath(words[0])
	to, errTo := sandbox.ExactPath(words[1])

	if err := errors.Join(errFrom, errTo, c.settle()); err != nil {
		return refused(err)
	}

	if _, err := os.Lstat(to); !errors.Is(err, fs.ErrNotExist) {
		return refused(fmt.Errorf("the folder %s exists", to))
	}

	if err := c.inClone(func(clone *os.Root) error { return c.rename(clone, from, to) }); err != nil {
		return refused(fmt.Errorf("move the worktree %s: %w", from, err))
	}

	return model.CommandResult{}
}

// inClone runs change with the folder of the clone open, so that no link in it leads change to a file outside.
func (c call) inClone(change func(clone *os.Root) error) error {
	clone, err := os.OpenRoot(c.clone)
	if err != nil {
		return err
	}
	defer clone.Close()

	return change(clone)
}

// rename is move for the clone, from and to that move checked.
func (c call) rename(clone *os.Root, from, to string) error {
	record, err := c.recordOf(from)
	if err != nil {
		return err
	}

	next := filepath.Join(record, movedRef)
	if err := writeNew(clone, next, filepath.Join(to, dotGit)+"\n"); err != nil {
		return err
	}

	if err := os.Rename(from, to); err != nil {
		return errors.Join(err, clone.Remove(next))
	}

	return clone.Rename(next, filepath.Join(record, gitdirRef))
}

// writeNew writes text to a new file at name in root, and first removes what is there.
func writeNew(root *os.Root, name, text string) error {
	if err := root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, noteMode)
	if err != nil {
		return err
	}

	_, err = file.WriteString(text)

	return errors.Join(err, file.Close())
}

// recordsOf returns the worktree records of the clone, as paths in the clone.
func (c call) recordsOf() []string {
	if c.clone == "" {
		return nil
	}

	folder := filepath.Join(dotGit, records)

	var found []string
	for _, entry := range entriesOf(filepath.Join(c.clone, folder)) {
		found = append(found, filepath.Join(folder, entry.Name()))
	}

	return found
}

// recordOf returns the one record of the clone that names the worktree at tree. Git refuses a move of a locked worktree and of one with a submodule, and
// so does the engine.
func (c call) recordOf(tree string) (string, error) {
	named := slices.DeleteFunc(c.recordsOf(), func(record string) bool {
		return gitfileOf(filepath.Join(c.clone, record)) != filepath.Join(tree, dotGit)
	})
	if len(named) != 1 {
		return "", errNoRecord
	}

	for _, name := range []string{"locked", "modules"} {
		if _, err := os.Lstat(filepath.Join(c.clone, named[0], name)); !errors.Is(err, fs.ErrNotExist) {
			return "", errors.New("the worktree is locked or holds a submodule")
		}
	}

	return named[0], nil
}

// settle ends each move that stopped half way. The folder is at its new place, and its .git file names the record: the record takes the new place. In every
// other case the folder did not move, and the note of the move goes.
func (c call) settle() error {
	for _, record := range c.recordsOf() {
		text, err := fstree.ReadRegular(filepath.Join(c.clone, record, movedRef), maxRecordBytes)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err := c.settleOne(record, strings.TrimSpace(string(text))); err != nil {
			return fmt.Errorf("end the move of a worktree of %s: %w", c.clone, err)
		}
	}

	return nil
}

// settleOne is settle for the record whose movedRef names the .git file link.
func (c call) settleOne(record, link string) error {
	full, next := filepath.Join(c.clone, record), filepath.Join(record, movedRef)

	_, before := os.Lstat(gitfileOf(full))
	moved := namedBy(link) == full && errors.Is(before, fs.ErrNotExist)

	return c.inClone(func(clone *os.Root) error {
		if moved {
			return clone.Rename(next, filepath.Join(record, gitdirRef))
		}

		return clone.Remove(next)
	})
}

// remove lets git check and empty the folder and drop the record, and then removes the empty folder. Git needs no right on the folder that holds it. A
// folder that git refused to empty stays. The folder is the last word of args.
func (c call) remove(ctx context.Context, args []string) model.CommandResult {
	tree, err := sandbox.ExactPath(args[len(args)-1])
	if errors.Is(err, fs.ErrNotExist) {
		return c.run(ctx, args)
	}

	if err != nil {
		return refused(err)
	}

	if _, err := os.Lstat(tree); errors.Is(err, fs.ErrNotExist) {
		return c.run(ctx, args)
	}

	out := c.run(ctx, args, tree)
	if out.ExitCode != 0 && os.Remove(tree) == nil {
		return model.CommandResult{Stdout: out.Stdout}
	}

	return out
}

// prune drops the record of each worktree whose folder the engine does not find. Git does not look itself, because an enforcer can hide the folder of a
// live worktree from it.
func (c call) prune(ctx context.Context) model.CommandResult {
	if err := c.settle(); err != nil {
		return refused(err)
	}

	list := c.run(ctx, []string{worktreeCommand, "list", "--porcelain"})

	for line := range strings.Lines(list.Stdout) {
		tree, found := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "worktree ")
		if !found {
			continue
		}

		if _, err := os.Lstat(tree); errors.Is(err, fs.ErrNotExist) {
			_ = c.run(ctx, []string{worktreeCommand, "remove", "--force", tree}) // git keeps the record of a locked worktree, as its own prune does
		}
	}

	list.Stdout = ""

	return list
}
