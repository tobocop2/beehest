package worktree

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// seenRefs are the refs of the push repository that hold the branches of the remote as the last PushChange read them. They are apart from RemoteRefs, which keep a branch that left the remote.
const seenRefs = "refs/beehest/seen/"

// authorship prints a commit, then the name and the email of its author and of its committer, each after a NUL.
const authorship = "--format=%H%x00%an%x00%ae%x00%cn%x00%ce"

// PushChange reads what the push of ask changes on the remote of the project, and writes nothing there. Under the lock of the clone it fetches each branch of the remote into refs of their own in the push repository, and compares them there with the head, which it copies from the lane of the item.
// The caller pushes with a lease on Old, so git refuses the push when another commit reaches the branch after this read.
func (p Pusher) PushChange(ctx context.Context, project, item string, ask model.PushAsk) (model.PushChange, error) {
	remote, err := p.pushRemote(project)
	if err != nil {
		return model.PushChange{}, err
	}

	if _, err := p.CopyHead(ctx, project, item, ask.Branch, ask.Head); err != nil {
		return model.PushChange{}, fmt.Errorf("compare %s with the branch %s for item %s: %w", ask.Head, ask.Branch, item, err)
	}

	var change model.PushChange

	err = p.Clones.InPush(ctx, project, remote, func(clone string, repo Push) error {
		change, err = p.compared(ctx, repo, remote, p.Lane(clone, item), ask)

		return err
	})

	return change, err
}

// compared returns the change of the push of ask over the branches that remote holds now. A lease of zeros names a branch that is not there, as git reads it.
func (p Pusher) compared(ctx context.Context, repo Push, remote, lane string, ask model.PushAsk) (change model.PushChange, err error) {
	tips, err := seenTips(ctx, repo, remote)
	if err != nil {
		return change, err
	}

	change.Old = tipOf(tips, ask.Branch)
	if strings.Trim(ask.Expect, "0") != "" {
		change.Old = ask.Expect
	}

	if change.Made, err = p.made(ctx, repo, lane, ask.Head); err != nil || change.Old == "" {
		return change, err
	}

	change.Lost, err = lost(ctx, repo, change.Old, tips, ask)

	return change, err
}

// seenTips fetches the branches of the remote into seenRefs and returns the tip of each by the name of the branch.
func seenTips(ctx context.Context, repo Push, remote string) (map[string]string, error) {
	if _, err := repo.Run(ctx, "fetch", "-q", "--prune", "--no-tags", "--no-write-fetch-head", "--", remote, "+"+headRefPrefix+"*:"+seenRefs+"*"); err != nil {
		return nil, err
	}

	out, err := repo.Run(proc.WithReadOnly(ctx), "for-each-ref", "--format=%(objectname) %(refname)", seenRefs)
	tips := map[string]string{}

	for line := range strings.Lines(out) {
		sha, ref, _ := strings.Cut(strings.TrimSpace(line), " ")
		tips[strings.TrimPrefix(ref, seenRefs)] = sha
	}

	return tips, err
}

// tipOf returns the tip of branch in tips, or "" when the remote has no such branch. A remote on a case-insensitive disk holds two names that differ only by case as one branch, so such a name is the branch when no name is equal.
func tipOf(tips map[string]string, branch string) string {
	if tip, found := tips[branch]; found {
		return tip
	}

	for name, tip := range tips {
		if strings.EqualFold(name, branch) {
			return tip
		}
	}

	return ""
}

// lost lists the commits of old, the newest first, that neither the head of ask nor a base branch of ask holds. The branch that the push writes is no base here.
func lost(ctx context.Context, repo Push, old string, tips map[string]string, ask model.PushAsk) ([]string, error) {
	args := []string{"rev-list", "--end-of-options", old, "^" + ask.Head}

	for _, base := range ask.Bases {
		if tip := tipOf(tips, base); tip != "" && !strings.EqualFold(base, ask.Branch) {
			args = append(args, "^"+tip)
		}
	}

	out, err := repo.Run(proc.WithReadOnly(ctx), args...)
	if err != nil {
		return nil, fmt.Errorf("list the commits that the branch %s loses: %w", ask.Branch, err)
	}

	return strings.Fields(out), nil
}

// made lists the commits of head, the newest first, that no branch of the remote holds and whose author and committer are one of Signers. A commit that the lane fetched from a pull request, and a commit of another person that the lane wrote again, keep their author, so they are not in the list.
func (p Pusher) made(ctx context.Context, repo Push, lane, head string) ([]string, error) {
	signers, err := p.signed(ctx, repo, lane)
	if err != nil {
		return nil, err
	}

	out, err := repo.Run(proc.WithReadOnly(ctx), "log", authorship, "--not", "--glob="+seenRefs+"*", "--not", "--end-of-options", head)

	var made []string

	for line := range strings.Lines(out) {
		id, by, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "\x00")
		if slices.Contains(signers, by) {
			made = append(made, id)
		}
	}

	return made, err
}

// signed returns the authorship of a commit for each of the Signers of the lane. An identity with no name or no email signs no commit.
func (p Pusher) signed(ctx context.Context, repo Push, lane string) ([]string, error) {
	var signed []string

	for _, one := range p.Signers(ctx, lane) {
		if one.Err != nil {
			return nil, one.Err
		}

		if one.Name == "" || one.Email == "" {
			continue
		}

		by, err := asWritten(ctx, repo, one)
		if err != nil {
			return nil, err
		}

		signed = append(signed, by+"\x00"+by)
	}

	return signed, nil
}

// asWritten returns the name and the email of the identity as git writes them in a commit: git trims some characters of both.
func asWritten(ctx context.Context, repo Push, one agent.GitIdentity) (string, error) {
	out, err := repo.Run(proc.WithReadOnly(ctx), "-c", "user.name="+one.Name, "-c", "user.email="+one.Email, "var", "GIT_COMMITTER_IDENT")
	name, rest, _ := strings.Cut(out, " <")
	email, _, _ := strings.Cut(rest, ">")

	return name + "\x00" + email, err
}
