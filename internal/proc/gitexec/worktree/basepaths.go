package worktree

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/proc"
)

// ErrNoOneBase is the error of a move whose commits hold lines of a base that have no single common commit.
var ErrNoOneBase = errors.New("the commits hold lines of the base with no single common commit, so beehest cannot tell which files came with the base")

// Committed returns the paths that the item changed between the commits start and head, sorted. A path that came unchanged with one of the bases is none of them.
// A path whose change in a base the head holds the commit of, and not the text, is one of them.
// It reads the push repository, which only the engine writes. It copies both commits there and fetches each base from the remote, so no file of the lane decides the answer.
func (p Pusher) Committed(ctx context.Context, project, item string, bases []string, start, head string) (paths []string, err error) {
	err = p.Clones.Hold(ctx, project, func(string) (held error) {
		paths, held = p.committedHeld(ctx, project, item, bases, start, head)

		return held
	})

	return paths, err
}

// committedHeld is Committed while it holds the lock of the clone.
func (p Pusher) committedHeld(ctx context.Context, project, item string, bases []string, start, head string) ([]string, error) {
	folder, program, err := p.CopySource(project, item)
	if err != nil {
		return nil, err
	}

	root, dir := PushRepository(p.Clones.Repos, project)

	if err := copyCommits(ctx, root, dir, folder, program, start, head); err != nil {
		return nil, err
	}

	if err := p.Clones.fetchEach(ctx, project, bases); err != nil {
		return nil, err
	}

	return baseJoin{git: PushLocal(dir), dir: dir, start: start, head: head}.committed(ctx, bases)
}

// fetchEach fetches each base of the project from its remote into the push repository.
func (c Clones) fetchEach(ctx context.Context, name string, bases []string) error {
	project, err := c.Project(name)
	if err != nil {
		return err
	}

	for _, base := range bases {
		if err := c.fetchKnown(ctx, project, base); err != nil {
			return err
		}
	}

	return nil
}

// baseJoin reads the move of an item from the commit start to the commit head in the push repository dir.
type baseJoin struct {
	git         proc.Runner
	dir         string
	start, head string
}

// committed returns the paths that the item changed in the move.
func (j baseJoin) committed(ctx context.Context, bases []string) ([]string, error) {
	names, err := j.differ(ctx, j.start, j.head)
	if err != nil {
		return nil, err
	}

	came := map[string]bool{}

	for _, base := range bases {
		if err := j.sort(ctx, remoteRefPrefix+base, names, came); err != nil {
			return nil, fmt.Errorf("compare the commits with the base %s: %w", base, err)
		}
	}

	maps.DeleteFunc(names, func(name string, _ bool) bool { return came[name] })

	return slices.Sorted(maps.Keys(names)), nil
}

// sort reads the paths that the base ref changed between the base commit of start and that of head. It adds to names each one that the head does not hold as the base has it,
// and to came each other one that start held as its own base had it.
func (j baseJoin) sort(ctx context.Context, ref string, names, came map[string]bool) error {
	older, newer, err := j.bases(ctx, ref)
	if err != nil || newer == "" {
		return err
	}

	moved, movedErr := j.differ(ctx, older, newer)
	own, ownErr := j.differ(ctx, older, j.start)
	late, lateErr := j.differ(ctx, newer, j.head)

	for name := range moved {
		switch {
		case late[name]:
			names[name] = true
		case !own[name]:
			came[name] = true
		}
	}

	return errors.Join(movedErr, ownErr, lateErr)
}

// bases returns the commit of the base ref that start holds and the later one that head holds. Both are empty when head holds nothing of the base that start does not hold.
func (j baseJoin) bases(ctx context.Context, ref string) (older, newer string, err error) {
	was, wasErr := j.common(ctx, j.start, ref)
	now, nowErr := j.common(ctx, j.head, ref)

	if err := errors.Join(wasErr, nowErr); err != nil || len(now) == 0 || slices.Equal(was, now) {
		return "", "", err
	}

	if len(was) != 1 || len(now) != 1 {
		return "", "", ErrNoOneBase
	}

	if forward, err := j.holds(ctx, now[0], was[0]); err != nil || forward {
		return was[0], now[0], err
	}

	if back, err := j.holds(ctx, was[0], now[0]); err != nil || back {
		return "", "", err
	}

	return "", "", ErrNoOneBase
}

// holds reports whether the history of commit has the commit older.
func (j baseJoin) holds(ctx context.Context, commit, older string) (bool, error) {
	return saysIn(ctx, j.git, j.dir, gitMergeBase, "--is-ancestor", older, commit)
}

// common returns the best common commits of commit and the base ref, sorted. Git exits with the code 1 when there is none.
func (j baseJoin) common(ctx context.Context, commit, ref string) ([]string, error) {
	out := j.git.Run(proc.WithReadOnly(ctx), []string{gitMergeBase, "--all", commit, ref})
	if out.ExitCode == 1 {
		return nil, nil
	}

	return slices.Sorted(strings.FieldsSeq(out.Stdout)), GitExit(gitMergeBase, j.dir, out)
}

// differ returns the set of the paths that differ between two commits. A rename is the old path and the new one, and a submodule counts whatever its settings say.
func (j baseJoin) differ(ctx context.Context, from, to string) (map[string]bool, error) {
	out := j.git.Run(proc.WithReadOnly(ctx), []string{"diff", "--name-only", noRenames, "--ignore-submodules=none", "-z", from, to})

	paths := map[string]bool{}

	for name := range strings.SplitSeq(out.Stdout, "\x00") {
		if name != "" {
			paths[name] = true
		}
	}

	return paths, GitExit("diff", j.dir, out)
}
