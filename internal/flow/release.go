package flow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// releaseTimeout bounds every git call of one release when the clock sets none.
const releaseTimeout = 30 * time.Second

// treeStepName names the workflow step that removes the worktree of an item.
const treeStepName = "worktree"

// treeMakeStepName names the workflow step that makes the worktree of a round item.
const treeMakeStepName = "make worktree"

// remoteName is the remote that holds the branch of an item.
const remoteName = "origin"

// trees finds the worktree of an item. WithTree runs fn with the worktree while it holds the lock of the clone, so no other worktree command on the
// clone runs meanwhile. An empty path means the item has none. Heads runs inside fn and returns the git ls-remote --heads lines of the remote of the
// project, read from the address that the engine holds and with no setting of the clone config.
type trees interface {
	WithTree(ctx context.Context, project, item string, fn func(dir string)) error
	Heads(ctx context.Context, project string) (string, error)
	// RemoteHeads is Heads for a caller that does not hold the lock of the clone.
	RemoteHeads(ctx context.Context, project string) (string, error)
	// Git returns the runner of the engine for git in a folder that the trees hold: a clone or a worktree.
	Git(dir string) proc.Runner
}

// treeMaker finds the worktree of an item and makes it when it is missing. Ensure returns the folder, and an empty folder is not a success.
// A round item with a start is made again at that commit; with an empty start it is made at the tip of its base.
// Any other item is cut at base, or at the base branch of the project when base is empty.
type treeMaker interface {
	trees
	Ensure(ctx context.Context, project, item, start, base string) (string, error)
	// Refresh brings the base that a kept worktree of the item reads up to the remote. It changes nothing else, and an item with no worktree needs none.
	Refresh(ctx context.Context, project, item, base string) error
	// Committed returns the paths that the item changed between the commits start and head. A path that came unchanged with one of the bases is none of them, and a path whose change in a base
	// the item dropped is one. Nothing that an agent can write decides the answer, and a move that cannot be compared is an error.
	Committed(ctx context.Context, project, item string, bases []string, start, head string) ([]string, error)
	// Holds reports whether the next run of the item starts with the commit tip.
	Holds(ctx context.Context, project, item, base, tip string) (bool, error)
	// Identity returns the user.name and the user.email that the git of the engine reads in the folder.
	Identity(ctx context.Context, dir string) agent.GitIdentity
	// IdentityFile returns the config file of the clone of the folder, whose name and email go before the global ones, or "" when the engine has no record of the folder.
	IdentityFile(dir string) string
}

// placer puts the worktree of an item at the commit head before a fork runs. A round item gets a detached worktree. Any other item gets branch, cut at head,
// and its own branch stays as it is. A clone that does not hold head, and a tracker worktree with changes, are refused. A round worktree that holds work
// moves to the kept folder of the state folder, and a clean worktree takes its place.
type placer interface {
	Place(ctx context.Context, project, item, head, branch string) error
}

// errRunsUnread is returned when a give-back cannot read which run uses the worktree. It keeps the worktree and the claim, and the cancel mark stays for the next give-back.
var errRunsUnread = errors.New("cannot read which run uses the worktree")

// treeUser returns why another run uses the worktree of an item, or an empty text when none does. removeTree asks it after the git checks and before the removal,
// under the lock of the clone. A run that starts or resumes is open in the store before it takes that lock to find or make its worktree, so the answer holds until
// the removal ends. A fork places its worktree before its run is in the store, so the answer does not cover a fork.
type treeUser func() (string, error)

// noOtherRun is the treeUser of a run that releases its own item: it holds the claim, so no other run uses the worktree.
func noOtherRun() (string, error) { return "", nil }

// read is one git call that only reads, with the words that name it in a reason to keep the tree.
type read struct {
	doing string
	args  []string
}

// removeTree removes the worktree of an item and returns the reason it kept the tree instead.
// It keeps the tree on any doubt: a git error, a timeout, a dirty tree, or a HEAD that no remote branch tip shows.
// One timeout covers every git call.
func (e *Engine) removeTree(ctx context.Context, project, item string) (string, error) {
	return ReleaseDeps{Trees: e.deps.Trees, Clock: e.deps.Clock, Repository: e.deps.Repository}.removeTree(ctx, project, item, noOtherRun)
}

// ReleaseDeps holds what gives an item back outside its workflow: the worktree and the claim.
// The engine uses it for a canceled run, and the client for a run that no engine executes.
type ReleaseDeps struct {
	Lifecycle lifecycle
	// Beats reads the claim lease of a run, so a move to this build refuses a run whose holder is alive. A nil value reads none.
	Beats beats
	Trees trees
	// Place cuts the worktree of an item at the head of a fork. A nil value cuts none, as in a build with no repository.
	Place placer
	Clock clock
	// Repository says whether a project has a git repository, as Deps.Repository does. A nil value means every project has one.
	// beehest keeps the plain item folder of a project with no repository: it has no remote branch to show that its work is safe.
	Repository func(project string) bool
	// BaseBranch gives the base branch of a project. A fork of a run that pushed to it is warned that it replaces no commit there. A nil value means that none is known.
	BaseBranch func(project string) string
	// GitFolders reads the git folder of an item that a start of the client keeps in the run. A nil value reads none.
	GitFolders gitFolders
	// Merge turns off the queued merges of a run that is canceled while no engine runs it. A nil value turns none off.
	Merge merger
}

// baseOf is the base branch of project, or "" when BaseBranch is not set.
func (d ReleaseDeps) baseOf(project string) string {
	if d.BaseBranch == nil {
		return ""
	}

	return d.BaseBranch(project)
}

func (d ReleaseDeps) removeTree(ctx context.Context, project, item string, user treeUser) (string, error) {
	if d.Repository != nil && !d.Repository(project) {
		return "the project has no repository, so its folder holds work that no remote shows", nil
	}

	kept, unread := "item has no worktree", error(nil)

	if err := d.Trees.WithTree(ctx, project, item, func(dir string) {
		if dir == "" {
			return
		}

		bounded, cancel := d.limit(ctx)
		defer cancel()

		kept, unread = tryRemove(bounded, d.Trees, dir, func(ctx context.Context) (string, error) { return d.Trees.Heads(ctx, project) }, user)
	}); err != nil {
		return "", fmt.Errorf("find the worktree of item %s: %w", item, err)
	}

	return kept, unread
}

// limit bounds one release call: the git calls of a worktree, or the call to the tracker that gives the claim back.
func (d ReleaseDeps) limit(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, cmp.Or(d.Clock.Release, releaseTimeout))
}

// hasNewerRun reports whether a command for the item is about another run than id. An item with no run left has none.
func hasNewerRun(view storeView, item, id string) (bool, error) {
	last, err := meantRun(view, item)
	if errors.Is(err, errNoRun) {
		return false, nil
	}

	return last.Status.ID != id, err
}

// userOf reads which run uses the worktree of the item of a canceled attempt. The worktree is the folder of the item, so it belongs to a newer run of the item,
// and to the run itself once beehest resume opened it again: a resumed run keeps its run id. The mark of another claim has a give-back of its own.
// An attempt whose workflow function still runs gives back its own item, so its open run is no other user.
func userOf(view storeView, a *attempt, owner string) (string, error) {
	newer, err := hasNewerRun(view, a.in.Item, a.id)
	own, ownErr := view.List(dbos.WithFilterWorkflowIDs(a.id))

	if err := errors.Join(err, ownErr); err != nil {
		return "", fmt.Errorf("%w: %w", errRunsUnread, err)
	}

	switch {
	case newer:
		return "a newer run of the item uses the worktree", nil
	case len(own) == 0 || a.running():
		return "", nil
	case own[0].Status != dbos.WorkflowStatusCancelled:
		return "the run was resumed after its cancel and uses the worktree", nil
	case markedForOther(own[0], owner):
		return "the run holds the cancel mark of another claim, and the give-back of that mark removes the worktree", nil
	}

	return "", nil
}

// giveBack ends an item with no workflow step: first the worktree, then the claim.
// A worktree that stays is not a failure; the log says why. When user names another run, the give-back keeps the worktree and releases the claim only.
func (d ReleaseDeps) giveBack(ctx context.Context, logger *slog.Logger, project, item, owner string, user treeUser) error {
	treeErr := d.giveTree(ctx, logger, project, item, user)
	if errors.Is(treeErr, errRunsUnread) {
		return treeErr
	}

	bounded, cancel := d.limit(ctx)
	defer cancel()

	if err := d.Lifecycle.Release(bounded, project, item, owner); err != nil {
		return errors.Join(treeErr, fmt.Errorf("%s of item %s: %w", model.StepRelease, item, err))
	}

	return treeErr
}

// giveTree removes the worktree of the item, unless user names another run. A worktree that stays is logged with the reason.
func (d ReleaseDeps) giveTree(ctx context.Context, logger *slog.Logger, project, item string, user treeUser) error {
	kept, err := d.removeTree(ctx, project, item, user)
	if kept != "" {
		logger.InfoContext(ctx, "kept the worktree", "item", item, "reason", kept)
	}

	if err != nil {
		return fmt.Errorf("%s of item %s: %w", treeStepName, item, err)
	}

	return nil
}

// tryRemove removes the worktree from the clone that owns it, or returns the reason it stays. heads reads the branches of the remote.
// It asks for the user last: a person can resume the run during the git checks.
func tryRemove(ctx context.Context, found trees, dir string, heads func(context.Context) (string, error), user treeUser) (string, error) {
	common, reason := keepReason(ctx, found.Git(dir), heads)
	if reason != "" {
		return reason, nil
	}

	if used, err := user(); used != "" || err != nil {
		return used, err
	}

	removal, cancel := withoutCancel(ctx)
	defer cancel()

	if _, err := git(removal, found.Git(filepath.Dir(common)), "worktree", "remove", dir); err != nil {
		return explain(removal, "remove the worktree", err), nil
	}

	return "", nil
}

// withoutCancel returns a context that ignores the cancel of ctx and ends at the deadline of ctx. ctx must carry a deadline.
func withoutCancel(ctx context.Context) (context.Context, context.CancelFunc) {
	deadline, _ := ctx.Deadline()

	return context.WithDeadline(context.WithoutCancel(ctx), deadline)
}

// keepReason returns why the tree must stay. When the tree is clean and its HEAD is the tip of a remote branch,
// it returns the repository that owns the tree and an empty reason.
// The remote is read, not the local tracking refs: a tracking ref can show a push that the remote lost.
func keepReason(ctx context.Context, tree proc.Runner, heads func(context.Context) (string, error)) (common, reason string) {
	head, common, reason := cleanHead(ctx, tree)
	if reason != "" {
		return "", reason
	}

	listing, err := heads(ctx)
	if err != nil {
		return "", explain(ctx, "read the branches of the remote", err)
	}

	if !isTip(listing, head) {
		return "", "HEAD is not the tip of a branch on the remote"
	}

	return common, ""
}

// revParse is the git command that reads the id of a commit, a tree or a folder of the repository.
const revParse = "rev-parse"

// cleanHead returns the commit at HEAD and the repository that owns a tree with no changes that are not committed. A dirty tree is a reason to keep it.
func cleanHead(ctx context.Context, tree proc.Runner) (head, common, reason string) {
	local, reason := readAll(ctx, tree,
		read{"read the state of the worktree", []string{"status", "--porcelain"}},
		read{"read HEAD", []string{revParse, "HEAD"}},
		read{"read the repository of the worktree", []string{revParse, "--path-format=absolute", "--git-common-dir"}})
	if reason != "" {
		return "", "", reason
	}

	if strings.TrimSpace(local[0]) != "" {
		return "", "", "the worktree has changes that are not committed"
	}

	return strings.TrimSpace(local[1]), strings.TrimSpace(local[2]), ""
}

// isTip reports whether a line of git ls-remote lists sha.
func isTip(listing, sha string) bool {
	for line := range strings.SplitSeq(listing, "\n") {
		if tip, _, _ := strings.Cut(line, "\t"); tip == sha {
			return true
		}
	}

	return false
}

// readAll runs the reads in order and returns their outputs. The first failure ends it with the reason to keep the tree.
func readAll(ctx context.Context, tree proc.Runner, reads ...read) ([]string, string) {
	outputs := make([]string, 0, len(reads))

	for _, r := range reads {
		out, err := gitRead(ctx, tree, r.args...)
		if err != nil {
			return nil, explain(ctx, r.doing, err)
		}

		outputs = append(outputs, out)
	}

	return outputs, ""
}

// explain turns a failed git call into the reason to keep the tree. A timeout is named as one.
func explain(ctx context.Context, doing string, err error) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Sprintf("git did not %s in time", doing)
	}

	return fmt.Sprintf("git could not %s: %v", doing, err)
}

// gitExit is a git call that exited with a code other than 0.
type gitExit struct {
	code   int
	stderr string
}

func (e *gitExit) Error() string {
	return fmt.Sprintf("exit status %d: %s", e.code, e.stderr)
}

// git runs one git command with the runner of the engine for a tree and returns its output.
func git(ctx context.Context, tree proc.Runner, args ...string) (string, error) {
	result := tree.Run(ctx, args)
	if result.ExitCode != 0 {
		return "", &gitExit{code: result.ExitCode, stderr: strings.TrimSpace(result.Stderr)}
	}

	return result.Stdout, nil
}

// gitRead is git for a call that only reads the repository, so the runner can make it once more when the output of git stays open.
func gitRead(ctx context.Context, tree proc.Runner, args ...string) (string, error) {
	return git(proc.WithReadOnly(ctx), tree, args...)
}
