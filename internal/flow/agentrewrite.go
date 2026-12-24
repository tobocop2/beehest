package flow

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tobocop2/beehest/internal/agent"
)

// writtenRef is the per-worktree ref at the last head that the engine wrote. Git deletes it with the worktree.
const writtenRef = "refs/worktree/beehest/written"

// commitObjectFile is the file in the folder of the output file that holds the commit object that the engine writes.
const commitObjectFile = "commit-object"

// emptySubject is the subject of a commit whose message has an empty first line. It takes the name of the step.
const emptySubject = "chore: commit of step %s"

// The git commands that the rewrite uses more than once.
const (
	updateRef  = "update-ref"
	forEachRef = "for-each-ref"
)

// signer returns the name and the email that the engine commits with, as git writes them in a commit: those that the run recorded, or those of the clone
// now for a record that holds none, and those of the engine when one of the two is empty.
func (a agentArgs) signer(ctx context.Context) (agent.GitIdentity, error) {
	identity := a.identity
	if identity == nil {
		read := a.readIdentity(ctx)
		identity = &read
	}

	if identity.Name == "" || identity.Email == "" {
		return agent.GitIdentity{Name: EngineName, Email: EngineEmail}, nil
	}

	return a.asGitWrites(ctx, *identity)
}

// asGitWrites returns the identity as git writes it in a commit: git trims some characters of a name, and a name of those characters only is empty.
func (a agentArgs) asGitWrites(ctx context.Context, identity agent.GitIdentity) (agent.GitIdentity, error) {
	out, err := gitRead(ctx, a.git, "-c", "user.name="+identity.Name, "-c", "user.email="+identity.Email, "var", "GIT_COMMITTER_IDENT")
	if err != nil {
		return agent.GitIdentity{}, fmt.Errorf("read the name and the email of the clone: %w. Set `git config user.name` and `git config user.email` in the clone", err)
	}

	name, rest, _ := strings.Cut(out, " <")
	email, _, _ := strings.Cut(rest, ">")

	return agent.GitIdentity{Name: name, Email: email}, nil
}

// writeCommits writes each commit of HEAD that is above the last head of the engine and on no remote again, moves HEAD to the new commits and returns the new head.
// The same commits give the same ids, so a run of it after a stop makes nothing new.
func (a agentArgs) writeCommits(ctx context.Context, head string) (string, error) {
	floored, err := a.hasFloor(ctx)
	if err != nil {
		return "", err
	}

	if floored {
		if head, err = a.rewriteAbove(ctx, head); err != nil {
			return "", err
		}
	}

	return head, a.markWritten(ctx, head)
}

// markWritten records head as the last head that the engine wrote.
func (a agentArgs) markWritten(ctx context.Context, head string) error {
	if _, err := git(ctx, a.git, updateRef, writtenRef, head); err != nil {
		return fmt.Errorf("record the last commit that the engine wrote: %w", err)
	}

	return nil
}

// hasFloor is true when the folder holds the mark of the engine or a ref of a remote. Without one, no commit can be told from the history of the project.
func (a agentArgs) hasFloor(ctx context.Context) (bool, error) {
	out, err := gitRead(ctx, a.git, forEachRef, "--count=1", "--format=%(refname)", "refs/remotes", writtenRef)
	if err != nil {
		return false, fmt.Errorf("list the refs of the item folder: %w", err)
	}

	return strings.TrimSpace(out) != "", nil
}

// rewriteAbove writes the new commits of head, parents first, and moves HEAD to the last one.
func (a agentArgs) rewriteAbove(ctx context.Context, head string) (string, error) {
	commits, err := a.newCommits(ctx, head)
	if err != nil {
		return "", err
	}

	written, err := a.rewriteEach(ctx, commits)
	if err != nil {
		return "", err
	}

	tip := cmp.Or(written[head], head)
	if tip == head {
		return head, nil
	}

	return tip, a.moveHead(ctx, head, tip)
}

// newCommits lists the commits of head that are above the last head of the engine, on no remote and not on the base, parents first.
func (a agentArgs) newCommits(ctx context.Context, head string) ([]string, error) {
	args := []string{"rev-list", "--topo-order", "--reverse", "--ignore-missing", head, "--not", "--remotes", writtenRef}
	if a.base != "" {
		args = append(args, a.base)
	}

	out, err := gitRead(ctx, a.git, args...)
	if err != nil {
		return nil, fmt.Errorf("list the new commits of the item folder: %w", err)
	}

	return strings.Fields(out), nil
}

// moveHead moves HEAD from the head of the agent to the commit that the engine wrote.
func (a agentArgs) moveHead(ctx context.Context, from, to string) error {
	if _, err := git(ctx, a.git, updateRef, "-m", "beehest: write the commits of the agent again", "HEAD", to, from); err != nil {
		return fmt.Errorf("move HEAD of the item folder to the commits that the engine wrote: %w", err)
	}

	return nil
}

// rewriteEach writes each commit of the list, which holds parents first, and maps each old id to its new id.
func (a agentArgs) rewriteEach(ctx context.Context, commits []string) (map[string]string, error) {
	written := map[string]string{}
	if len(commits) == 0 {
		return written, nil
	}

	by, err := a.signer(ctx)
	if err != nil {
		return nil, err
	}

	for _, commit := range commits {
		if written[commit], err = a.rewrite(ctx, commit, written, by); err != nil {
			return nil, fmt.Errorf("write the commit %s again: %w", commit, err)
		}
	}

	return written, nil
}

// rewrite stores the engine form of one commit and returns its id.
func (a agentArgs) rewrite(ctx context.Context, commit string, written map[string]string, by agent.GitIdentity) (string, error) {
	raw, err := gitRead(ctx, a.git, "cat-file", "commit", commit)
	if err != nil {
		return "", err
	}

	if err = os.MkdirAll(filepath.Dir(a.file), outputsMode); err != nil {
		return "", fmt.Errorf("make the folder of the output file: %w", err)
	}

	file := filepath.Join(filepath.Dir(a.file), commitObjectFile)
	if err = os.WriteFile(file, []byte(engineObject(raw, written, by, fmt.Sprintf(emptySubject, a.step))), dataMode); err != nil {
		return "", fmt.Errorf("write the commit object: %w", err)
	}

	out, err := git(ctx, a.git, "hash-object", "-t", "commit", "-w", "--no-filters", file)

	return strings.TrimSpace(out), err
}

// engineObject is the commit object that the engine writes for the object raw: its tree, its parents as written maps them, its author, its encoding and its
// commit time, with by as the committer and the first line of its message only. An empty first line gives subject.
func engineObject(raw string, written map[string]string, by agent.GitIdentity, subject string) string {
	headers, message, _ := strings.Cut(raw, "\n\n")

	var object strings.Builder

	for _, line := range strings.Split(headers, "\n") {
		switch key, value, _ := strings.Cut(line, " "); key {
		case "tree", "author", "encoding":
			object.WriteString(line + "\n")
		case parentKeyword:
			object.WriteString(parentKeyword + " " + cmp.Or(written[value], value) + "\n")
		case "committer":
			object.WriteString("committer " + by.Name + " <" + by.Email + ">" + value[strings.LastIndex(value, ">")+1:] + "\n")
		}
	}

	return object.String() + "\n" + firstLine(message, subject) + "\n"
}

// firstLine is the first line of message, or other when that line holds no text.
func firstLine(message, other string) string {
	if at := strings.IndexAny(message, "\r\n"); at >= 0 {
		message = message[:at]
	}

	if strings.TrimSpace(message) == "" {
		return other
	}

	return message
}
