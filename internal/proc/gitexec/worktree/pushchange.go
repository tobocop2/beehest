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

// authorship prints a commit, the name and the email of its committer, and then the name, the email and the time of its author, each after a NUL.
const authorship = "--format=%H%x00%cn%x00%ce%x00%an%x00%ae%x00%at"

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

	if change.Made, err = p.made(ctx, repo, lane, ask.Head); err != nil || change.Old == "" || tipOf(tips, ask.Branch) == ask.Head {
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
// A lease on a commit that the push repository does not hold is the whole list: git gives the verdict on such a push.
func lost(ctx context.Context, repo Push, old string, tips map[string]string, ask model.PushAsk) ([]string, error) {
	if !holds(ctx, repo, old) {
		return []string{old}, nil
	}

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

// holds reports whether the push repository has the commit.
func holds(ctx context.Context, repo Push, commit string) bool {
	_, err := repo.Run(proc.WithReadOnly(ctx), gitRevParse, "--verify", "-q", "--end-of-options", commit+"^{commit}")

	return err == nil
}

// made lists the commits of head, the newest first, that no branch of the remote holds and that a run made in the lane. The identity of the engine is that of no person.
// A person can sign as the lane does, so a commit with the identity of the lane also needs an author and an author time that the lane wrote: a rebase keeps both.
func (p Pusher) made(ctx context.Context, repo Push, lane, head string) ([]string, error) {
	own, err := p.ownCommits(ctx, repo, lane)
	if err != nil {
		return nil, err
	}

	out, err := repo.Run(proc.WithReadOnly(ctx), "log", authorship, "--not", "--glob="+seenRefs+"*", "--not", "--end-of-options", head)

	var made []string

	for line := range strings.Lines(out) {
		id, by, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "\x00")
		if own(by) {
			made = append(made, id)
		}
	}

	return made, err
}

// ownCommits returns the test of made on the committer, the author and the author time of a commit.
func (p Pusher) ownCommits(ctx context.Context, repo Push, lane string) (func(by string) bool, error) {
	engine, err := asWritten(ctx, repo, p.Engine)
	if err != nil {
		return nil, err
	}

	signer, err := p.signer(ctx, repo, lane)
	if err != nil {
		return nil, err
	}

	written, err := p.Written(ctx, lane)

	return func(by string) bool {
		authored, signed := strings.CutPrefix(by, signer+"\x00")

		return strings.HasPrefix(by, engine+"\x00"+engine+"\x00") || signed && strings.HasPrefix(authored, signer+"\x00") && slices.Contains(written, authored)
	}, err
}

// signer returns the identity of the lane as its commits hold it, or "" for one with no name or no email, which signs no commit.
func (p Pusher) signer(ctx context.Context, repo Push, lane string) (string, error) {
	one := p.Signer(ctx, lane)
	if one.Err != nil || one.Name == "" || one.Email == "" {
		return "", one.Err
	}

	return asWritten(ctx, repo, one)
}

// asWritten returns the name and the email of the identity as git writes them in a commit: git trims some characters of both.
func asWritten(ctx context.Context, repo Push, one agent.GitIdentity) (string, error) {
	out, err := repo.Run(proc.WithReadOnly(ctx), "-c", "user.name="+one.Name, "-c", "user.email="+one.Email, "var", "GIT_COMMITTER_IDENT")
	name, rest, _ := strings.Cut(out, " <")
	email, _, _ := strings.Cut(rest, ">")

	return name + "\x00" + email, err
}
