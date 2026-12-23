package worktree

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/proc"
)

// PullRef returns the ref of the clone and of each lane that holds the head of the pull request pr.
func PullRef(pr int) string {
	return "refs/remotes/origin/pr-" + strconv.Itoa(pr)
}

// FetchPull fetches the head of the pull request pr of the project from the remote that the engine read, into the push repository, which reads no setting of the clone config.
// It copies the head to PullRef(pr) of the clone and of the lane of the item over the file transport. Every git call runs with the hooks off.
// It checks nothing out: the worktree of the item stays as it is, so a later run of the item finds no code of the pull request there. Reviews.Checkout makes a folder at the head.
// The head of a pull request of a fork is under refs/pull on the remote, so the call reads that ref and no branch. It returns the commit that the head names.
// The lane of the item must exist. A project with no source and no forge, and a pull request that the remote does not hold, are errors.
func (p Pusher) FetchPull(ctx context.Context, project, item string, pr int) (string, error) {
	remote, err := p.pushRemote(project)
	if err != nil {
		return "", err
	}

	var head string

	err = p.Clones.InPush(ctx, project, remote, func(clone string, repo Push) error {
		var err error

		if head, err = readPullHead(ctx, repo, remote, pr); err != nil {
			return err
		}

		return p.copyPull(ctx, clone, p.Lane(clone, item), repo.Dir, pr)
	})

	return head, err
}

// readPullHead fetches refs/pull/pr/head of the remote into PullRef(pr) of the push repository and returns the commit that it names.
func readPullHead(ctx context.Context, repo Push, remote string, pr int) (string, error) {
	spec := "+refs/pull/" + strconv.Itoa(pr) + "/head:" + PullRef(pr)

	if _, err := repo.Run(ctx, "fetch", "-q", "--no-tags", "--no-write-fetch-head", "--", remote, spec); err != nil {
		return "", fmt.Errorf("fetch the head of pull request %d: %w", pr, err)
	}

	tip, err := repo.Run(proc.WithReadOnly(ctx), "rev-parse", "--verify", PullRef(pr)+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("read the head of pull request %d: %w", pr, err)
	}

	return strings.TrimSpace(tip), nil
}

// copyPull copies PullRef(pr) from the push repository into the clone and the lane.
func (p Pusher) copyPull(ctx context.Context, clone, lane, from string, pr int) error {
	ref := PullRef(pr)

	for _, dir := range []string{clone, lane} {
		if err := p.Clones.Run(ctx, dir, "fetch", "-q", "--no-tags", "--no-write-fetch-head", from, "+"+ref+":"+ref); err != nil {
			return fmt.Errorf("copy the head of pull request %d into %s: %w", pr, dir, err)
		}
	}

	return nil
}
