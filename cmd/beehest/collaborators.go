package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/claim"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/lease"
	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/preflight"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
	"github.com/tobocop2/beehest/internal/review"
)

var errNoHost = program.ErrNoHost

// worktrees finds the worktree of an item under root, in the folder <root>/<project>/<item>. The folder must be a worktree that git lists.
// git returns the runner of git for a folder. The lanes of the value add a missing worktree from the clone of the project in <repos>/<project> (see lanesOf).
// forge builds the forge of a project, which names the URL of the clone.
type worktrees struct {
	root     string
	repos    string
	projects map[string]config.Project
	// guard confines the git calls in the clones and the worktrees.
	guard gitexec.Guard
	// git runs git in the clone and its worktrees, with the file transport only. remote replaces the runner of the owner for the calls that reach the
	// remote of a project with no credentials; nil runs the real one (see reach).
	git    func(dir string) proc.Runner
	remote func(dir string) proc.Runner
	// pushCheck checks the config of the push repository before each call that reaches a remote; nil means the allow list.
	pushCheck func(ctx context.Context, dir string) error
	forge     func(model.Project) (forge.Forge, error)
	// roles gives a call that reaches the remote of a project the writer role of that project. A project with no credentials reaches it as the owner. A
	// project with credentials and no loaded role is refused. newWorktrees is the only constructor, so every value holds the roles of its caller.
	roles *writers
	// disk is the disk floor that a new worktree or plain folder meets before it is made.
	disk localDisk
}

// clonesOf returns the clones of w. Its lock is the clone lock of w, and its push repository is the push repository of w.
func clonesOf(w worktrees) worktree.Clones {
	return worktree.Clones{
		Repos:     w.repos,
		Local:     w.git,
		Reach:     reachOf(w),
		Project:   w.project,
		Forge:     w.forge,
		Hold:      worktree.CloneLock{Repos: w.repos}.Hold,
		PushCheck: w.pushCheck,
	}
}

// project returns the config of the named project.
func (w worktrees) project(name string) (config.Project, error) {
	found, ok := w.projects[name]
	if !ok {
		return config.Project{}, fmt.Errorf("%w: %q", errUnknownProject, name)
	}

	return found, nil
}

// reachOf returns the runner of w for the calls that reach the remote of a project.
func reachOf(w worktrees) func(project, dir, remote string) proc.Runner {
	return func(project, dir, remote string) proc.Runner {
		return w.roles.git(w.projects, project, dir, remote, w.remote, []string{worktree.NoPromptEnv})
	}
}

// finderOf returns the finder of the worktrees of w. Its lock is the clone lock of w. A project that has no repository is plain: its item folder is a plain
// folder that beehest makes, and git never reads it. A project that the config does not hold is not plain (see repositoryOf).
func finderOf(w worktrees) worktree.Finder {
	return worktree.Finder{
		Root:  w.root,
		Git:   w.git,
		Hold:  worktree.CloneLock{Repos: w.repos}.Hold,
		Plain: func(project string) bool { return !repositoryOf(w.projects)(project) },
	}
}

// lanesOf returns the lanes of w. Its clones are the clones of w, and its finder is the finder of w.
func lanesOf(w worktrees) worktree.Lanes {
	return worktree.Lanes{Clones: clonesOf(w), Finder: finderOf(w), Root: w.root, Disk: w.disk.check}
}

// Path returns the worktree of the item, or an empty path when the item has none.
func (w worktrees) Path(ctx context.Context, project, item string) (string, error) {
	return finderOf(w).Path(ctx, project, item)
}

// WithTree runs fn with the worktree of the item, or with an empty path when the item has none.
func (w worktrees) WithTree(ctx context.Context, project, item string, fn func(dir string)) error {
	return finderOf(w).WithTree(ctx, project, item, fn)
}

// Identity returns the user.name and the user.email that the git of the engine reads in the folder dir.
func (w worktrees) Identity(ctx context.Context, dir string) agent.GitIdentity {
	return worktree.GitIdentity(ctx, gitexec.NewRepositories(w.repos, w.guard).Runner(dir, proc.DefaultTimeout))
}

// Written returns the work of the commits that git wrote in the worktree of the item, or nothing when the item has none. The caller holds the lock of the clone.
func (w worktrees) Written(ctx context.Context, project, item string) ([]worktree.Work, error) {
	dir, err := finderOf(w).Lookup(ctx, project, item)
	if err != nil || dir == "" {
		return nil, err
	}

	return worktree.WrittenIn(ctx, gitexec.NewRepositories(w.repos, w.guard).Runner(dir, proc.DefaultTimeout))
}

// IdentityFile returns the config file of the clone of the folder dir, from the records of the engine, or "" when they name none.
func (w worktrees) IdentityFile(dir string) string {
	return gitexec.NewRepositories(w.repos, w.guard).Runner(dir, proc.DefaultTimeout).ConfigFile()
}

// GitFolder returns the git folder outside the folder of the item (see gitexec.GitFolder).
func (w worktrees) GitFolder(project, item string) string {
	return gitexec.GitFolder(w.plainFolder(project, item))
}

// KeepGitFolder gives the git folder that a run holds to the git calls in the folder of the item.
func (w worktrees) KeepGitFolder(project, item, folder string) {
	w.guard.KeepGitFolder(w.plainFolder(project, item), folder)
}

// plainFolder is the folder of an item of a project with no repository.
func (w worktrees) plainFolder(project, item string) string {
	return filepath.Join(w.root, model.SafeName(project), model.SafeName(item))
}

// treeFinder is what the agents need of the worktrees.
type treeFinder interface {
	Path(ctx context.Context, project, item string) (string, error)
}

// trackerItems reads the fields of an item from the tracker of its project.
type trackerItems struct {
	projects map[string]config.Project
	tracker  trackerBuilder
}

// Fields returns the fields that the tracker declares for the item.
func (t trackerItems) Fields(ctx context.Context, project, item string) (map[string]string, error) {
	found, ok := t.projects[project]
	if !ok {
		return nil, fmt.Errorf("%w: %q", errUnknownProject, project)
	}

	tracker, err := t.tracker(ctx, found.Project)
	if err != nil {
		return nil, err
	}

	fields, err := tracker.Item(ctx, item)

	return fields, closeAfter(err, tracker)
}

// closeAfter closes what holds a file, and returns err joined with the error of the close. What holds no file is left as it is.
func closeAfter(err error, opened any) error {
	closer, ok := opened.(io.Closer)
	if !ok {
		return err
	}

	if closeErr := closer.Close(); closeErr != nil {
		return errors.Join(err, closeErr)
	}

	return err
}

var errManyPull = errors.New("the item has more than one pull request")

// namedListLimit is the limit of the search for pull requests that name an item. A list at the limit is refused, so it must be larger than the open pull requests that can match.
const namedListLimit = 50

// pulls reads and changes the pull request of an item. The pull request is the one on the branch that is named for the item.
// trees finds the clone that a push copies the head from, and the Pusher runs the push (see pushing).
type pulls struct {
	projects map[string]config.Project
	forge    func(model.Project) (forge.Forge, error)
	// ci gives the CI files that the adapter of a forge guards, for the merge request. Nil gives none.
	ci func(model.ForgeName) ciPolicy
	// issues is the GitHub access of the tracker of a project, for the read of who wrote an issue. It needs no forge key.
	issues func(model.Project) (forge.Forge, error)
	// tracker builds the tracker of a project, for the read of who created an item of a tracker other than GitHub. Nil reads none.
	tracker trackerBuilder
	// claims maps an item id to its tracker, for the issue number of an item. The zero table claims no id.
	claims  config.ClaimTable
	runners []string
	trees   worktrees
	// writers gives the push of a project the writer role of that project. A project with none pushes with the login of the owner.
	writers *writers
	worktree.Pusher
}

// opened is the forge of one project. It passes the optional reads of the merge (trees and failed logs) to the forge when the forge has them:
// an embedded interface hides every method that it does not list, so the merge would not see them without these methods.
type opened struct{ forge.Forge }

// sideOf returns the forge as the interface T that a step calls, or the error of forge.Need when the forge lacks one of the abilities or its probe denies one.
// T can need a call that no ability names. A forge that has the abilities and lacks such a call is an error that names the first ability. Give at least one ability.
// The side is valid only when the error is nil.
func sideOf[T any](ctx context.Context, f forge.Forge, needs ...forge.Ability) (T, error) { //nolint:ireturn // the optional sides of the forge are interfaces
	side, held := f.(T)

	if err := forge.Need(ctx, f, needs...); err != nil {
		return side, err
	}

	if !held {
		return side, forge.NoCapability(needs[0], "the forge lacks a call that this step makes")
	}

	return side, nil
}

// IssueAssignees reads who holds an issue, when the forge can. A forge that cannot is an error, so preflight never reads it as an issue nobody holds.
func (o opened) IssueAssignees(ctx context.Context, repo string, number int) ([]string, error) {
	reads, err := sideOf[forge.AssigneeReads](ctx, o.Forge, forge.AbilityAssignees)
	if err != nil {
		return nil, err
	}

	return reads.IssueAssignees(ctx, repo, number)
}

// ReadyMarks reads who marked a pull request ready for review, when the forge can. A forge that cannot is an error, so the poll never reads it as a pull request that nobody marked.
func (o opened) ReadyMarks(ctx context.Context, pr int) ([]string, error) {
	reads, err := sideOf[forge.ReadyReads](ctx, o.Forge, forge.AbilityReadyMarks)
	if err != nil {
		return nil, err
	}

	return reads.ReadyMarks(ctx, pr)
}

// AutoMergePR queues the merge of a pull request on the forge, when the forge can. A forge that cannot is an error.
func (o opened) AutoMergePR(ctx context.Context, pr int, sha string) error {
	queue, err := sideOf[forge.Queuer](ctx, o.Forge, forge.AbilityQueue)
	if err != nil {
		return err
	}

	return queue.AutoMergePR(ctx, pr, sha)
}

// Protection reads what the forge requires of a branch, when the forge can. A forge that cannot returns an error with the cause forge.ErrNoCapability.
func (o opened) Protection(ctx context.Context, branch string) (model.Protection, error) {
	reads, err := sideOf[forge.Statuses](ctx, o.Forge, forge.AbilityStatuses)
	if err != nil {
		return model.Protection{}, err
	}

	return reads.Protection(ctx, branch)
}

// DisableAutoMergePR turns off the queued merge of a pull request, when the forge can queue one. A forge that cannot is an error.
func (o opened) DisableAutoMergePR(ctx context.Context, pr int) error {
	queue, err := sideOf[forge.Queuer](ctx, o.Forge, forge.AbilityQueue)
	if err != nil {
		return err
	}

	return queue.DisableAutoMergePR(ctx, pr)
}

// CommitTree returns the tree id of a commit, when the forge reads trees.
func (o opened) CommitTree(ctx context.Context, commit string) (string, error) {
	trees, err := sideOf[forge.Trees](ctx, o.Forge, forge.AbilityTrees)
	if err != nil {
		return "", err
	}

	return trees.CommitTree(ctx, commit)
}

// TreeBlobs returns the files of a tree, when the forge reads trees.
func (o opened) TreeBlobs(ctx context.Context, tree string) (map[string]string, error) {
	trees, err := sideOf[forge.Trees](ctx, o.Forge, forge.AbilityTrees)
	if err != nil {
		return nil, err
	}

	return trees.TreeBlobs(ctx, tree)
}

// Compare reads how the forge compares a commit with the base: the status and both counts. It needs a forge that compares commits.
func (o opened) Compare(ctx context.Context, commit, base string) (model.Comparison, error) {
	history, err := sideOf[forge.Ancestry](ctx, o.Forge, forge.AbilityAncestry)
	if err != nil {
		return model.Comparison{}, err
	}

	return history.Compare(ctx, commit, base)
}

// FailedLog returns the log of a failed check, when the forge reads logs.
func (o opened) FailedLog(ctx context.Context, link string) (string, error) {
	logs, err := sideOf[forge.Logs](ctx, o.Forge, forge.AbilityLogs)
	if err != nil {
		return "", err
	}

	return logs.FailedLog(ctx, link)
}

// OpenAlerts reads the open security alerts of a pull request at a commit, when the forge can. A forge that cannot, or whose code scanning is off, is an error.
func (o opened) OpenAlerts(ctx context.Context, pr int, sha string) ([]model.Alert, error) {
	reads, err := sideOf[forge.AlertReads](ctx, o.Forge, forge.AbilityAlerts)
	if err != nil {
		return nil, err
	}

	return reads.OpenAlerts(ctx, pr, sha)
}

// forgeOf builds the forge of the named project.
func (p pulls) forgeOf(name string) (opened, error) {
	found, err := p.projectOf(name)
	if err != nil {
		return opened{}, err
	}

	built, err := p.forge(found.Project)

	return opened{built}, err
}

// projectOf returns the named project. A name that the config lacks is an error, so no request is built for a project that beehest does not know.
func (p pulls) projectOf(name string) (config.Project, error) {
	found, ok := p.projects[name]
	if !ok {
		return config.Project{}, fmt.Errorf("%w: %q", errUnknownProject, name)
	}

	return found, nil
}

// find returns the forge of the project and the number of the pull request of the item.
func (p pulls) find(ctx context.Context, project, item string) (opened, int, error) {
	built, err := p.forgeOf(project)
	if err != nil {
		return opened{}, 0, err
	}

	return p.numberOf(ctx, built, item)
}

// numberOf returns the forge and the number of the pull request of the item on that forge.
func (p pulls) numberOf(ctx context.Context, built opened, item string) (opened, int, error) {
	rows, err := itemPulls(ctx, built, item)
	if err != nil {
		return built, 0, err
	}

	// The open pull request comes first. A merged one is found so that a resumed watch reads it.
	for _, state := range []string{"open", "merged"} {
		number, err := numberIn(rows, item, state)
		if err != nil || number != 0 {
			return built, number, err
		}
	}

	return built, 0, fmt.Errorf("%w: no pull request is on the branch %s", forge.ErrNoPull, item)
}

// itemPulls lists the pull requests of the item in every state, newest first. The ones whose head is in this repository are the pull requests of the item.
// Only when this repository has none in any state, the ones from other repositories count: a contributor works on the item from a fork.
func itemPulls(ctx context.Context, built forge.Forge, item string) ([]model.PullRequest, error) {
	rows, err := branchPulls(ctx, built, item)
	if err != nil {
		return nil, err
	}

	here, err := model.HeadsHere(rows)
	if err != nil || len(here) > 0 {
		return here, err
	}

	return rows, nil
}

// pullsHere lists the pull requests in every state whose head is the branch of the item in this repository.
func pullsHere(ctx context.Context, built forge.Forge, item string) ([]model.PullRequest, error) {
	rows, err := branchPulls(ctx, built, item)
	if err != nil {
		return nil, err
	}

	return model.HeadsHere(rows)
}

// branchPulls lists the pull requests in every state whose head branch has the name of the branch of the item, in any repository. The read has no limit, and each number is there once. A row with no state is an error.
func branchPulls(ctx context.Context, built forge.Forge, item string) ([]model.PullRequest, error) {
	rows, err := built.BranchPulls(ctx, model.ItemBranch(item))
	if err != nil {
		return nil, fmt.Errorf("find the pull request of item %s: %w", item, err)
	}

	for _, row := range rows {
		if row.State == nil {
			return nil, fmt.Errorf("%w: pull request %d", errNoState, row.Number)
		}
	}

	return onceEach(rows), nil
}

// onceEach keeps the first row of each number. A list that goes by page number gives a row twice when a pull request opens during the read.
func onceEach(rows []model.PullRequest) []model.PullRequest {
	seen := map[int]bool{}

	return slices.DeleteFunc(slices.Clone(rows), func(row model.PullRequest) bool {
		again := seen[row.Number]
		seen[row.Number] = true

		return again
	})
}

// inState returns the rows in the state, in the same order.
func inState(rows []model.PullRequest, state string) []model.PullRequest {
	var found []model.PullRequest

	for _, row := range rows {
		if strings.EqualFold(model.Deref(row.State), state) {
			found = append(found, row)
		}
	}

	return found
}

// numberIn returns the number of the one row in the state, or 0 when there is none. More than one is an error.
func numberIn(rows []model.PullRequest, item, state string) (int, error) {
	found := inState(rows, state)
	if len(found) > 1 {
		return 0, fmt.Errorf("%w: item %s has %d %s pull requests", errManyPull, item, len(found), state)
	}

	return firstNumber(found), nil
}

// firstNumber returns the number of the first row, or 0 when there is none.
func firstNumber(rows []model.PullRequest) int {
	if len(rows) == 0 {
		return 0
	}

	return rows[0].Number
}

// Pull reads what the forge shows about the pull request of the item. A read that fails is a reason in the standing.
func (p pulls) Pull(ctx context.Context, project, item string) (review.Standing, error) {
	built, number, err := p.find(ctx, project, item)
	if err != nil {
		return review.Standing{}, err
	}

	return review.Pull(ctx, built, number), nil
}

// ClosingIssues reads the issues that merging the pull request of the item closes, as the forge lists them: the issues of the repository of the pull request as "#N",
// and the issues of other repositories as "owner/repo#N". An item with no pull request gives found false: there is no scope to fix yet.
// A project with no forge is an error that matches forge.ErrNoForge.
func (p pulls) ClosingIssues(ctx context.Context, project, item string) (issues []model.IssueRef, found bool, err error) {
	built, number, err := p.find(ctx, project, item)
	if errors.Is(err, forge.ErrNoPull) {
		return nil, false, nil
	}

	if err != nil {
		return nil, false, err
	}

	issues, err = closingIssues(ctx, built, number)

	return issues, err == nil, err
}

// closingIssues reads the issues that merging the pull request with the number closes: the issues of its repository as "#N" and the issues of other repositories as "owner/repo#N".
func closingIssues(ctx context.Context, built opened, number int) ([]model.IssueRef, error) {
	refs, err := built.ClosingRefs(ctx, number)
	if err != nil {
		return nil, fmt.Errorf("read the issues that pull request %d closes: %w", number, err)
	}

	var issues []model.IssueRef
	for _, number := range refs.Issues {
		issues = append(issues, model.OwnIssue(number))
	}

	return append(issues, refs.Elsewhere...), nil
}

// Comment adds a comment to the pull request pr of the project, or to the pull request of the item when pr is 0, once for each key. A project with no forge is an error, and so is an item with no pull request.
func (p pulls) Comment(ctx context.Context, project, item string, pr int, key, text string) (int, error) {
	if pr > 0 {
		built, err := p.forgeOf(project)
		if err != nil {
			return 0, err
		}

		return pr, forge.PostOnce(ctx, built, pr, key, text)
	}

	built, number, err := p.find(ctx, project, item)
	if err != nil {
		return 0, err
	}

	return number, forge.PostOnce(ctx, built, number, key, text)
}

// Merge merges the pull request of the item at head, through the guards of the merge package and the settings of the merge step.
// The runners of the config count as own identities, next to the logins and addresses of the step. A pattern that is not RE2 is an error.
func (p pulls) Merge(ctx context.Context, project, item, head string, settings flow.MergeSettings) (merge.Result, error) {
	return p.judged(ctx, project, item, head, settings, merge.Run)
}

// HandOver marks the pull request of the item ready at head for the owner to merge, through the guards of the merge package, with the same request as Merge.
func (p pulls) HandOver(ctx context.Context, project, item, head string, settings flow.MergeSettings) (merge.Result, error) {
	return p.judged(ctx, project, item, head, settings, merge.HandOver)
}

// Poll reads the queued merge of the pull request of the item once, with the same request as Merge. Last is true for the final read of the wait.
func (p pulls) Poll(ctx context.Context, project, item, head string, settings flow.MergeSettings, last bool) (merge.Result, error) {
	return p.judged(ctx, project, item, head, settings, func(ctx context.Context, f merge.Forge, req merge.Request) merge.Result {
		return merge.Poll(ctx, f, req, last)
	})
}

// Await reads the checks of the pull request of the item once after it was marked ready, with the same request as Merge.
func (p pulls) Await(ctx context.Context, project, item, head string, settings flow.MergeSettings, stage merge.Stage) (merge.Result, error) {
	return p.judged(ctx, project, item, head, settings, func(ctx context.Context, f merge.Forge, req merge.Request) merge.Result {
		return merge.Await(ctx, f, req, stage)
	})
}

// Disarm turns off the queued merge of the pull request of the item, with the same request as Merge. A merge that may still be armed is an error whose text is the lines of the refusal.
func (p pulls) Disarm(ctx context.Context, project, item, head string, settings flow.MergeSettings) error {
	result, err := p.judged(ctx, project, item, head, settings, merge.Disarm)
	if err != nil {
		return err
	}

	if result.Stop != merge.Done {
		return errors.New(strings.Join(result.Lines, "; "))
	}

	return nil
}

// judged builds the merge request of the item and passes it to judge.
func (p pulls) judged(ctx context.Context, project, item, head string, settings flow.MergeSettings, judge func(context.Context, merge.Forge, merge.Request) merge.Result) (merge.Result, error) {
	found, rules, err := p.prepared(project, settings.ForbidText)
	if err != nil {
		return merge.Result{}, err
	}

	built, number, err := p.target(ctx, project, item, settings.Repo)
	if result, wrong := repoRefusal(err); wrong {
		return result, nil
	}

	if err != nil {
		return merge.Result{}, err
	}

	return judge(ctx, built, p.posted(p.request(found, number, head, settings, rules), found.Project, built.Forge, settings.Statuses)), nil
}

// posted gives the request its poster and the read of the login of the writer role, which may not approve. The merge reads it when the work needs it.
func (p pulls) posted(req merge.Request, project model.Project, built forge.Forge, statuses []model.CommitStatus) merge.Request {
	req.Post = posting(project, built, statuses)
	req.Writer = func(ctx context.Context) (string, error) { return writerLogin(ctx, built) }

	return req
}

// Preflight judges the pull request of the item. A closed pull request counts, so a close is a stop and not a missing pull request.
// An item with no pull request in any state has nothing that can have changed, so it gives Unchanged.
// The result names the pull request that it judged and, with author true, who wrote it, read on the number of the one lookup.
func (p pulls) Preflight(ctx context.Context, project, item string, req preflight.Request, author bool) (preflight.Result, error) {
	built, pull, err := p.authoredPull(ctx, project, item, req.Bases(), author)
	if err != nil {
		return preflight.Result{}, err
	}

	if pull.Number == 0 {
		return preflight.Result{Stop: preflight.Unchanged, Lines: []string{"OK: the item has no pull request yet."}}, nil
	}

	req.PR = pull.Number

	result, err := preflight.Check(ctx, built, req)
	result.Pull = pull

	return result, err
}

// authoredPull finds the pull request of the item once and, with author true, reads who wrote it, on that number. With author false it makes no such read
// and gives the number alone. An item with no pull request in any state gives number 0. A merged pull request counts only when it merged into one of bases, if bases is not empty.
func (p pulls) authoredPull(ctx context.Context, project, item string, bases []string, author bool) (opened, model.Authored, error) {
	built, err := p.forgeOf(project)
	if err != nil {
		return opened{}, model.Authored{}, err
	}

	number, err := anyState(ctx, built, item, bases)
	if err != nil || number == 0 || !author {
		return built, model.Authored{Number: number}, err
	}

	pull, err := built.Association(ctx, number)

	return built, pull, err
}

// ReadPull reads the pull request of the item, found as Preflight finds it. An item with no pull request in any state gives facts with number 0.
// With author true, the facts carry who wrote the pull request, read on the number of the one lookup.
func (p pulls) ReadPull(ctx context.Context, project, item string, author bool) (model.PullFacts, error) {
	built, pull, err := p.authoredPull(ctx, project, item, nil, author)
	if err != nil || pull.Number == 0 {
		return model.PullFacts{}, err
	}

	facts, err := unreadAs(built.PullRead(ctx, pull.Number))
	facts.Association, facts.Writer, facts.Listed = pull.Association, pull.Account, pull.Listed

	return facts, err
}

// unreadAs turns the two refusals that only a call with own logins needs into facts that name what they lack: a null assignee list and a body link that is not an int.
// Every other refusal stays an error.
func unreadAs(facts model.PullFacts, err error) (model.PullFacts, error) {
	var (
		hole *model.IncompletePull
		link *model.LinkError
	)

	switch {
	case errors.As(err, &hole) && slices.Equal(hole.Missing, []string{"assignees"}):
		hole.Facts.Unread = []string{"the read has no assignees"}

		return hole.Facts, nil
	case errors.As(err, &link):
		link.Facts.Unread = []string{link.Error()}

		return link.Facts, nil
	default:
		return facts, err
	}
}

// IssueAssignees reads who holds an issue of the project, on its own repository when repo names one.
func (p pulls) IssueAssignees(ctx context.Context, project, repo string, number int) ([]string, error) {
	built, err := p.forgeOf(project)
	if err != nil {
		return nil, err
	}

	return built.IssueAssignees(ctx, repo, number)
}

// anyState returns the number of the pull request of the item: the open one on its branch, then an open one that names it, then the merged one, then the newest closed one. It is 0 when there is none.
// Bases that are not empty limit the merged one to a pull request into one of them: a merge into another branch does not use up the item.
func anyState(ctx context.Context, built forge.Forge, item string, bases []string) (int, error) {
	rows, err := itemPulls(ctx, built, item)
	if err != nil {
		return 0, err
	}

	number, err := numberIn(rows, item, "open")
	if err != nil || number != 0 {
		return number, err
	}

	// An open pull request that names the item outranks a merged or closed one on its branch: the item is not free.
	number, err = namedBy(ctx, built, item)
	if err != nil || number != 0 {
		return number, err
	}

	return doneOn(rows, item, bases)
}

// doneOn returns the number of the merged pull request among the rows, as mergedOn finds it, or of the newest closed one when none merged. It is 0 when there is none.
func doneOn(rows []model.PullRequest, item string, bases []string) (int, error) {
	number, err := mergedOn(rows, item, bases)
	if err != nil || number != 0 {
		return number, err
	}

	// A branch that was closed and opened again has many closed pull requests, and only the newest one tells where the item stands.
	return firstNumber(inState(rows, "closed")), nil
}

// mergedOn returns the number of the merged pull request among the rows, or 0 when there is none. Bases that are not empty limit it to a pull request into one of them, and the first base with one wins.
func mergedOn(rows []model.PullRequest, item string, bases []string) (int, error) {
	if len(bases) == 0 {
		return numberIn(rows, item, "merged")
	}

	for _, base := range bases {
		into := slices.DeleteFunc(slices.Clone(rows), func(row model.PullRequest) bool { return model.Deref(row.BaseRefName) != base })

		number, err := numberIn(into, item, "merged")
		if err != nil || number != 0 {
			return number, err
		}
	}

	return 0, nil
}

// namedBy returns the number of an open pull request that names the item in its title or body, or 0 when none does.
// It finds work on a branch that is not the item: a person or another run opened it under its own branch name.
// Any mention counts, as in "Closes #7", "see #7" or "follow-up to #7": a passing mention makes the item not free. This is the safe direction.
// The search is loose, so the text of each pull request is matched again on the whole item id.
func namedBy(ctx context.Context, built forge.Forge, item string) (int, error) {
	term := forge.Mention(item)

	rows, err := built.PRList(ctx, namedListLimit, "--state", "open", "--search", term+" in:title,body", "--json", "number,title,body")
	if err != nil {
		return 0, fmt.Errorf("search the pull requests that name item %s: %w", item, err)
	}

	for _, row := range rows {
		if forge.NamedIn(row.Title, term) || forge.NamedIn(row.Body, term) {
			return row.Number, nil
		}
	}

	return 0, nil
}

// request is the merge request of one pull request: the settings of the step, and the runners of the config as own identities.
// The closing references of the pull request are audited against the issues that the step names for the member. The caller passes the project it has already found,
// so a project that beehest does not know never gets here.
func (p pulls) request(project config.Project, number int, head string, settings flow.MergeSettings, rules []*regexp.Regexp) merge.Request {
	ci := p.ciOf(project.Forge)

	return merge.Request{
		Names: settings.Closes, Kept: settings.Kept, Pinned: settings.Closing,
		PR: number, Gated: head, Repo: settings.Repo, Base: settings.Base, Runners: p.runners,
		OwnLogins: settings.Logins, OwnEmails: settings.Emails, Answered: settings.Answered, OwnDraft: settings.OwnDraft,
		Hold: settings.Hold, ForbidText: rules, GatedTree: settings.GatedTree, Intent: settings.Intent,
		Queue: true, Credentialed: project.HasWriter(), ForgeName: string(project.Forge), Alerts: project.SecurityAlerts,
		CIPaths: ci.paths, CIFix: ci.fix, WebCommitter: ci.webCommitter,
		LaneOfCIOnce: project.CIOnce() && settings.Base != project.BaseBranch, AllowNoChecks: project.AllowNoChecks(), MaySkip: project.MaySkip(),
	}
}

// ciOf returns the CI files that the adapter of the forge guards. A pull request with no CI table gets none.
func (p pulls) ciOf(name model.ForgeName) ciPolicy {
	if p.ci == nil {
		return ciPolicy{}
	}

	return p.ci(name)
}

// prepared returns the known project and the compiled forbid_text patterns of a merge step.
func (p pulls) prepared(project string, patterns []string) (config.Project, []*regexp.Regexp, error) {
	rules, err := merge.Compile(patterns)
	if err != nil {
		return config.Project{}, nil, err
	}

	found, err := p.projectOf(project)

	return found, rules, err
}

// repoRefusal turns a repoError into the refusal to show. The second value is false for any other error.
func repoRefusal(err error) (merge.Result, bool) {
	var wrong *repoError
	if !errors.As(err, &wrong) {
		return merge.Result{}, false
	}

	lines := []string{wrong.Error()}

	return merge.Result{Stop: merge.Refused, Lines: lines, Refusal: lines}, true
}

// repoError says that a merge step names a repository other than the one of the project. Its text is the line to show.
type repoError struct{ named, project, own string }

func (e *repoError) Error() string {
	return fmt.Sprintf("REFUSE: the step names the repository %s, and the project %s uses %s. Set `repo` to %s.", e.named, e.project, e.own, e.own)
}

// target returns the forge of the project and the number of the pull request of the item.
// A repo that is not the repository of the project is a repoError, before any read of the forge. Case does not count.
func (p pulls) target(ctx context.Context, project, item, repo string) (opened, int, error) {
	built, err := p.forgeOf(project)
	if err != nil {
		return opened{}, 0, err
	}

	if own := p.projects[project].Repo; !strings.EqualFold(repo, own) {
		return opened{}, 0, &repoError{named: repo, project: project, own: own}
	}

	return p.numberOf(ctx, built, item)
}

// ownerTokenBytes is the number of bytes of the hash in an owner token.
const ownerTokenBytes = 16

// leases takes, renews and gives back the claim of an item in the claim store of its project.
type leases struct {
	projects map[string]config.Project
	rows     func(context.Context, model.Project) (claimStore, error)
	owner    func(key string) string
}

// with opens the claim store of the named project, runs fn on the claims over it and closes the store.
// A store that fails to close is an error, joined with the error of fn.
func (l leases) with(ctx context.Context, name string, fn func(*claim.Claims) error) error {
	found, ok := l.projects[name]
	if !ok {
		return fmt.Errorf("%w: %q", errUnknownProject, name)
	}

	rows, err := l.rows(ctx, found.Project)
	if err != nil {
		return err
	}

	claims, err := lease.Open(rows)
	if err == nil {
		err = fn(claims)
	}

	return errors.Join(err, rows.Close())
}

// Owner returns the token of the owner that the key names.
func (l leases) Owner(key string) string { return l.owner(key) }

// Claim takes the item for the owner that the key names and returns the token of that owner.
func (l leases) Claim(ctx context.Context, project, item, key string) (string, error) {
	owner := l.owner(key)

	if err := l.with(ctx, project, func(claims *claim.Claims) error { return claims.Take(ctx, owner, item) }); err != nil {
		return "", err
	}

	return owner, nil
}

// Others lists the other orchestrators that hold items in the project, one line for each: the owner and its items. A store that cannot be read is an error.
func (l leases) Others(ctx context.Context, project, owner string) ([]string, error) {
	var lines []string

	err := l.with(ctx, project, func(claims *claim.Claims) error {
		others, err := claims.Others(ctx, owner)

		for _, other := range others {
			lines = append(lines, other.Holder+": "+strings.Join(other.Items, ", "))
		}

		return err
	})

	return lines, err
}

// Release gives the item back for the owner.
func (l leases) Release(ctx context.Context, project, item, owner string) error {
	return l.with(ctx, project, func(claims *claim.Claims) error { return claims.Release(ctx, owner, item) })
}

// Beat renews the claims of the owner. A text means the claim store says the claim is gone.
func (l leases) Beat(ctx context.Context, project, owner string) (string, error) {
	var text string

	err := l.with(ctx, project, func(claims *claim.Claims) error {
		var err error

		text, err = claims.Beat(ctx, owner)

		return err
	})

	return text, err
}

// Renewed reads when the lease of the claim of the owner on the item was last renewed. The zero time means the owner holds no claim on the item.
func (l leases) Renewed(ctx context.Context, project, owner, item string) (time.Time, error) {
	var renewed time.Time

	err := l.with(ctx, project, func(claims *claim.Claims) error {
		var err error

		renewed, err = claims.Renewed(ctx, owner, item)

		return err
	})

	return renewed, err
}

// ownerToken returns the owner token of a key: letters and digits, the same for the same key. The token is public in the claim store and does not show the key.
func ownerToken(key string) string {
	sum := sha256.Sum256([]byte(key))

	return "beehest" + hex.EncodeToString(sum[:ownerTokenBytes])
}

// itemLife is the lifecycle of an item: the claim from the claim store and the pull request from the forge.
type itemLife struct {
	leases
	pulls
}
