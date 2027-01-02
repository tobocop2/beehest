package worktree

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/proc"
)

// FromBase returns the names whose change between the commits start and head of the item came with base and with nothing else. An empty base means the base branch of the project.
// It reads the base from the push repository, which only the engine writes, and it copies both commits there, so no ref, graft or setting of the lane decides what the base holds.
// When a name is left that the known base does not explain, it fetches the base once and reads again, because the agent can have a newer base than the engine.
// When that fetch fails, it returns the error and the names that the first read explained. With any other error it returns no name.
func (p Pusher) FromBase(ctx context.Context, project, item, base, start, head string, names []string) (came []string, err error) {
	found, err := p.Clones.Project(project)
	if err != nil {
		return nil, err
	}

	folder, program, err := p.CopySource(project, item)
	if err != nil {
		return nil, err
	}

	root, dir := PushRepository(p.Clones.Repos, project)
	branch := cmp.Or(base, found.BaseBranch)
	join := baseJoin{git: PushLocal(dir), dir: dir, base: remoteRefPrefix + branch, start: start, head: head}

	err = p.Clones.Hold(ctx, project, func(string) (held error) {
		if held = copyCommits(ctx, root, dir, folder, program, start, head); held == nil {
			came, held = join.fetched(ctx, names, func() error { return p.Clones.fetchKnown(ctx, found, branch) })
		}

		return held
	})

	return came, err
}

// baseJoin reads what a move of an item from start to head took from the ref base, in the push repository dir.
type baseJoin struct {
	git         proc.Runner
	dir         string
	base        string
	start, head string
}

// fetched is names, and names once more after a fetch of the base when the first read leaves a name.
func (j baseJoin) fetched(ctx context.Context, names []string, fetch func() error) ([]string, error) {
	came, err := j.names(ctx, names)
	if err != nil || len(came) == len(names) {
		return came, err
	}

	if err := fetch(); err != nil {
		return came, err
	}

	return j.names(ctx, names)
}

// names returns those of names that the base changed between the base commit of start and the base commit of head, and that start and head each hold as their own base commit has them.
func (j baseJoin) names(ctx context.Context, names []string) ([]string, error) {
	older, newer, err := j.bases(ctx)
	if err != nil || newer == "" {
		return nil, err
	}

	moved, movedErr := j.changed(ctx, older, newer)
	own, ownErr := j.changed(ctx, older, j.start)
	late, lateErr := j.changed(ctx, newer, j.head)

	if err := errors.Join(movedErr, ownErr, lateErr); err != nil {
		return nil, err
	}

	return slices.DeleteFunc(slices.Clone(names), func(name string) bool { return !moved[name] || own[name] || late[name] }), nil
}

// bases returns the base commit of start and that of head. Both are empty when start or head has no single base commit, and when that of head does not come after that of start.
func (j baseJoin) bases(ctx context.Context) (older, newer string, err error) {
	if older, err = j.baseOf(ctx, j.start); err != nil || older == "" {
		return "", "", err
	}

	if newer, err = j.baseOf(ctx, j.head); err != nil || newer == "" {
		return "", "", err
	}

	if forward, err := saysIn(ctx, j.git, j.dir, gitMergeBase, "--is-ancestor", older, newer); !forward {
		return "", "", err
	}

	return older, newer, nil
}

// baseOf returns the commit of the base that the commit holds. It is empty when the push repository has no such base, and when the commit has none or more than one.
func (j baseJoin) baseOf(ctx context.Context, commit string) (string, error) {
	if known, err := saysIn(ctx, j.git, j.dir, gitRevParse, "--verify", "--quiet", j.base+"^{commit}"); !known {
		return "", err
	}

	out := j.git.Run(proc.WithReadOnly(ctx), []string{gitMergeBase, "--all", commit, j.base})
	if out.ExitCode == 1 {
		return "", nil
	}

	if err := GitExit(gitMergeBase, j.dir, out); err != nil {
		return "", err
	}

	found := strings.Fields(out.Stdout)
	if len(found) != 1 {
		return "", nil
	}

	return found[0], nil
}

// changed returns the set of the paths that differ between two commits. A rename is the old path and the new one.
func (j baseJoin) changed(ctx context.Context, from, to string) (map[string]bool, error) {
	out := j.git.Run(proc.WithReadOnly(ctx), []string{"diff", "--name-only", "--no-renames", "-z", from, to})

	paths := map[string]bool{}
	for name := range strings.SplitSeq(out.Stdout, "\x00") {
		paths[name] = true
	}

	return paths, GitExit("diff", j.dir, out)
}
