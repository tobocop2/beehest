package flow

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/review"
)

var errNoWorktree = errors.New("the rig could not make the worktree of an item")

// stallLimit is the longest a child waits for its turn or the round waits for a member to end. A turn that never comes is a mistake of the test.
const stallLimit = 30 * time.Second

// readsBeforeReview is the number of the read of the pull request that comes just before the full review of a child: the intake is the first read,
// and the read before the scoped review is the second.
const readsBeforeReview = 3

// readsToLanding is the number of reads of the pull request of a member by the end of its landing: the intake, the reads before the scoped and the full review, and the read of its own batch.
const readsToLanding = readsBeforeReview + 1

// turn is the wait of one member. The member holds at its read before the review until the round makes its read number `read` of the queue, the first read of the pass of that number.
type turn struct {
	read int
	open chan struct{}
}

// endOrder decides in which pass of the round each member ends. The first member never waits. Each later member waits at its read before the review until the round reads the queue of the pass after the member before it.
// So one member ends in each pass and the round lands the members in list order, one batch for each, at any speed of the machine: a pass starts only after the gather of the pass before returned.
type endOrder struct {
	stalled func(item string, what string)
	ended   func(item string) bool // reports whether the child run of the item has ended

	mu      sync.Mutex
	turns   map[string]*turn
	reads   map[string]int
	waiting map[int][]string // the members that the queue read of the turn waits for, until each has ended
	parked  map[string]bool  // the members that wait at their turn now or waited there before
}

func newEndOrder(members []string, stalled func(item string, what string)) *endOrder {
	s := &endOrder{stalled: stalled, turns: map[string]*turn{}, reads: map[string]int{}, waiting: map[int][]string{}, parked: map[string]bool{}}

	for at, item := range members {
		if at > 0 {
			s.turns[item] = &turn{read: at + 1, open: make(chan struct{})}
		}
	}

	return s
}

// together makes the members of rest end in one read of gather. They wait for queue read 2, and that read waits until each of them has ended.
// The run of a member that has ended stays ended, so the gather of pass 2 returns all of them. Every other member ends in pass 1. It replaces the end order of the round: call it before the run.
func (s *endOrder) together(rest []string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.turns = map[string]*turn{}
	for _, item := range rest {
		s.turns[item] = &turn{read: 2, open: make(chan struct{})}
	}

	s.waiting = map[int][]string{2: slices.Clone(rest)}
}

// hold is the hook of a read of the pull request: the second read of a member waits for the turn of the member.
func (s *endOrder) hold(ctx context.Context, item string) {
	s.mu.Lock()
	s.reads[item]++
	mine := s.turns[item]
	holds := s.reads[item] == readsBeforeReview
	s.parked[item] = s.parked[item] || (mine != nil && holds)
	s.mu.Unlock()
	if mine == nil || !holds {
		return
	}

	select {
	case <-mine.open:
	case <-ctx.Done():
	case <-time.After(stallLimit):
		s.stalled(item, "its turn")
	}
}

// isParked reports whether the member has reached its turn: it waits there, or it waited there and has gone on.
func (s *endOrder) isParked(item string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.parked[item]
}

// queueRead is called at the start of each read of the queue of the round, with the number of the read. It opens the turns of that number, and then waits until the members that the turn names have ended.
func (s *endOrder) queueRead(n int) {
	s.mu.Lock()

	for _, mine := range s.turns {
		if mine.read == n {
			close(mine.open)
		}
	}

	names := s.waiting[n]
	s.mu.Unlock()

	for _, item := range names {
		if !waitUntil(func() bool { return s.ended(item) }) {
			s.stalled(item, "its end")
		}
	}
}

// children is what the round rig knows about the child runs: the head of the branch of each item, the items that reached the gate and the review in order,
// and the order that sets the ends of the members.
type children struct {
	heads map[string]string // the head of each item; an item with no branch of its own is at the tip of the base
	base  string
	turns *endOrder

	mu          sync.Mutex
	gated       []string
	reviewed    []string
	readAt      []string            // the items that were reviewed at the last read of the integration pull request
	reviewHooks map[string][]func() // the hooks that run when the review of the item has ended
}

// onReview registers a hook that runs when the review of the item has ended. No child reads a branch after its review.
func (c *children) onReview(item string, hook func()) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.reviewHooks[item] = append(c.reviewHooks[item], hook)
}

func (c *children) head(item string) string {
	return cmp.Or(c.heads[item], c.base)
}

// started returns the items whose child reached the gate, in sorted order.
func (c *children) started() []string {
	c.mu.Lock()
	defer c.mu.Unlock()

	items := slices.Clone(c.gated)
	slices.Sort(items)

	return items
}

// atIntegration records the items that are reviewed now, at each read of the integration pull request, so the record is that of the last read.
func (c *children) atIntegration() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.readAt = slices.Clone(c.reviewed)
}

// reviewedAtIntegration returns the items that were reviewed when the round last read the integration pull request.
func (c *children) reviewedAtIntegration() []string {
	c.mu.Lock()
	defer c.mu.Unlock()

	return slices.Clone(c.readAt)
}

// itemTrees gives each item its own worktree of the repository, at the head of its branch.
type itemTrees struct {
	repo repoGit
	kids *children
	root string

	mu   sync.Mutex
	dirs map[string]string
}

// tree makes the worktree of the item on the first call and returns its folder.
func (t *itemTrees) tree(ctx context.Context, item string) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if dir, made := t.dirs[item]; made {
		return dir, nil
	}

	dir := filepath.Join(t.root, "tree-"+item)
	if res := t.repo.Run(ctx, []string{"worktree", "add", "-q", "--detach", dir, t.kids.head(item)}); res.ExitCode != 0 {
		return "", fmt.Errorf("%w: item %s: %s", errNoWorktree, item, res.Stderr)
	}

	t.dirs[item] = dir

	return dir, nil
}

// afterReview makes the fake agents of the rig note the end of each review. The agent queue runs one agent for each login, so a review must not wait for another child:
// the hooks of an item run when its review has ended. The review is the last agent of an approved child.
func (c *children) afterReview(inner func(AgentRequest) agent.Result) func(AgentRequest) agent.Result {
	return func(request AgentRequest) agent.Result {
		result := inner(request)

		if strings.Contains(request.Prompt, fullReview) {
			c.mu.Lock()
			c.reviewed = append(c.reviewed, request.Item)
			hooks := slices.Clone(c.reviewHooks[request.Item])
			c.mu.Unlock()

			for _, hook := range hooks {
				hook()
			}
		}

		return result
	}
}

// servedOnce shows the items of the queue as the tracker does: an item that the round closed is gone, and an item that the round put on hold carries the hold.
type servedOnce struct {
	*fakeQueue

	turns  *endOrder // told at each read of the open pull requests: only the queue read of the round makes it, one for each pass, and a child run makes none
	writer *fakeWriter

	seenMu sync.Mutex
	reads  int
}

func (s *servedOnce) OpenPulls(ctx context.Context, project, base string) ([]model.OpenPull, error) {
	s.seenMu.Lock()
	s.reads++
	read := s.reads
	s.seenMu.Unlock()

	s.turns.queueRead(read)

	return s.fakeQueue.OpenPulls(ctx, project, base)
}

func (s *servedOnce) ItemList(ctx context.Context, project, label string) ([]model.Item, error) {
	all, err := s.fakeQueue.ItemList(ctx, project, label)

	var open []model.Item

	for _, item := range all {
		status := s.writer.statusOf(item.ID)
		if status == "closed" {
			continue
		}

		item.Hold = item.Hold || status == "hold"
		open = append(open, item)
	}

	return open, err
}

// statusOf returns the last status that the run wrote for the item, or an empty text.
func (w *fakeWriter) statusOf(item string) string {
	w.mu.Lock()
	defer w.mu.Unlock()

	last := ""

	for _, status := range w.statuses {
		if parts := strings.Split(status, "|"); len(parts) == 3 && parts[1] == item {
			last = parts[2]
		}
	}

	return last
}

// rigNotifyProgram is the notify command that the round rig gives the project, so that the announce of each question wakes the rig.
const rigNotifyProgram = "rig-notify"

// roundRig runs the round of the example (the entry main) over the batch rig. The queue lists the items once. Each item gets a child that approves
// the head the repository holds for it. The batch merger lands the approved heads.
type roundRig struct {
	*batchRig

	file    string
	agents  *agentRig
	kids    *children
	writer  *fakeWriter
	remote  *remoteBranches
	hosts   *fakeHosts
	q       *fakeQueue
	last    *Engine // the engine of the last run
	project model.Project
	answer  string // the answer to the first wait of the round, STOP when empty
	// scopeAnswer is the answer to the question of the scope check, which names no people. The other waits get answer as before.
	scopeAnswer string
	// deadlines is the deadline of each wait that run answered, as the status showed it, in order.
	deadlines []time.Time
	// questions is the text of each wait that run answered, in order.
	questions []string
	// forge, when set, is the merger of the run in place of the land merger of the batch rig: the real merge over a forge fake.
	forge merger
	// folder is the folder of the round item, whose head a gate after a checkout of a sync head judges.
	folder *roundFolder
	// item is the item that the owner loop answers for: the round item of the run that follows a chain.
	item string
	// entry is the entry function that each pass of the round runs. It is empty for main. A pass that runs the entry round keeps its value in its result.
	entry string
}

// isRoundItem reports whether the item is a round item: the one item of a round rig that is no child.
func isRoundItem(item string) bool {
	_, isRound := model.RoundBase(item)

	return isRound
}

// setRound sets the round setting `key` of the project of the rig before the run starts. A nil value removes the key.
func (r *roundRig) setRound(key string, value any) {
	setRoundOf(&r.project, key, value)
}

// newRoundRig makes a round over the items of the string. The round branch is main and the owner is shipOwner.
// A round runs the file of the example as it is. Each child runs the real pipeline over its own worktree, with fake agents that approve every item.
// An item that has a branch in the repository (1, 2 and 3) is at the head of that branch, and any other item is at the tip of main.
func newRoundRig(t *testing.T, items string) *roundRig {
	t.Helper()

	return newRoundRigOf(t, items)
}

// itemGate is the gate of a child run: it passes at the head of the branch of the item. The gate of the batch (the run of the round) is the gate of the batch rig.
// A gate of the round after a checkout of a sync head judges the folder of the round, so it reports the head of that folder, as the host job does.
type itemGate struct {
	*treeGate

	kids  *children
	round *roundFolder
}

// roundFolder is the folder of the round item. The sync step puts it at a sync head: from that checkout, each job of the round judges the head of the folder,
// until one of them gives a result. A lost job gives none, so its rerun judges the folder too. The union of a batch is in the folder of the batch rig.
type roundFolder struct {
	head func(context.Context) (string, error)

	mu     sync.Mutex
	synced bool
	jobs   map[string]bool
}

// sync notes a checkout of a sync head in the folder of the round.
func (f *roundFolder) sync() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.synced = true
}

// add notes a job of the round that starts while the folder is at a sync head.
func (f *roundFolder) add(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.synced {
		f.jobs[id] = true
	}
}

// judged says whether the job judged the folder of the round, and ends the sync head when it did.
func (f *roundFolder) judged(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	if !f.jobs[id] {
		return false
	}

	f.synced = false

	return true
}

func (g itemGate) Submit(ctx context.Context, project, item, host, base, pinBase, baseSHA string, slot model.Slot) (GateJob, error) {
	job, err := g.treeGate.Submit(ctx, project, item, host, base, pinBase, baseSHA, slot)
	if isRoundItem(item) {
		g.round.add(job.ID)
	}

	return job, err
}

func (g itemGate) Run(ctx context.Context, project, item, host string, job GateJob) (GateResult, error) {
	if isRoundItem(item) {
		result, err := g.treeGate.Run(ctx, project, item, host, job)
		if err != nil || !g.round.judged(job.ID) {
			return result, err
		}

		result.Head, err = g.round.head(ctx)

		return result, err
	}

	g.kids.mu.Lock()
	g.kids.gated = append(g.kids.gated, item)
	g.kids.mu.Unlock()

	return GateResult{Passed: true, Head: g.kids.head(item), Tree: exampleTree}, nil
}

// endTogether makes the children of the items end in one read of gather, in pass 2, and every other member end in pass 1. The round lands the two groups as two batches. Call it before the run.
func (r *roundRig) endTogether(items ...string) {
	r.kids.turns.together(items)
}

// landing reports whether the round has fetched the head of the item to land it. The children never fetch.
// Call it from a reply of the command fake only: the reply runs under the lock of the fake, which this reads without taking it.
func (r *roundRig) landing(item string) bool {
	return slices.ContainsFunc(r.h.commands.requests, func(request CommandRequest) bool {
		return len(request.Run) > 2 && request.Run[0] == "git" && request.Run[1] == "fetch" && request.Run[len(request.Run)-1] == r.heads[item]
	})
}

// pushAfterReviews moves the branch of the item on the remote to head when the review of the item has ended, and a head of "" deletes the branch.
func (r *roundRig) pushAfterReviews(item, head string) {
	r.kids.onReview(item, func() {
		r.remote.mu.Lock()
		defer r.remote.mu.Unlock()

		if head == "" {
			delete(r.remote.heads, item)

			return
		}

		r.remote.heads[item] = head
	})
}

// engine is the engine of the batch rig, with the gate of a child run in front of the gate of the batch.
func (r *roundRig) engine(t *testing.T) *Engine {
	t.Helper()

	return r.engineWith(t, func(*Deps) {})
}

// engineWith is engine with the change made to its collaborators, such as a clock of the test.
func (r *roundRig) engineWith(t *testing.T, change func(*Deps)) *Engine {
	t.Helper()

	deps := r.deps()
	deps.Gate = r.itemGate()

	if r.forge != nil {
		deps.Merge = r.forge
	}

	change(&deps)

	engine, err := NewEngine(t.Context(), r.h.opts, deps)
	require.NoError(t, err)
	require.NoError(t, engine.Launch())
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })

	return engine
}

// itemGate is the gate of the rig: the gate of the batch rig for the round, and a pass at the head of its branch for a child.
func (r *roundRig) itemGate() itemGate {
	return itemGate{treeGate: r.gate, kids: r.kids, round: r.folder}
}

// folderHead is the head of the folder of the round item.
func (r *roundRig) folderHead(ctx context.Context) (string, error) {
	base, err := r.roundBase()
	if err != nil {
		return "", err
	}

	dir, err := r.h.trees.per(ctx, model.RoundItem(base))
	if err != nil {
		return "", err
	}

	result := repoGit{binary: r.repo.binary, dir: dir, home: r.repo.home}.Run(ctx, []string{"rev-parse", "HEAD"})
	if result.ExitCode != 0 {
		return "", fmt.Errorf("rev-parse HEAD in the folder of the round: %s", result.Stderr)
	}

	return strings.TrimSpace(result.Stdout), nil
}

// loginsOf gives each item its own login. The agent queue runs one agent for each login, so no review waits for the agent of another member.
func loginsOf(items []string) map[string]string {
	logins := map[string]string{}
	for _, id := range items {
		logins[id] = "login-" + id
	}

	return logins
}

// listOf is the list setting of the words of the string, as the project vars hold a list.
func listOf(words string) []any {
	list := []any{}
	for _, word := range strings.Fields(words) {
		list = append(list, word)
	}

	return list
}

// closedIssues reads the issue of each item id that is a number as CLOSED, as a merge that closes it leaves it, so the audit after a batch finds nothing.
func closedIssues(ids []string) map[int]string {
	closed := map[int]string{}

	for _, id := range ids {
		if number, err := strconv.Atoi(id); err == nil {
			closed[number] = issueClosed
		}
	}

	return closed
}

func newRoundRigOf(t *testing.T, items string) *roundRig {
	t.Helper()

	rig := newBatchRig(t)
	folder := t.TempDir()
	require.NoError(t, os.CopyFS(folder, os.DirFS(filepath.Join("..", "..", "examples", "remediation"))))

	file := filepath.Join(folder, "workflow.star")
	queued := strings.Fields(items)

	// The members are the queued items that have a branch of their own: the items that the round lands. An item with no branch ends at once and would move the pass count of the end order.
	members := slices.DeleteFunc(slices.Clone(queued), func(id string) bool { return rig.heads[id] == "" })
	if len(members) > 1 && len(members) != len(queued) {
		t.Fatalf("a round with %d members and %d items with no branch: the end order of the ends needs every item to be a member", len(members), len(queued)-len(members))
	}

	stalled := func(item, what string) {
		t.Errorf("the child of item %s waited for %s: the round never reached it", item, what)
	}
	kids := &children{heads: rig.heads, base: strings.TrimSpace(rig.repo.must(t, "rev-parse", "main")), turns: newEndOrder(members, stalled), reviewHooks: map[string][]func(){}}
	// The checks before review of each child compare its head with the base origin/main.
	rig.repo.must(t, "update-ref", "refs/remotes/origin/main", kids.base)
	rig.h.logins = fakeLogins{login: testLogin, byItem: loginsOf(members)}
	trees := &itemTrees{repo: rig.repo, kids: kids, root: t.TempDir(), dirs: map[string]string{}}
	rig.h.trees = &fakeTrees{per: trees.tree, repos: filepath.Dir(rig.repo.dir)}
	rig.h.forge.state = review.Standing{Number: testPull, Head: kids.base}
	rig.h.forge.heads = rig.heads
	// A read of checks with no head shows the tip that the integration branch has at the read.
	rig.h.forge.checksHead = func() string {
		return strings.TrimSpace(rig.repo.Run(context.Background(), []string{"rev-parse", "main"}).Stdout)
	}

	agents := &agentRig{h: rig.h}
	agents.answerLikeTheExample(exampleSkill, func(int) string { return "approve" }, func(int) string { return "[]" }, func(int) string { return "" }, "", designReviewLimit)
	rig.h.agents.result = kids.afterReview(rig.h.agents.result)

	// A round over items selects them by the item list, so the queue rows need no label. A round over no item keeps the label of the example rig and reads an empty queue.
	r := &roundRig{batchRig: rig, file: file, agents: agents, kids: kids, project: exampleProject()}
	r.folder = &roundFolder{head: r.folderHead, jobs: map[string]bool{}}
	r.setRound("base", "main")
	r.setRound("owner", shipOwner)
	r.setRound("owner_email", shipMail)
	r.setRound("merge", true)

	if len(queued) > 0 {
		r.setRound("label", nil)
		r.setRound("items", listOf(items))
	}
	rig.h.facts = func(string) model.Project { return r.project }
	// The notify command is the one call of the engine that follows the question of a wait. The fake commands fire the wake of the harness for it and record nothing.
	rig.h.announces.Store(true)

	// Each child runs the mutation step of the example after its green gate, in the one slot of the class mutation. The command fake runs it clean.
	// The sweep of a lane and the sweep of the round ask for the default class, so the rig grants one slot of every class.
	rig.h.mutation = exampleMutationCommand
	rig.h.slots = func(string, string, string) (SlotGrant, error) {
		return SlotGrant{Host: "box", Count: 1}, nil
	}

	var rows []model.Item
	for _, id := range queued {
		rows = append(rows, queueItem(id, model.SeverityP1))
	}

	// Each child reads its own item: the id is the id of the item.
	// The item of the round itself has the field id only, as a round item has: the example runs a round for it, and a pipeline for an item with a title.
	rig.h.items.byItem = map[string]map[string]string{testItem: {"id": testItem}}
	for _, id := range queued {
		rig.h.items.byItem[id] = map[string]string{"id": id, "title": "a title", "body": "a body"}
	}

	r.writer = newFakeWriter()
	rig.h.writer = r.writer

	r.q = &fakeQueue{items: rows, issueStates: closedIssues(append(queued, slices.Collect(maps.Keys(rig.heads))...))}
	rig.h.queue = &servedOnce{fakeQueue: r.q, turns: kids.turns, writer: r.writer}
	kids.turns.ended = func(item string) bool { return itemEnded(r.last, item) }
	rig.h.reader = &fakeReader{}

	// The round starts the host once and stops it in finish.
	r.hosts = &fakeHosts{host: &stubHost{}}
	rig.h.hosts = r.hosts

	// A member waits for its turn at the second read of the pull request of its item: the read before the review (the first is the intake).
	// A read holds no slot of the exclusive queue or of the agent queue, so a child waits there without blocking another.
	r.remote = &remoteBranches{heads: map[string]string{}, before: kids.turns.hold}

	for _, id := range queued {
		r.remote.heads[id] = kids.head(id)
	}

	for item, head := range rig.heads {
		r.remote.heads[item] = head
	}

	rig.h.preflight = r.remote

	// The batch library of the round folds and checks out the union with git in the worktree of the round item, which is the repository of the rig.
	rig.h.commands.git = rig.libraryGit
	rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if request.Run[0] == integrationProgram {
			kids.atIntegration()

			return CommandOutput{Stdout: "pr=9 state=OPEN\n"}, nil
		}

		return answerMutationClean(request)
	}

	return r
}

// run runs the round item, follows the chain of its passes to the end, and returns the result of the last pass, or the result of the run of the round item when it asked for no pass.
// A round that ends with an error returns that error. The owner loop answers each wait that a pass opens.
func (r *roundRig) run(t *testing.T) (ItemResult, error) {
	t.Helper()

	engine := r.engine(t)
	r.last = engine

	return r.runOn(t, engine)
}

// runOn is run on an engine that the test built.
func (r *roundRig) runOn(t *testing.T, engine *Engine) (ItemResult, error) {
	t.Helper()

	return r.lastResult(engine, r.followRoundItem(t, engine))
}

// continueRun is a `beehest round continue` of the round that run started: a new run of the round item and its chain, and the result as run gives it.
func (r *roundRig) continueRun(t *testing.T) (ItemResult, error) {
	t.Helper()

	return r.lastResult(r.last, r.continueRoundItem(t))
}

// lastResult is the result of the last pass of the chain, or the result of the run of the round item when the chain is empty. A pass that failed returns its error.
func (r *roundRig) lastResult(engine *Engine, chain roundChain) (ItemResult, error) {
	if chain.err != nil || len(chain.passes) == 0 {
		r.noteWaiting(chain.result)

		return chain.result, chain.err
	}

	handle, err := retrieve[ItemResult](engine.store(), chain.passes[len(chain.passes)-1].ID)
	if err != nil {
		return ItemResult{}, err
	}

	result, err := handle.GetResult()
	r.noteWaiting(result)

	return result, err
}

// noteWaiting records the text that a waiting pass returned as the last question of the round, so a test reads why the round waits as it read the question of the wait.
func (r *roundRig) noteWaiting(result ItemResult) {
	var value struct {
		State   string `json:"state"`
		Message string `json:"message"`
	}

	if json.Unmarshal(result.Value, &value) == nil && value.State == "waiting" {
		r.questions = append(r.questions, value.Message)
	}
}

// answering is what the loop of run knows about the waits that it answered: how many, and whether the last one still shows in the status.
type answering struct {
	given int
	open  bool
	// pending is true from the start of a read until the read ends the due answer: the status shows no question, shows the one answered, or the rig answers.
	pending bool
	// receive is the step number of the record of the receive of the last answered question. Each wait writes a record of its own.
	receive int
}

// takes says whether the question that shows is one that the rig has not answered. The one answered still shows until the run clears it, with the record of its receive.
// A question that follows has a record of its own, even when the status never showed the end of the last one, and an announce of another cause makes no new question.
func (o *answering) takes(receive int) bool { return !o.open || receive != o.receive }

// due says whether the rig must read the status on the guard: an answer waits for the record of the receive, or the answered question still shows.
func (o *answering) due() bool { return o.pending || o.open }

// ownerClient is what the owner loop of the rig asks of the client: the status, the records and steps of a run, and the reply.
type ownerClient interface {
	Status() ([]RunInfo, error)
	Steps(id string) (RunSteps, error)
	Reply(item string, reply Reply) error
	records(id string) ([]dbos.StepInfo, error)
}

// askingClient is a client whose status is empty while no run asks a question. A whole status reads the steps of every run, so a
// wait that reads it again and again spends more CPU time than the run that it waits for.
type askingClient struct{ *Client }

func (c askingClient) Status() ([]RunInfo, error) {
	asks, err := c.asks()
	if err != nil || !asks {
		return nil, err
	}

	return c.Client.Status()
}

// asks reports whether an open run asks a question.
func (c askingClient) asks() (bool, error) {
	rows, err := c.itemRows()
	if err != nil {
		return false, err
	}

	for _, row := range rows {
		if (run{Status: row}).terminal() {
			continue
		}

		if question, _, err := c.waitOf(row.ID); err != nil || question != "" {
			return question != "", err
		}
	}

	return false, nil
}

// itemRows lists the rows that a status describes, with no input and no output.
func (c askingClient) itemRows() ([]dbos.WorkflowStatus, error) {
	rows, err := c.store().List(dbos.WithFilterWorkflowIDPrefix(runPrefix, passPrefix), dbos.WithFilterName(itemName),
		dbos.WithFilterLoadInput(false), dbos.WithFilterLoadOutput(false))
	if err != nil {
		return nil, fmt.Errorf("list the rows of the runs: %w", err)
	}

	return rows, nil
}

// answerOnce reads the status and answers a question that shows and that the loop has not answered yet.
func (r *roundRig) answerOnce(t *testing.T, client ownerClient, owner *answering) {
	t.Helper()

	infos, err := client.Status()
	if err != nil {
		return
	}

	// The answer is due until a read ends it: an error or a missing record leaves it due for the next read.
	owner.pending = true

	// The loop answers the waits of the round item and its passes. A run of another item that waits is no wait of the round.
	asker := cmp.Or(r.item, testItem)

	at := slices.IndexFunc(infos, func(info RunInfo) bool { return info.Question != "" && (info.Item == "" || info.Item == asker) })
	if at < 0 {
		owner.open, owner.pending = false, false

		return
	}

	receive, recorded := receiveRecord(client, infos[at].ID)
	if !recorded {
		return
	}

	if !owner.takes(receive) {
		owner.pending = false

		return
	}

	// The deadline is read after the record check: the status read above can come before the record.
	view, err := client.Steps(infos[at].ID)
	if err != nil {
		return
	}

	r.deadlines = append(r.deadlines, view.Deadline)
	r.questions = append(r.questions, infos[at].Question)

	reply := Reply{From: shipOwner, Text: r.answerFor(owner.given)}
	if r.scopeAnswer != "" && strings.Contains(infos[at].Question, "at its first review") {
		reply = Reply{Text: r.scopeAnswer}
	}

	require.NoError(t, client.Reply(asker, reply))

	owner.given++
	owner.open, owner.pending = true, false
	owner.receive = receive
}

// receiveRecord returns the step number of the last record that the open wait of the run made before its take, and whether that record is there.
// It is the deadline of the wait, or the notice of a wait with no timeout. A wait shows its question before that record.
func receiveRecord(client ownerClient, id string) (int, bool) {
	records, err := client.records(id)
	last, found := lastButEvents(records)

	return last.StepID, err == nil && found && (last.StepName == deadlineStep || last.StepName == notifyStep)
}

// answerFor is the answer to the nth wait of the round: answer for the first wait, and STOP for the rest.
func (r *roundRig) answerFor(n int) string {
	if n == 0 {
		return cmp.Or(r.answer, "STOP")
	}

	return "STOP"
}
