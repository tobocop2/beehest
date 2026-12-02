package main

import (
	"context"
	"strconv"
	"strings"
)

// The methods of this file are the write sides of the forge that a round needs (the sync and the cut). The scripts of a round ran these through a fake remedy tool;
// the engine now calls them on the forge, so the stand-in forge does them on the bare repository.

// CreateBranch makes the branch at sha.
func (f swarmForgeAt) CreateBranch(ctx context.Context, branch, sha string) error {
	_, err := f.git(ctx, "update-ref", "refs/heads/"+branch, sha)

	return err
}

// CommitsAhead counts the commits of head that base lacks.
func (f swarmForgeAt) CommitsAhead(ctx context.Context, base, head string) (int, error) {
	out, err := f.git(ctx, "rev-list", "--count", "refs/heads/"+base+"..refs/heads/"+head)
	if err != nil {
		return 0, err
	}

	return strconv.Atoi(out)
}

// MergeBranch merges head into base with a merge commit in the bare repository and returns the commit.
func (f swarmForgeAt) MergeBranch(ctx context.Context, base, head string) (string, error) {
	tip, err := f.git(ctx, "rev-parse", "refs/heads/"+base)
	if err != nil {
		return "", err
	}

	other, err := f.git(ctx, "rev-parse", "refs/heads/"+head)
	if err != nil {
		return "", err
	}

	tree, err := f.git(ctx, "merge-tree", "--write-tree", tip, other)
	if err != nil {
		return "", err
	}

	tree, _, _ = strings.Cut(tree, "\n")

	commit, err := f.git(ctx, "commit-tree", tree, "-p", tip, "-p", other, "-m", "merge")
	if err != nil {
		return "", err
	}

	_, err = f.git(ctx, "update-ref", "refs/heads/"+base, commit)

	return commit, err
}

// SetDraft changes nothing: the stand-in forge keeps no draft state.
func (swarmForgeAt) SetDraft(context.Context, int, bool) error { return nil }

// ClosePR changes nothing: the stand-in forge keeps no closed state.
func (swarmForgeAt) ClosePR(context.Context, int, string) error { return nil }
