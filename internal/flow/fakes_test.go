package flow

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/ciruns"
	"github.com/tobocop2/beehest/internal/config"
	gatepkg "github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/inbox"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/gitexectest"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
	"github.com/tobocop2/beehest/internal/review"
	"github.com/tobocop2/beehest/internal/step"
)

const (
	testVersion = "v1"
	testLogin   = "alice"
	testItem    = "12"
	testPull    = 7
	testProject = "p"
	testOwner   = "owner-"
	// eventTimeout bounds a wait on a condition that is sure to come, such as the last of fourteen durable agent steps. A passing test never waits
	// the full time. The old bound of 30 s was below the real time of such a run under the race detector in a full gate with four gates on the
	// host: the same runs took 34 s to 52 s there, so the bound failed correct runs and told nothing about a hang.
	eventTimeout = 3 * time.Minute
	pollEvery    = 5 * time.Millisecond
	// runCheckEvery is the interval of the guard tick of a wait. The tick reads the fact of a wait that is not settling.
	runCheckEvery = 100 * time.Millisecond
	// storePoll is the interval at which the two queues of an engine and a result wait read the store. Each poll parses a statement, which
	// costs most of the CPU of the package under the race detector, and the engines of the parallel tests all poll at once. It is the
	// library default: a shorter interval made the package slower and did not make any test wait less than the tests need.
	storePoll = time.Second
)

var errFake = errors.New("fake failure")

// modeOff is the run option of a test run that does not care about the sandbox: the mode of a project with the key unset.
func modeOff() RunOption { return RunSandbox(model.SandboxOff) }

// fakeAgents records each request and counts the agents in flight, in all and for each login.
type fakeAgents struct {
	mu       sync.Mutex
	requests []AgentRequest
	inFlight int
	maxTotal int
	perLogin map[string]int
	maxLogin int
	gate     chan struct{}
	pid      int
	result   func(AgentRequest) agent.Result
	err      error
	// named is the session id that the agent names before it counts as in flight, when it is set.
	named string
	// said is what the agent says at each start, before it counts as running.
	said []agent.Said
	// startSaid replaces said for the start with that number, from 1: the first start says startSaid[0]. A start past the list says said.
	startSaid [][]agent.Said
	// lastWords is what the agent says after the test closes gate. The agent then goes on until its context ends, as an agent that works on.
	lastWords []agent.Said
	// hangAt is the number (from 1) of the one agent start that holds until its context ends, so a test stops the engine while that agent runs. 0 holds none.
	hangAt int
	// stall is the item whose first stallStarts agent starts each hold for stallFor, or until the context ends, so a test sees that run stalled.
	// A canceled phase of a fake has no process for the tick to end, so the hold ends on its own and gives the slot of the login back.
	stall       string
	stallStarts int
	stallFor    time.Duration
	// talk is how the agent takes the messages of the people who follow the run. It runs while the agent counts as running.
	talk func(context.Context, AgentRequest)
	// audits holds the calls of the domain audit of the example. They are not in requests, so a test that counts the agents of a lane counts none of them.
	audits []AgentRequest
	// audit answers the domain audit: the output hold, and how the agent ended. A nil audit holds nothing.
	audit func(AgentRequest) (string, agent.Outcome)
	// countLost answers the price of a lost start, when it is set.
	countLost func(session string, since time.Time) (float64, bool)
	// fill stands for the module fill of the real runner: it runs before the agent starts, and before the engine reads the start of the tracked files.
	fill func()
}

// CountLost prices a lost start with countLost. With none set it cannot count.
func (a *fakeAgents) CountLost(_ context.Context, _, _, session string, since time.Time) (float64, bool) {
	a.mu.Lock()
	count := a.countLost
	a.mu.Unlock()

	if count == nil {
		return 0, false
	}

	return count(session, since)
}

// sayAll gives each entry of said to the request, as the agent says it.
func sayAll(request AgentRequest, said []agent.Said) {
	for _, one := range said {
		request.Said(one)
	}
}

// holdOf is what the start of an agent for item waits on, besides the end of its context. The start at hangAt waits on a nil channel, so only the
// context ends it. The first stallStarts starts of the stalled item wait for stallFor. Any other start goes on at once. The caller holds mu.
func (a *fakeAgents) holdOf(item string) <-chan time.Time {
	switch {
	case len(a.requests) == a.hangAt:
		return nil
	case item == a.stall && a.stallStarts > 0:
		a.stallStarts--

		return time.After(a.stallFor)
	default:
		return time.After(0)
	}
}

// Run holds each agent in flight until the test closes gate, when gate is set. It reports pid as the process of the agent, when pid is set.
// It names the session named before it counts as in flight, so a test that sees the agent in flight sees the saved session.
// Like the command of the real runner, it starts nothing under a context that is done, and it kills the group of its process when the context ends.
func (a *fakeAgents) Run(ctx context.Context, request AgentRequest) (agent.Result, error) {
	if err := ctx.Err(); err != nil {
		return agent.Result{Outcome: agent.OutcomeNotStarted, Note: err.Error()}, err
	}

	if a.pid != 0 {
		request.Started(a.pid, request.Scope)

		// The kill is never stopped: a stop that wins the race against the start of the function would leave the group alive, as no release kills it now.
		// It stands in for the end of the agent: the real runner kills the group when the context ends (the cancel function of the command) and again
		// after every wait, so a phase end that leaves no group is proved here through the context only.
		context.AfterFunc(ctx, func() { _ = proc.KillGroupID(a.pid) }) //nolint:errcheck // ESRCH means the group has no member left
	}

	if isDomainAudit(request) {
		return a.runAudit(request)
	}

	a.mu.Lock()
	if a.named != "" {
		request.Named(a.named)
	}

	a.requests = append(a.requests, request)
	a.inFlight++
	a.perLogin[request.Login]++
	a.maxTotal = max(a.maxTotal, a.inFlight)
	a.maxLogin = max(a.maxLogin, a.perLogin[request.Login])
	hold := a.holdOf(request.Item)
	said := a.said
	if n := len(a.requests); n <= len(a.startSaid) {
		said = a.startSaid[n-1]
	}

	a.mu.Unlock()

	sayAll(request, said)
	a.start(ctx, request)

	select {
	case <-hold:
	case <-ctx.Done():
	}

	a.holdAtGate(ctx, request)

	a.mu.Lock()
	defer a.mu.Unlock()

	a.inFlight--
	a.perLogin[request.Login]--

	if a.result != nil {
		return a.result(request), a.err
	}

	return agent.Result{Outcome: agent.OutcomeExited}, a.err
}

// runAudit records the call of the domain audit, writes its output hold and ends it at once.
func (a *fakeAgents) runAudit(request AgentRequest) (agent.Result, error) {
	a.mu.Lock()
	a.audits = append(a.audits, request)
	audit := a.audit
	a.mu.Unlock()

	subject, outcome := "", agent.OutcomeExited
	if audit != nil {
		subject, outcome = audit(request)
	}

	outputs, err := json.Marshal(map[string]string{"hold": subject})
	if err == nil {
		err = os.WriteFile(request.OutputFile, outputs, 0o600)
	}

	return agent.Result{Outcome: outcome}, errors.Join(err, a.err)
}

// audited is the calls of the domain audit so far.
func (a *fakeAgents) audited() []AgentRequest {
	a.mu.Lock()
	defer a.mu.Unlock()

	return slices.Clone(a.audits)
}

// start does what the real runner does just before the CLI starts: the fill, then the call of Prepared. It then lets the agent take messages.
func (a *fakeAgents) start(ctx context.Context, request AgentRequest) {
	if a.fill != nil {
		a.fill()
	}

	if request.Prepared != nil {
		request.Prepared(ctx)
	}

	if a.talk != nil {
		a.talk(ctx, request)
	}
}

// holdAtGate holds the agent until the test closes gate. It then says lastWords, and goes on until its context ends when there are any.
func (a *fakeAgents) holdAtGate(ctx context.Context, request AgentRequest) {
	if a.gate == nil {
		return
	}

	select {
	case <-a.gate:
		sayAll(request, a.lastWords)

		if len(a.lastWords) > 0 {
			<-ctx.Done()
		}
	case <-ctx.Done():
	}
}

// running counts the agents in flight now.
func (a *fakeAgents) running() int {
	a.mu.Lock()
	defer a.mu.Unlock()

	return a.inFlight
}

func (a *fakeAgents) seen() []AgentRequest {
	a.mu.Lock()
	defer a.mu.Unlock()

	return append([]AgentRequest(nil), a.requests...)
}

// logins returns the login of each request, in order.
func (a *fakeAgents) logins() []string {
	var logins []string

	for _, request := range a.seen() {
		logins = append(logins, request.Login)
	}

	return logins
}

// fakeGate answers each call from results in order; the last result repeats.
type fakeGate struct {
	mu      sync.Mutex
	results []GateResult
	calls   int
	err     error
	via     gate
	// submits counts the calls of Submit. jobs are the host jobs that Run was given.
	submits atomic.Int32
	jobs    []GateJob
	// keys are the answers of Key in order; keyReads counts them.
	keys     []GateKey
	keyReads int
	keyErr   error
	// hosts are the build hosts that the calls of Key, Submit and Run were given, in order.
	hosts []string
	// bases are the base branches that Submit was given, in order.
	bases []string
	// keyBases are the base branches that Key was given, in order.
	keyBases []string
	// pinBases and keyPinBases are the pin bases that Submit and Key were given, in order.
	pinBases    []string
	keyPinBases []string
	// baseSHAs are the base commits that Submit was given, in order.
	baseSHAs []string
	// slots are the host limits that Submit was given, in order.
	slots []model.Slot
}

// gatedOn lists the build hosts that the calls of the gate were given, in order.
func (g *fakeGate) gatedOn() []string {
	g.mu.Lock()
	defer g.mu.Unlock()

	return slices.Clone(g.hosts)
}

// cleanTree is the worktree reader of a fake gate: a clean worktree with no head and no tree, which never changes.
type cleanTree struct{}

func (cleanTree) State(context.Context, string, string) (string, gatepkg.State, error) {
	return "", gatepkg.State{Clean: true}, nil
}

// State reads the worktree through via when it is set, and else reads a clean worktree.
func (g *fakeGate) State(ctx context.Context, project, item string) (string, gatepkg.State, error) {
	if g.via != nil {
		return g.via.State(ctx, project, item)
	}

	return cleanTree{}.State(ctx, project, item)
}

// Key answers from keys in order, the last repeating. With no keys it gives an empty key, so no gate reuses a pass.
func (g *fakeGate) Key(_ context.Context, _, _, host, base, pinBase string) (GateKey, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.hosts = append(g.hosts, host)
	g.keyBases = append(g.keyBases, base)
	g.keyPinBases = append(g.keyPinBases, pinBase)

	if len(g.keys) == 0 {
		return GateKey{}, g.keyErr
	}

	index := min(g.keyReads, len(g.keys)-1)
	g.keyReads++

	return g.keys[index], g.keyErr
}

// fakeGateStatuses is the forge side of a gate reuse. It holds one posted status for each project and head, as the digest of the gate key that the status carries.
// GatePassed is true when the status of the head carries the digest asked for. PostPassed stores a status, and fails with postErr when that is set. err fails every read.
type fakeGateStatuses struct {
	mu      sync.Mutex
	posted  map[string]string
	err     error
	postErr error
	reads   []string
	posts   []string
}

func statusKey(project, head string) string { return project + "|" + head }

// greenOn puts a status on the head of the test project, as if the engine had posted it for the gate key with the id.
func (f *fakeGateStatuses) greenOn(head, id string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.posted == nil {
		f.posted = map[string]string{}
	}

	f.posted[statusKey(testProject, head)] = model.GateKeyDigest(id)
}

func (f *fakeGateStatuses) GatePassed(_ context.Context, project, sha, digest string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.reads = append(f.reads, sha)

	if f.err != nil {
		return false, f.err
	}

	return digest != "" && f.posted[statusKey(project, sha)] == digest, nil
}

func (f *fakeGateStatuses) PostPassed(_ context.Context, project, sha, digest string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.posts = append(f.posts, sha+" "+digest)

	if f.postErr != nil {
		return f.postErr
	}

	if f.posted == nil {
		f.posted = map[string]string{}
	}

	f.posted[statusKey(project, sha)] = digest

	return nil
}

// The gates below run a tree of their own and give no key, so the engine never reuses a pass for them.

func (*treeGate) Key(context.Context, string, string, string, string, string) (GateKey, error) {
	return GateKey{}, nil
}

func (packageGate) Key(context.Context, string, string, string, string, string) (GateKey, error) {
	return GateKey{}, nil
}

func (hostDiedGate) Key(context.Context, string, string, string, string, string) (GateKey, error) {
	return GateKey{}, nil
}

func (zeroTestGate) Key(context.Context, string, string, string, string, string) (GateKey, error) {
	return GateKey{}, nil
}

func (deadlineGate) Key(context.Context, string, string, string, string, string) (GateKey, error) {
	return GateKey{}, nil
}

func (slowGate) Key(context.Context, string, string, string, string, string) (GateKey, error) {
	return GateKey{}, nil
}

// Submit counts the host jobs that it started and gives each one an id.
func (g *fakeGate) Submit(_ context.Context, _, _, host, base, pinBase, baseSHA string, slot model.Slot) (GateJob, error) {
	g.mu.Lock()
	g.slots = append(g.slots, slot)
	g.baseSHAs = append(g.baseSHAs, baseSHA)
	g.hosts = append(g.hosts, host)
	g.bases = append(g.bases, base)
	g.pinBases = append(g.pinBases, pinBase)
	g.mu.Unlock()

	return GateJob{ID: fmt.Sprintf("job-%d", g.submits.Add(1)), Head: gatedHead}, nil
}

// waitedOn lists the host jobs that Run was given, in order.
func (g *fakeGate) waitedOn() []GateJob {
	g.mu.Lock()
	defer g.mu.Unlock()

	return slices.Clone(g.jobs)
}

func (g *fakeGate) Run(ctx context.Context, project, item, host string, job GateJob) (GateResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.jobs = append(g.jobs, job)
	g.hosts = append(g.hosts, host)

	if g.via != nil {
		g.calls++

		result, err := g.via.Run(ctx, project, item, host, job)

		return result, err
	}

	index := min(g.calls, len(g.results)-1)
	g.calls++

	result := g.results[index]
	if result.Steps == nil {
		result.Steps = commandStep(result.Passed)
	}

	return result, g.err
}

// commandStep is the one step that a real gate gives from the exit code of its command.
func commandStep(passed bool) []GateStep {
	if passed {
		return []GateStep{{Name: "command", Status: "pass"}}
	}

	return []GateStep{{Name: "command", Status: "fail"}}
}

// fakeLogins picks byItem[item] when set and login otherwise.
type fakeLogins struct {
	login  string
	byItem map[string]string
	err    error
	// reset is the reset time that the usage read gives for a login. The zero time is a read that has none.
	reset    time.Time
	resetErr error
	asked    *[]string
	// room is what the usage read says about the headroom of every login.
	room bool
}

func (l fakeLogins) Headroom(context.Context) bool { return l.room }

func (l fakeLogins) Standing(context.Context, string, string) (Standing, error) {
	return Standing{State: StandingRoom}, nil
}

func (l fakeLogins) Reset(_ context.Context, _, login string) (time.Time, bool, error) {
	if l.asked != nil {
		*l.asked = append(*l.asked, login)
	}

	return l.reset, !l.reset.IsZero(), l.resetErr
}

func (l fakeLogins) Pick(_ context.Context, _, item string, _ []string, _ bool) (string, error) {
	if login, ok := l.byItem[item]; ok {
		return login, l.err
	}

	return l.login, l.err
}

// noReset is the usage read of a fake pool that knows no reset time.
type noReset struct{}

func (noReset) Reset(context.Context, string, string) (time.Time, bool, error) {
	return time.Time{}, false, nil
}

// Headroom is false: a fake pool that embeds noReset reads no room for another agent.
func (noReset) Headroom(context.Context) bool { return false }

// Standing is room: a fake pool that embeds noReset has no spent login.
func (noReset) Standing(context.Context, string, string) (Standing, error) {
	return Standing{State: StandingRoom}, nil
}

// loginPick is one answer of loginSequence.
type loginPick struct {
	login string
	err   error
}

// loginSequence answers each Pick from picks in order. The last answer repeats. It counts the calls.
type loginSequence struct {
	noReset

	mu    sync.Mutex
	calls int
	picks []loginPick
}

func (l *loginSequence) Pick(context.Context, string, string, []string, bool) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	pick := l.picks[min(l.calls, len(l.picks)-1)]
	l.calls++

	return pick.login, pick.err
}

func (l *loginSequence) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.calls
}

// fakeLifecycle records each step it runs and fails the steps named in failing.
type fakeLifecycle struct {
	mu       sync.Mutex
	steps    []string
	projects []string
	failing  map[string]bool
	takes    map[string]int
	released []string
	// owners is the token of each key, and named counts the tokens of each item.
	owners map[string]string
	named  map[string]int
	// deadlines is the deadline of the context of each release that had one, in order.
	deadlines []time.Time
	// failErr replaces errFake as the error of a failing step.
	failErr error
	// onClaim, when set, runs at the start of each Claim: a test uses it to move the clock during the take.
	onClaim func()
	// onRelease, when set, runs at the start of each Release: a test uses it to act at the end of a cancel.
	onRelease func()
	// hang makes Release wait for its context to end, and expired counts the releases that the context ended.
	hang    bool
	expired int
}

func (l *fakeLifecycle) step(name, project, item string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.steps = append(l.steps, name+":"+item)
	l.projects = append(l.projects, project)

	if l.failing[name] {
		return cmp.Or(l.failErr, errFake)
	}

	return nil
}

// hangs reports whether Release waits for its context.
func (l *fakeLifecycle) hangs() bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.hang
}

// expire counts a release that its context ended.
func (l *fakeLifecycle) expire() {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.expired++
}

// expiries counts the releases that their context ended.
func (l *fakeLifecycle) expiries() int {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.expired
}

// Owner returns testOwner+item for the first key of an item and a numbered token for each later key. A key that names no run is of no item.
func (l *fakeLifecycle) Owner(key string) string {
	_, id, _ := strings.Cut(key, "/"+runPrefix)
	item, _ := itemOfRun(runPrefix + id)

	return l.ownerOf(item, key)
}

func (l *fakeLifecycle) ownerOf(item, key string) string {
	l.mu.Lock()
	defer l.mu.Unlock()

	if owner := l.owners[key]; owner != "" {
		return owner
	}

	if l.owners == nil {
		l.owners, l.named = map[string]string{}, map[string]int{}
	}

	l.named[item]++
	l.owners[key] = testOwner + item

	if number := l.named[item]; number > 1 {
		l.owners[key] = fmt.Sprintf("%s%s#%d", testOwner, item, number)
	}

	return l.owners[key]
}

// Claim takes the item for the owner of the key, and counts the take.
func (l *fakeLifecycle) Claim(_ context.Context, project, item, key string) (string, error) {
	if l.onClaim != nil {
		l.onClaim()
	}

	owner, err := l.ownerOf(item, key), l.step("claim", project, item)

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.takes == nil {
		l.takes = map[string]int{}
	}

	l.takes[item]++

	return owner, err
}

func (l *fakeLifecycle) Release(ctx context.Context, project, item, owner string) error {
	if l.onRelease != nil {
		l.onRelease()
	}

	l.mu.Lock()
	l.released = append(l.released, owner)

	if deadline, ok := ctx.Deadline(); ok {
		l.deadlines = append(l.deadlines, deadline)
	}

	l.mu.Unlock()

	if l.hangs() {
		hang(ctx.Done())
		l.expire()

		return ctx.Err()
	}

	return l.step("release", project, item)
}

// releasedBy lists the owner token of each release, in order.
func (l *fakeLifecycle) releasedBy() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return append([]string(nil), l.released...)
}

// releaseDeadlines lists the deadline of the context of each release, in order.
func (l *fakeLifecycle) releaseDeadlines() []time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()

	return append([]time.Time(nil), l.deadlines...)
}

// projectsSeen lists the project of each lifecycle call, in order.
func (l *fakeLifecycle) projectsSeen() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return append([]string(nil), l.projects...)
}

// fakeBeats is the fake tracker: it records each renewal and fails the owner named in failFor, with failure text or an error.
// onBeat, when set, runs in each renewal before it answers: a test uses it to move the clock during the call.
type fakeBeats struct {
	mu      sync.Mutex
	calls   []string
	failFor string
	text    string
	err     error
	onBeat  func()
	renewed time.Time
	// onRenewed runs in each read of the last renewal.
	onRenewed func()

	renewedErr error
}

func (b *fakeBeats) Beat(_ context.Context, project, owner string) (string, error) {
	b.mu.Lock()
	b.calls = append(b.calls, project+"/"+owner)
	b.renewed = time.Now() // a renewal moves the lease to now, as the claim store does
	hook, failing, text, err := b.onBeat, owner == b.failFor, b.text, b.err
	b.mu.Unlock()

	if hook != nil {
		hook()
	}

	if failing {
		return text, err
	}

	return "", nil
}

// Renewed answers with the time that setRenewed set, or the time of the last Beat when one came after: the last renewal of the claim lease of any item.
func (b *fakeBeats) Renewed(context.Context, string, string, string) (time.Time, error) {
	b.mu.Lock()
	hook := b.onRenewed
	b.mu.Unlock()

	if hook != nil {
		hook()
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	return b.renewed, b.renewedErr
}

// hookRenewed sets the function that runs in each read of the last renewal, before it answers: a test uses it to change the run after a move has read it.
func (b *fakeBeats) hookRenewed(f func()) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.onRenewed = f
}

// failRenewed makes every later read of the last renewal fail with err.
func (b *fakeBeats) failRenewed(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.renewedErr = err
}

// setRenewed sets the last renewal of the claim lease that the store reports. The zero time is an item with no claim.
func (b *fakeBeats) setRenewed(at time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.renewed = at
}

// hook sets the function that runs in each renewal.
func (b *fakeBeats) hook(f func()) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.onBeat = f
}

// fail makes every later renewal for owner fail with text or err.
func (b *fakeBeats) fail(owner, text string, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.failFor, b.text, b.err = owner, text, err
}

func (b *fakeBeats) seen() []string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return append([]string(nil), b.calls...)
}

func (l *fakeLifecycle) seen() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return append([]string(nil), l.steps...)
}

// harness holds the fakes and the options of one test. Each engine of the test shares one state folder.
type harness struct {
	// giveUp is the time without an answer of the Postgres server after which the engine stops. 0 is the time of the product.
	giveUp time.Duration
	// takeover is the time that an engine waits before it resumes the open runs of a Postgres database. 0 is a millisecond.
	takeover  time.Duration
	agents    *fakeAgents
	gate      *fakeGate
	logins    fakeLogins
	picker    logins // replaces logins when set
	life      *fakeLifecycle
	merge     *fakeMerge
	batch     batchHost   // nil unless a test sets it
	preflight preflighter // nil unless a test sets it
	rounds    rounds      // replaces the round writer that answers through the fake commands when set
	forge     *fakeForge
	// noForge leaves Deps.Forge nil, as a build with no forge reader has it.
	noForge  bool
	trees    *fakeTrees
	beats    *fakeBeats
	commands *fakeCommands
	items    *fakeItems
	writer   writer      // nil unless a test sets it
	reader   reader      // nil unless a test sets it
	readers  []string    // the trackers that a nil reader offers in its refusal
	hosts    hostKeeper  // nil unless a test sets it
	queue    queueReader // nil unless a test sets it
	poll     pollReader  // nil unless a test sets it
	others   *fakeOthers // nil unless a test sets it
	kept     *fakeKept   // nil unless a test sets it
	// wake is the broadcast that the notify command of a wait fires, and that the round rig reads on. The notify command is the one call of the engine that follows the question of a run.
	wake *wakeups
	// announces gives the project of a run the notify command of the rig, so that the announce of each question fires wake. A wait that reads on wake sets it.
	announces atomic.Bool

	// listen is the set of queues that the engine of the harness runs workers for. It is nil, and so every queue has a worker, unless a test names the queues it uses.
	listen []string

	gateStatus gateStatuses // nil, and so no gate is reused, unless a test sets it
	// repository says whether a project has a git repository. It is nil, and so every project has one, unless a test sets it.
	repository func(project string) bool
	// facts is the project of a run as the config holds it. It is nil, and so every project has no facts, unless a test sets it.
	facts func(project string) model.Project
	// bare stops the harness from giving the facts a source when the test set none, so the project has no repository in its facts.
	bare bool
	// mutation is the command that the facts of the run hold as vars.mutation_command. It is nil, and so the vars hold none, unless a test sets it.
	mutation []string
	// skillLine is the skill-load line of the adapter of each login. It is nil, and so every login has the line "/fake-skills:<skill>", unless a test sets it.
	skillLine func(login, skill string) string
	// noSkillLine leaves Deps.SkillLine nil, as an engine built with no adapter table has it.
	noSkillLine bool
	// capsCost says whether the agent of a runner can cap its cost. It is nil, and so no runner can, unless a test sets it.
	capsCost func(runner string) bool
	// refuseGate is the refusal of a gate on this machine. It is nil, and so no gate is refused, unless a test sets it.
	refuseGate func(project string, program bool) error
	// slots resolves the slot class of a command call. It is nil, and so the build has no slot classes, unless a test sets it.
	slots func(project, cluster, class string) (SlotGrant, error)
	ticks chan time.Time
	// adapt feeds the controller of an adaptive agents queue: each value sent runs one step at that time. It is nil unless a test makes it, and the controller then waits for its real tick.
	adapt chan time.Time
	sleep time.Duration
	// draft is the limit of each draft of a hand-off that ends. A test sets it to shorten the limit.
	draft time.Duration
	// wall replaces the wall clock of the engine when a test sets it.
	wall func() time.Time
	// later is how far the wall clock of limitedHarness moved, in nanoseconds.
	later atomic.Int64
	// reading replaces the reading of the clock that the now builtin and the wait for a lost job read, when a test sets it.
	reading func() time.Time
	capWait time.Duration
	// overload replaces the first wait of the backoff after an overload when a test sets it.
	overload time.Duration
	// lostPoll is the sleep between two looks for the proof of a lost gate job. It is a millisecond unless a test sets it.
	lostPoll time.Duration
	// jobStop is the longest wait for the end of an earlier run of a held build job. It is the real limit unless a test sets it.
	jobStop time.Duration
	// window is the longest that one turn of first_of waits. It is the default of the engine unless a test sets it.
	window time.Duration
	opts   Options
}

// defaultFlow is the workflow file of a harness that a test does not replace: one agent step.
const defaultFlow = "def main(item):\n    agent(name = \"work\", prompt = \"prompts/work.md\", model = \"m\")\n"

// defaultFlowName is the name of the default workflow file, which sits beside the state folder of the harness.
const defaultFlowName = "workflow.star"

// waitFlow is a workflow file with one agent step, then a question for the owner. A run of it waits for beehest answer after its agent ends.
const waitFlow = "def main(item):\n    agent(name = \"work\", prompt = \"prompts/work.md\", model = \"m\")\n    wait(name = \"ask\", question = \"What now?\")\n"

// flowIs replaces the default workflow file of the harness. Call it before the first run.
func (h *harness) flowIs(t *testing.T, text string) {
	t.Helper()

	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(h.opts.StateDir), defaultFlowName), []byte(text), 0o600))
}

// Run walks the default workflow file of the harness. It is a helper of the tests: the production engine runs only a file named by the caller.
func (e *Engine) Run(item, project string) (ItemResult, error) {
	return e.RunFile(item, project, filepath.Join(filepath.Dir(e.dir), defaultFlowName), modeOff())
}

func newHarness(t *testing.T) *harness {
	t.Helper()

	tree, _ := gitTree(t)
	folder, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err, "the temp folder of the OS can be a link, and the engine holds the real path of its state folder")
	require.NoError(t, os.MkdirAll(filepath.Join(folder, "prompts"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(folder, defaultFlowName), []byte(defaultFlow), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(folder, "prompts", "work.md"), []byte("Work on the item.\n"), 0o600))

	life := &fakeLifecycle{failing: map[string]bool{}}
	wake := newWakeups()

	h := &harness{
		wake:     wake,
		agents:   &fakeAgents{perLogin: map[string]int{}},
		gate:     &fakeGate{results: []GateResult{{Passed: true}}},
		logins:   fakeLogins{login: testLogin},
		life:     life,
		forge:    &fakeForge{life: life, state: review.Standing{Number: testPull}},
		trees:    &fakeTrees{dir: tree},
		beats:    &fakeBeats{},
		commands: &fakeCommands{wake: wake},
		items:    &fakeItems{fields: map[string]string{"id": testItem, "title": "a title", "body": "a body"}},
		ticks:    make(chan time.Time),
		opts: Options{
			StateDir:      filepath.Join(folder, "state"),
			Version:       testVersion,
			MaxConcurrent: 2, MaxReviewConcurrent: 2, MaxWaiting: 2,
			Env:     map[string]string{},
			Modules: []step.Module{StepModule()},
		},
	}
	h.migrate(t)

	return h
}

func (h *harness) deps() Deps {
	deps := Deps{
		Agents: h.agents, Gate: h.gate, GateAt: gatesAt(h.gate), Logins: h.logins, Lifecycle: h.life, Forge: h.forge, Trees: h.trees, Beats: h.beats, Commands: h.commands, Rounds: fakeRounds{commands: h.commands}, Items: h.items, Writer: h.writer, Reader: h.reader, ReaderTrackers: h.readers,
		Kept:  []error{errFake},
		Clock: clock{Takeover: cmp.Or(h.takeover, time.Millisecond), GiveUp: h.giveUp, Tick: h.ticks, After: h.after, Adapt: h.adapt, Poll: storePoll, Settle: cmp.Or(h.sleep, time.Millisecond), Queued: cmp.Or(h.sleep, time.Millisecond), Watch: cmp.Or(h.sleep, time.Millisecond), CommentsFirst: cmp.Or(h.sleep, time.Millisecond), CommentsCap: cmp.Or(h.sleep, time.Millisecond), Draft: h.draft, Wall: h.wall, Reading: h.reading, CapWait: cmp.Or(h.capWait, time.Millisecond), Overload: cmp.Or(h.overload, time.Millisecond), LostPoll: cmp.Or(h.lostPoll, time.Millisecond), JobStop: h.jobStop, Window: h.window},
	}
	if h.rounds != nil {
		deps.Rounds = h.rounds
	}

	if h.noForge {
		deps.Forge = nil
	}

	if h.merge != nil {
		deps.Merge = h.merge
	}

	if h.batch != nil {
		deps.Batch = h.batch
	}

	deps.Preflight = h.preflight
	deps.Hosts = h.hosts
	deps.Queue = h.queue
	deps.Poll = h.poll
	deps.GateStatus = h.gateStatus

	if h.others != nil {
		deps.Others = h.others
	}

	if h.kept != nil {
		deps.KeptTrees = h.kept
	}

	deps.Repository = h.repository
	deps.Facts = h.factsWithMutation()
	deps.RefuseGate = h.refuseGate
	deps.Slots = h.slots
	deps.CapsCost = h.capsCost
	deps.SkillLine = h.skillLine

	if deps.SkillLine == nil && !h.noSkillLine {
		deps.SkillLine = func(_, skill string) string { return "/fake-skills:" + skill }
	}

	if h.picker != nil {
		deps.Logins = h.picker
	}

	return deps
}

// tick runs one status tick and returns when it has finished. The second send is taken only after the first tick ended.
func (h *harness) tick(t *testing.T) {
	t.Helper()

	for range 2 {
		h.ticks <- time.Time{}
	}
}

// ticksPerTrust is how many ticks of the rig fit in the time that the timer of a trust waits.
const ticksPerTrust = 4

// after is the timer of a trust in the rig: it runs f after d, and it ticks each time a quarter of d passes, so a run that outlasts the trust keeps its claim, as the ticker of the product does.
// A test that moves the timer by hand ends before the first quarter, or installs a timer of its own.
func (h *harness) after(d time.Duration, f func()) func() {
	lapse := time.AfterFunc(d, f)
	stopped := make(chan struct{})

	go h.tickEach(max(d/ticksPerTrust, time.Second), stopped)

	return sync.OnceFunc(func() {
		lapse.Stop()
		close(stopped)
	})
}

// tickEach sends a tick after each wait of every, until stopped closes.
func (h *harness) tickEach(every time.Duration, stopped <-chan struct{}) {
	for {
		select {
		case <-time.After(every):
		case <-stopped:
			return
		}

		select {
		case h.ticks <- time.Time{}:
		case <-stopped:
			return
		}
	}
}

// migratedDatabase is the database file of a new state folder after the migrations of the workflow store, built once for the test process.
// The migrations parse and run many SQL statements, which costs more than the rest of a test under the race detector.
var migratedDatabase = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "flow-template-")
	if err != nil {
		return nil, err
	}

	defer os.RemoveAll(dir)

	opts := Options{StateDir: filepath.Join(dir, "state"), Version: testVersion, MaxConcurrent: minMaxConcurrent, MaxReviewConcurrent: minMaxConcurrent, Env: map[string]string{}, Modules: []step.Module{StepModule()}}

	engine, err := NewEngine(context.Background(), opts, Deps{})
	if err != nil {
		return nil, err
	}

	if err = engine.Shutdown(context.Background()); err != nil {
		return nil, err
	}

	return os.ReadFile(filepath.Join(opts.StateDir, databaseFile))
})

// migrate gives the state folder of the harness a copy of the migrated database, so the engine or the client of any test over the harness opens a store that has its migrations.
// The migrations cost more CPU than the rest of a test under the race detector. A test of the first open, which makes the folder and the database itself, calls fresh.
func (h *harness) migrate(t *testing.T) {
	t.Helper()

	text, err := migratedDatabase()
	require.NoError(t, err)
	require.NoError(t, config.EnsureStateDir(h.opts.StateDir))
	require.NoError(t, os.WriteFile(filepath.Join(h.opts.StateDir, databaseFile), text, privateMode))
}

// fresh removes the state folder, so the next open creates the folder and the database itself, for a test of the files that the first open makes.
func (h *harness) fresh(t *testing.T) {
	t.Helper()

	require.NoError(t, os.RemoveAll(h.opts.StateDir))
}

// listenTo limits the engines that the harness builds to the workers of the named queues, so no worker polls a queue that the test never uses.
// A queue that the test uses and the call leaves out never runs its jobs.
func (h *harness) listenTo(names ...string) {
	h.listen = names
}

// listenedBy is the set of queues that the engine runs workers for.
func listenedBy(engine *Engine) []string {
	return dbos.ListenedQueues(engine.ctx)
}

// agentQueues are the queues of the agent steps, the only queues that a flow of agent steps and no gate uses.
func agentQueues() []string {
	return []string{queueName, reviewsQueueName}
}

// gatedQueues are the queues of a flow that runs agent steps, gates and commands over a harness whose hosts give one slot for each class.
func gatedQueues() []string {
	return append(agentQueues(), exclusiveQueueName,
		slotQueueName(model.GateClass, 1), slotQueueName(model.DefaultClass, 1), slotQueueName("mutation", 1))
}

// engine builds and launches an engine over the harness. The cleanup shuts it down.
func (h *harness) engine(t *testing.T) *Engine {
	t.Helper()

	return h.engineWith(t, func(*Engine) {})
}

// engineWith is engine with a change that runs on the built engine before Launch. Nothing reads the engine before Launch, so a field the change sets has no reader to race with.
func (h *harness) engineWith(t *testing.T, change func(*Engine)) *Engine {
	t.Helper()

	engine, err := NewEngine(t.Context(), h.opts, h.deps())
	require.NoError(t, err)

	change(engine)

	if h.listen != nil {
		dbos.ListenQueues(engine.ctx, h.listen...)
	}

	require.NoError(t, engine.Launch())
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })

	return engine
}

// opened builds and opens an engine over the harness without launching it, so that the test registers its own workflows and then launches. The cleanup shuts it down.
// engine and engineWith differ: they launch the engine with the workflows of the flow.
func (h *harness) opened(t *testing.T) *Engine {
	t.Helper()

	opts := h.opts
	state, err := openStore(opts)
	require.NoError(t, err)

	held, err := claimFolder(state.dir, applicationVersion(opts.Version), EngineInfo{Mode: ModeRun})
	require.NoError(t, err)

	engine := newEngine(opts, h.deps(), state, held, moduleRegistry(t))
	require.NoError(t, engine.open(t.Context(), opts, state))
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })

	return engine
}

// client opens a client over the harness state folder with the given build version.
func (h *harness) client(t *testing.T, version string) *Client {
	t.Helper()

	opts := h.opts
	opts.Version = version

	give := ReleaseDeps{Lifecycle: h.life, Beats: h.beats, Trees: h.trees, Clock: clock{Release: time.Second}}
	if h.merge != nil {
		give.Merge = h.merge
	}

	client, err := OpenClient(t.Context(), opts, give)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.Close()) })

	return client
}

// runRef names the run that a wait watches. A nil runRef watches no run.
type runRef struct {
	ctx  context.Context
	flow dbos.Client
	id   string
	// version is the build of the watcher. An open run of another build waits for a move to this build, not for a message.
	version string
	// dir is the state folder, which holds probe.lock.
	dir string
	// inbox holds the messages that were sent to the run.
	inbox *inbox.Store
	// called is set by a wait whose channel brings the return of the call that runs the run. The call reads the end of the run after the store holds it, so an end of the run is not a stall of such a wait.
	called bool
}

// runOfEngine is the test run of an engine.
func runOfEngine(t *testing.T, engine *Engine) *runRef {
	t.Helper()

	return &runRef{ctx: t.Context(), flow: engine.ctx, id: testRun, version: engine.version, dir: engine.dir, inbox: engine.inbox}
}

// runOfClient is the test run as a client reads it.
func runOfClient(t *testing.T, client *Client) *runRef {
	t.Helper()

	return &runRef{ctx: t.Context(), flow: client.flow, id: testRun, version: client.version, dir: client.dir, inbox: client.inbox}
}

// messagePending says whether the inbox holds a message that the open wait of the run takes at its next look, so the run is not parked.
func (r *runRef) messagePending() (bool, error) {
	steps, err := dbos.GetWorkflowSteps(r.flow, r.id, dbos.WithStepsLoadOutput(true))
	if err != nil {
		return false, err
	}

	topic := answerTopic
	if window, waits := receivingOf(steps); waits {
		topic = window.Topic
	}

	_, found, err := r.inbox.Oldest(r.ctx, r.id, []string{topic}, takenBy(r.id, steps))

	return found, err
}

// takenBy is the numbers of the messages that the recorded takes of the run hold.
func takenBy(run string, steps []dbos.StepInfo) map[int64]bool {
	taken := map[int64]bool{}

	for _, step := range steps {
		var one takenMessage

		text, isText := step.Output.(string)
		if isText && step.StepName == takeStep && json.Unmarshal([]byte(text), &one) == nil && one.Run == run && !one.TimedOut {
			taken[one.Seq] = true
		}
	}

	return taken
}

// messageKept says whether the inbox holds a message to the run, taken or not. A run that a rewind reopened can take the message at once.
func (r *runRef) messageKept() (bool, error) {
	held, err := r.inbox.Runs(r.ctx)

	return slices.ContainsFunc(held, func(one inbox.Held) bool { return one.Run == r.id }), err
}

// stalled says why the run can no longer bring the awaited fact, or returns "". The run has ended with no call that still reads its end, or it parks in a receive or a sleep that wakes after the bound of the wait. It reads under probe.lock and returns "" while another holder has it: a move holds it from its cancel to its rewind.
func (r *runRef) stalled(bound time.Time) string {
	probe := lockFile(r.dir, probeLockName)

	taken, err := probe.TryLock()
	if err != nil {
		return fmt.Sprintf("the probe lock of the run %s cannot be taken: %v", r.id, err)
	}

	if !taken {
		return ""
	}

	why := r.stalledHeld(bound)
	if err := probe.Unlock(); err != nil {
		return fmt.Sprintf("the probe lock of the run %s cannot be freed: %v", r.id, err)
	}

	return why
}

// stalledHeld is stalled while the caller holds probe.lock. An open run of another build is not parked: it takes no message until a move puts it on this build. A queued run is not parked either: no engine runs it yet, and its records are of the attempt before.
func (r *runRef) stalledHeld(bound time.Time) string {
	rows, err := dbos.ListWorkflows(r.flow, dbos.WithFilterWorkflowIDs(r.id))
	if err != nil {
		return fmt.Sprintf("the status of the run %s cannot be read: %v", r.id, err)
	}

	if len(rows) != 1 {
		return ""
	}

	if slices.Contains(endedStatuses, rows[0].Status) {
		if r.called {
			return ""
		}

		return howItEnded(rows[0])
	}

	if rows[0].ApplicationVersion != r.version || rows[0].Status == dbos.WorkflowStatusEnqueued {
		return ""
	}

	return r.parked(bound)
}

// howItEnded says how the run of the row ended: its status, and its recorded error when it has one. The store of a test goes away with the test, so the error is lost if no one prints it.
func howItEnded(row dbos.WorkflowStatus) string {
	end := fmt.Sprintf("the run %s ended with status %s", row.ID, row.Status)
	if row.Error == nil {
		return end
	}

	return fmt.Sprintf("%s and the error %q", end, row.Error)
}

// endedStatuses are the statuses of a run that has ended.
var endedStatuses = []dbos.WorkflowStatusType{dbos.WorkflowStatusSuccess, dbos.WorkflowStatusError, dbos.WorkflowStatusCancelled, dbos.WorkflowStatusMaxRecoveryAttemptsExceeded}

// parked says that the run waits for a message or sleeps until a time after the bound, or returns "". A take from the inbox records nothing until it ends, so a run that waits has the end of its wait as its last record. A run with a message that the wait takes is not parked.
func (r *runRef) parked(bound time.Time) string {
	pending, err := r.messagePending()
	if err != nil {
		return fmt.Sprintf("the messages of the run %s cannot be read: %v", r.id, err)
	}

	if pending {
		return ""
	}

	steps, err := dbos.GetWorkflowSteps(r.flow, r.id, dbos.WithStepsLoadOutput(true))
	if err != nil {
		return fmt.Sprintf("the steps of the run %s cannot be read: %v", r.id, err)
	}

	last, wake := openWaitOf(steps)
	if !wake.After(bound) {
		return ""
	}

	return fmt.Sprintf("the run %s waits in step %d until %s, which is after the bound %s of the wait", r.id, last.StepID, wake.Format(time.RFC3339), bound.Format(time.RFC3339))
}

// openWaitOf returns the last record of a run that says when its open wait or sleep ends, with that time. The time is zero for a run that is in neither, or in a wait with no deadline.
// A wait shows who it asks after it records its deadline, so the events at the end of the records do not count.
func openWaitOf(steps []dbos.StepInfo) (dbos.StepInfo, time.Time) {
	last, found := lastButEvents(steps)
	if !found {
		return dbos.StepInfo{}, time.Time{}
	}

	if window, waits := receivingOf(steps); waits {
		return last, window.Until
	}

	if last.StepName != deadlineStep && last.StepName != sleepStep {
		return dbos.StepInfo{}, time.Time{}
	}

	wake, _ := windowEnd(last.Output)

	return last, wake
}

// lastButEvents returns the last record of a run that is not the write of an event.
func lastButEvents(steps []dbos.StepInfo) (dbos.StepInfo, bool) {
	for _, step := range slices.Backward(steps) {
		if step.StepName != setEventStep {
			return step, true
		}
	}

	return dbos.StepInfo{}, false
}

// windowEnd reads the end of a wait or of a sleep from the output of its step: Unix milliseconds.
func windowEnd(output any) (time.Time, bool) {
	text, isText := output.(string)
	if !isText {
		return time.Time{}, false
	}

	ms, err := strconv.ParseInt(text, 10, 64)

	return time.UnixMilli(ms), err == nil
}

// waiting is one wait of a test: a fact that arrives on ch or that read finds, and the run under test that must be able to bring it.
type waiting[T any] struct {
	what string
	run  *runRef
	// ch, in a wait that has a run, brings the return of the call that runs the run.
	ch   <-chan T
	read func() (value T, found bool, err error)
	last func() string
	// wake is the broadcast of the harness that a fake fires when a fact of this wait may have come. A nil wake never fires, and the wait reads on its tick only.
	wake *wakeups
	// settling, when set, says whether the fact is known to be on its way. The tick then reads only while it says true, and a firing of wake reads at any time.
	settling func() bool
	// steps, when set, is the count of the steps of the run under test, in place of the steps that run records.
	steps func() (int, error)
	// stall, when set, says why the run under test cannot bring the fact before the bound, or "", in place of the look at run.
	stall func(bound time.Time) string
}

// wakeups is the one broadcast of a harness. A fake fires it when a fact of a wait may have come, and each wait that holds it reads once after each firing.
type wakeups struct {
	mu     sync.Mutex
	coming chan struct{}
	fired  int
}

func newWakeups() *wakeups { return &wakeups{coming: make(chan struct{})} }

// fire wakes every wait that took next before now. A nil wakeups fires nothing.
func (w *wakeups) fire() {
	if w == nil {
		return
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	close(w.coming)
	w.coming = make(chan struct{})
	w.fired++
}

// count is the number of firings so far. A nil wakeups has none.
func (w *wakeups) count() int {
	if w == nil {
		return 0
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	return w.fired
}

// next returns the channel that the next firing closes. A nil wakeups returns a nil channel, which blocks for ever.
func (w *wakeups) next() <-chan struct{} {
	if w == nil {
		return nil
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	return w.coming
}

// found reads the fact once without blocking.
func (w waiting[T]) found(t waitT) (T, bool) {
	t.Helper()

	select {
	case value := <-w.ch:
		return value, true
	default:
	}

	if w.read == nil {
		return *new(T), false
	}

	value, ok, err := w.read()
	if err != nil {
		t.Fatalf("waiting for %s: %v", w.what, err)
	}

	return value, ok
}

// stallLook reads the run of a wait at most every stallEvery, and confirms a stall only when two reads in a row see it.
type stallLook struct {
	checked time.Time
	stalls  int
	// lastRead is the time of the last read of the fact of the wait. A settling wait that is not settling reads again when stallEvery has passed since.
	lastRead time.Time
}

// stallEvery is the interval at which a wait reads the run under test to see a stall, and at which a settling wait that is not settling reads its fact. Each read of a run lists the steps, the messages and the status of the run.
const stallEvery = time.Second

// confirmed returns why the run is stalled, or "" when it is not, when check is nil because no run is watched, or when the stall is not yet confirmed.
func (s *stallLook) confirmed(check func(bound time.Time) string, bound time.Time) string {
	if check == nil || time.Since(s.checked) < stallEvery {
		return ""
	}

	s.checked = time.Now()

	why := check(bound)
	if why == "" {
		s.stalls = 0

		return ""
	}

	if s.stalls++; s.stalls < 2 {
		return ""
	}

	return why
}

// waitOn is the one wait of the flow tests. It fails at once, and names the run, when the run under test parks past the bound, or ends with no ch to bring the fact.
// The wait reads the fact once at the start, once after each firing of the wake of the wait, and once every runCheckEvery unless the wait is settling.
// The bound of eventTimeout is a guard against a real hang. A run that records no step in one window fails the wait, so a run that works slowly on a loaded host is not a hang. A run that records steps without end fails it after waitCapWindows windows.
func waitOn[T any](t *testing.T, w waiting[T]) T {
	t.Helper()

	return waitOnFor(t, w, eventTimeout)
}

// stepsDone is the count of the steps that the run has recorded.
func (r *runRef) stepsDone() (int, error) {
	steps, err := dbos.GetWorkflowSteps(r.flow, r.id)

	return len(steps), err
}

// advanced reads the count of steps of the run under test and says whether it is above seen. A wait with no run and no count never advances.
func (w waiting[T]) advanced(seen int) (int, bool, error) {
	count := w.steps
	if count == nil && w.run != nil {
		count = w.run.stepsDone
	}

	if count == nil {
		return seen, false, nil
	}

	now, err := count()

	return max(now, seen), now > seen, err
}

// stallCheck is the check that says why the run under test cannot bring the fact before a bound. It is nil for a wait that watches no run.
func (w waiting[T]) stallCheck() func(bound time.Time) string {
	if w.stall == nil && w.run != nil {
		run := *w.run
		run.called = w.ch != nil

		return run.stalled
	}

	return w.stall
}

// waitT is what a wait needs of a test: a *testing.T, or a recorder that a test of the wait reads the failure from.
type waitT interface {
	Helper()
	Fatalf(format string, args ...any)
}

// waitCapWindows is the most windows of the hang guard that a wait lasts, whatever the run records. A run that records a step in each window keeps the wait open, and this cap ends it.
const waitCapWindows = 3

// hangGuard is the state of the hang guard of a wait: the window, the count of steps that the run had when the last window began, and the windows that have ended.
type hangGuard struct {
	window  time.Duration
	steps   int
	windows int
}

// startHangGuard reads the count of steps of the run when the wait begins. A count that cannot be read is 0, and the end of the first window reads it again and fails the wait if the read still fails.
func (w waiting[T]) startHangGuard(window time.Duration) hangGuard {
	steps := 0
	if count, _, err := w.advanced(0); err == nil {
		steps = count
	}

	return hangGuard{window: window, steps: steps}
}

// guardFired ends the wait when the run recorded no new step in the window that ended, or when the cap of windows is reached. Otherwise it keeps the count for the next window.
func (w waiting[T]) guardFired(t waitT, g *hangGuard) {
	t.Helper()

	count, moved, err := w.advanced(g.steps)
	if err != nil {
		t.Fatalf("waited %s for %s, and the steps of the run cannot be read: %v%s", time.Duration(g.windows+1)*g.window, w.what, err, w.guardText())
	}

	if !moved {
		t.Fatalf("waited %s for %s, and the run recorded no new step in the last %s; it has %d%s", time.Duration(g.windows+1)*g.window, w.what, g.window, count, w.guardText())
	}

	if g.windows++; g.windows >= waitCapWindows {
		t.Fatalf("waited %s for %s, and the run still records steps (%d): the wait ends after %d windows%s", time.Duration(g.windows)*g.window, w.what, count, waitCapWindows, w.guardText())
	}

	g.steps = count
}

// guardText is the end of the failure text of the guard. A wait whose call has not returned does not fail on the end of the run, so the text says how the run ended.
func (w waiting[T]) guardText() string {
	if w.run == nil || w.ch == nil {
		return w.lastText()
	}

	rows, err := dbos.ListWorkflows(w.run.flow, dbos.WithFilterWorkflowIDs(w.run.id))
	if err != nil || len(rows) != 1 || !slices.Contains(endedStatuses, rows[0].Status) {
		return w.lastText()
	}

	return "; " + howItEnded(rows[0]) + w.lastText()
}

// waitOnFor is waitOn with the hang guard of the given window. The wait ends at the guard in the first window in which the run records no step after the count that it had when the wait began,
// and ends at the guard after waitCapWindows windows whatever the run records.
func waitOnFor[T any](t waitT, w waiting[T], window time.Duration) T {
	t.Helper()

	look := stallLook{checked: time.Now()}
	tick, stop := w.guardTick()

	defer stop()

	bound := time.Now().Add(window)
	guard := time.NewTimer(window)

	defer guard.Stop()

	hang := w.startHangGuard(window)
	reading := true

	for {
		// The wake is taken before the read, so a firing between the read and the select is not lost.
		woken := w.wake.next()

		if value, ok := w.foundOrFailed(t, &look, bound, reading); ok {
			return value
		}

		select {
		case value := <-w.ch:
			return value
		case <-woken:
			reading = true
		case <-tick:
			reading = w.readsOnTick(&look)
		case <-guard.C:
			w.guardFired(t, &hang)
			bound = time.Now().Add(window)
			guard.Reset(window)
		}
	}
}

// guardTick is the tick of the guard of a fact that no firing announces, such as a step row, and the call that stops it. Only the channel of the fact wakes a wait with no read and no run.
func (w waiting[T]) guardTick() (<-chan time.Time, func()) {
	if w.read == nil && w.stallCheck() == nil {
		return nil, func() {}
	}

	ticker := time.NewTicker(runCheckEvery)

	return ticker.C, ticker.Stop
}

// readsOnTick says whether a tick of the guard reads the fact. A wait that is not settling reads on every tick. A settling wait reads on every tick while it settles, and once every stallEvery when it does not, so a fact that shows after a firing that found nothing is still found.
func (w waiting[T]) readsOnTick(look *stallLook) bool {
	return w.settling == nil || w.settling() || time.Since(look.lastRead) >= stallEvery
}

// foundOrFailed reads the fact once when reading is true. When the fact is absent and the run is stalled, it fails the wait and names the run.
func (w waiting[T]) foundOrFailed(t waitT, look *stallLook, bound time.Time, reading bool) (T, bool) {
	t.Helper()

	if reading {
		look.lastRead = time.Now()

		if value, ok := w.found(t); ok {
			return value, true
		}
	}

	why := look.confirmed(w.stallCheck(), bound)
	if why == "" {
		return *new(T), false
	}

	// The fact is read after the stall is seen, so a fact written by the end of the run is not missed.
	if value, ok := w.found(t); ok {
		return value, true
	}

	t.Fatalf("%s, and %s is not there%s", why, w.what, w.lastText())

	return *new(T), false
}

// lastText is the text of last after a semicolon, or "" when the wait has no last.
func (w waiting[T]) lastText() string {
	if w.last == nil {
		return ""
	}

	return "; " + w.last()
}

// hang holds a fake that stands for a hung child until release fires. It is the hang that a test provokes, not a wait of a test, and a fake has no test to fail.
func hang[T any](release <-chan T) {
	<-release
}

// resultOfHandle waits for the result of the run of handle, which is the end of the run. The guard counts the steps of every run of the store flow. When the wait fails, the goroutine that reads the result ends with the shutdown of the engine in the cleanup of the test, which cancels the context of the handle.
func resultOfHandle[R any](t *testing.T, flow dbos.Client, handle dbos.WorkflowHandle[R]) (R, error) {
	t.Helper()

	got := waitOn(t, passWait(flow, handle))

	return got.result, got.err
}

// resultOfWatchedHandle waits as resultOfHandle does, for a test that has a run under test. The guard counts the steps of that run, and the wait fails at once when it parks past the bound.
func resultOfWatchedHandle[R any](t *testing.T, handle dbos.WorkflowHandle[R], run *runRef) (R, error) {
	t.Helper()

	wait := handleWait(handle)
	wait.run = run
	got := waitOn(t, wait)

	return got.result, got.err
}

// handleOutcome is what the handle of a run returns.
type handleOutcome[R any] struct {
	result R
	err    error
}

// handleWait is the wait for the result of a handle. It watches no run and counts no steps.
func handleWait[R any](handle dbos.WorkflowHandle[R]) waiting[handleOutcome[R]] {
	done := make(chan handleOutcome[R], 1)

	go func() {
		result, err := handle.GetResult(dbos.WithHandlePollingInterval(storePoll))
		done <- handleOutcome[R]{result: result, err: err}
	}()

	return waiting[handleOutcome[R]]{what: "the result of run " + handle.GetWorkflowID(), ch: done}
}

// passWait is handleWait with a guard that counts the steps of every run of the store: a pass of a round records no step while its children work.
func passWait[R any](flow dbos.Client, handle dbos.WorkflowHandle[R]) waiting[handleOutcome[R]] {
	wait := handleWait(handle)
	wait.steps = storeSteps(flow)

	return wait
}

// storeSteps is the count of steps of a wait whose guard counts the steps of every run of the store.
func storeSteps(flow dbos.Client) func() (int, error) {
	return func() (int, error) { return stepsOfStore(flow) }
}

// stepsOfStore is the count of the steps that all runs of the store have recorded.
func stepsOfStore(flow dbos.Client) (int, error) {
	rows, err := dbos.ListWorkflows(flow)
	if err != nil {
		return 0, err
	}

	total := 0

	for _, row := range rows {
		steps, err := dbos.GetWorkflowSteps(flow, row.ID)
		if err != nil {
			return 0, err
		}

		total += len(steps)
	}

	return total, nil
}

// receive waits for a value on ch, such as the outcome of a run.
func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()

	return waitOn(t, waiting[T]{what: "a value on a channel of the test", ch: ch})
}

// condition is the fact that check returns true. The test reads it with waitOn.
func condition(check func() bool) waiting[struct{}] {
	return waiting[struct{}]{what: "a condition of the test", read: func() (struct{}, bool, error) { return struct{}{}, check(), nil }}
}

// conditionOf is the fact that check returns true, for a test that has a run under test. The wait fails at once when the run ends or parks without the fact.
func conditionOf(run *runRef, check func() bool) waiting[struct{}] {
	fact := condition(check)
	fact.run = run

	return fact
}

// windowsEnded counts the takes of the run that have ended: each one is recorded when it ends. A test that expects no answer waits for a count and does not sleep.
func (r *runRef) windowsEnded() (int, error) {
	steps, err := dbos.GetWorkflowSteps(r.flow, r.id)
	if err != nil {
		return 0, err
	}

	return len(slices.DeleteFunc(steps, func(s dbos.StepInfo) bool { return s.StepName != takeStep })), nil
}

// windowsEndedBy is the fact that the run has ended at least count receive windows. The run must still be alive: the wait fails when the run ends or parks first.
func windowsEndedBy(run *runRef, count int) waiting[struct{}] {
	return waiting[struct{}]{what: fmt.Sprintf("%d receive windows of the run to end", count), run: run, read: func() (struct{}, bool, error) {
		ended, err := run.windowsEnded()

		return struct{}{}, ended >= count, err
	}}
}

// inASleep is the fact that the run has started a durable sleep. The sleep records its step when it starts, so a cancel sent after this lands inside the sleep and not in the step before it.
func inASleep(t *testing.T, engine *Engine) waiting[struct{}] {
	t.Helper()

	return waiting[struct{}]{what: "the run to start a durable sleep", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) {
		steps, err := dbos.GetWorkflowSteps(engine.ctx, testRun)

		return struct{}{}, err == nil && slices.ContainsFunc(steps, func(s dbos.StepInfo) bool { return s.StepName == "DBOS.sleep" }), nil
	}}
}

// ownerAsks is the fact that the open run shows its question. The last verdict is recorded before the run asks, so a wait on the verdict count alone can read the run in between.
func ownerAsks(t *testing.T, h *harness) waiting[struct{}] {
	t.Helper()

	client := h.client(t, testVersion)
	read := newStatusRead(client)
	h.announces.Store(true)

	// The announce of the question fires the wake. A run that a move resumed shows its question with no announce, so each tenth tick of the guard reads too.
	guards := 0
	settling := func() bool {
		guards++

		return guards%10 == 0
	}

	// A wait that fails reads the whole status once more, so its report shows the runs as they are, and the error of the last look for a question.
	var lookErr error

	last := func() string {
		read.next()

		if lookErr != nil {
			return fmt.Sprintf("%s; the last look for a question failed: %v", read.last(), lookErr)
		}

		return read.last()
	}

	return waiting[struct{}]{what: "the open run to show a question", run: runOfClient(t, client), last: last, wake: h.wake, settling: settling, read: func() (struct{}, bool, error) {
		var asks bool

		asks, lookErr = askingClient{client}.asks()
		if lookErr != nil || !asks {
			return struct{}{}, false, nil
		}

		infos := read.next()

		return struct{}{}, read.err == nil && len(infos) == 1 && infos[0].Question != "", nil
	}}
}

// statusRead reads the status of the runs and keeps the last result and the last error, so a wait that ends at its deadline can report them.
type statusRead struct {
	client *Client
	infos  []RunInfo
	err    error
}

func newStatusRead(client *Client) *statusRead { return &statusRead{client: client} }

// next reads the status once. On an error it keeps the error and returns the infos of the last good read.
func (s *statusRead) next() []RunInfo {
	infos, err := s.client.Status()
	s.err = err

	if err == nil {
		s.infos = infos
	}

	return s.infos
}

func (s *statusRead) last() string {
	return fmt.Sprintf("the last status read was %+v with error %v", s.infos, s.err)
}

// runInBackground runs an item on the engine and returns the channel that gets the outcome.
func runInBackground(engine *Engine, item string) <-chan runOutcome {
	done := make(chan runOutcome, 1)

	go func() {
		result, err := engine.Run(item, testProject)
		done <- runOutcome{result: result, err: err}
	}()

	return done
}

type runOutcome struct {
	result ItemResult
	err    error
}

// fakeForge answers every read with state, or fails with err. It records the items it was asked about.
type fakeForge struct {
	mu    sync.Mutex
	life  *fakeLifecycle
	state review.Standing
	err   error
	asked []string
	// heads is the head of the pull request of each item that has its own. An item that is not in it gets the head of state.
	heads map[string]string
	// failFrom, when above zero, makes the read of that number and every later read fail with errFake.
	failFrom int
	// closing is the closing issues that each read of ClosingIssues gives, in order; the last repeats. closingReads counts the reads.
	closing      [][]int
	closingReads int
	// closingFar adds, to each read of closing, the issues of other repositories (full references) at the same position; the last repeats. A read past the end of closingFar adds none.
	closingFar [][]model.IssueRef
	// closingOf, for an item that is in it, gives the closing issues of the item at each read of that item, in order; the last repeats. It wins over closing.
	closingOf    map[string][][]int
	closingItems map[string]int
	closingErr   error // fails every read after the first closingOK reads
	closingOK    int
	noPullAfter  int
	noPull       bool // reports no pull request after the first noPullAfter reads
	// notes holds each Comment call as project|item|key|text. writeErr fails it.
	notes  []string
	opened []string // each Open call as project|item|title|body|issue|base|parent
	// onCreate runs with the item when the first Open call of that item creates its pull request, as the forge makes it: a draft.
	onCreate func(item string)
	writeErr error
	// failPR makes a Comment call on a pull request by its number record the call and fail with errFake, and no other write fails.
	failPR bool
	// reviewed holds each Review call as project|item|key|head|event|text. reviewErr fails it.
	reviewed  []string
	reviewErr error
	// pushed holds each Push call as project|item|branch|head|expect. pushErr fails it.
	pushed  []string
	pushErr error
	// workflows is the count of active workflows. runsOf is the runs of each branch. runsErr fails Runs. runsAsked holds the project of each call of Runs.
	// runsRead, runsCancelled and runsRerun hold each branch that was read and each run that was canceled or rerun.
	workflows     int
	runsOf        map[string][]model.WorkflowRun
	runsAt        func(branch string) []model.WorkflowRun // when set, answers the runs of a branch at the time of the read, in place of runsOf
	runsErr       error
	rerunErr      error // fails each rerun
	runsAsked     []string
	runsFail      string            // the branch whose run list fails
	onRunsFail    func()            // when set, runs as the run list fails
	tipsNow       map[string]string // the commit at the tip of a branch. A branch that is not named is at the tip that the last run list asked for.
	tipsAsked     map[string]string
	runsRead      []string
	runsCancelled []int64
	runsRerun     []int64
	// pushedTags holds each PushTag call as project|item|tag|head. pushTagErr fails it.
	pushedTags []string
	pushTagErr error

	// fetched holds each FetchPull call as project|item|pr. fetchHead is the head that it returns, and fetchErr fails it.
	fetched   []string
	fetchHead string
	fetchErr  error
	// history is what History answers; historyErr fails it. historyAsked holds each History call as project|item.
	history      []model.PriorPull
	historyOf    map[string][]model.PriorPull // the answer for an item that it names. Any other item gets history.
	historyErr   error
	historyAsked []string
	// feedback is what Feedback answers; feedbackErr fails it. feedbackAsked holds each Feedback call as project|item|pr.
	feedback      PullFeedback
	feedbackErr   error
	feedbackAsked []string
	// checks is what Checks answers; checksErr fails it. checksAsked holds each Checks call as project|item|pr.
	checks      PullChecks
	checksSeq   []PullChecks  // the answers of the next calls, in order, before checks answers
	checksHead  func() string // when set, the head of an answer that has none
	checksErr   error
	checksAsked []string
	// resolved holds each ResolveThread call as project|item|pr|thread. resolveErr fails it. resolveChanged is what it answers as changed, and resolveNumber as the number.
	resolved       []string
	resolveErr     error
	resolveChanged bool
	resolveNumber  int
	// pullTitle and pullBody are the text on the pull request that Edit reads and writes. editNumber is its number. editErr fails Edit before it reads.
	// editTitleErr fails Edit after it wrote the body and before it writes the title.
	// editAsked holds each Edit request. editWrites holds each write of Edit as title|body|text.
	pullTitle, pullBody string
	editNumber          int
	editErr             error
	editTitleErr        error
	editAsked           []EditRequest
	editWrites          []string
	// tagLabels and tagMilestone are the labels and the milestone that Tag reads and writes. tagNumber is the number that it answers with. tagErr fails Tag before it reads.
	// tagLateErr fails Tag after it wrote the labels to add and before it removes any. tagAsked holds each Tag request. tagWrites holds each write of Tag as add|names, remove|names or milestone|title.
	tagLabels    []string
	tagMilestone string
	tagNumber    int
	tagErr       error
	tagLateErr   error
	tagAsked     []TagRequest
	tagWrites    []string
	// talk holds the conversation comments of each item number, in the order they were written. talkErr fails every read of them, and talkReads counts the reads.
	talk      map[int][]model.Comment
	talkErr   error
	talkReads int
	// talkAt holds the moment of each read of the conversation comments.
	talkAt []time.Time
	nextID int64
	// runner is the login that Login gives. It is testRunner when empty. A set loginErr fails Login.
	runner   string
	loginErr error
}

// talkRead is the number of reads of the conversation comments so far.
func (f *fakeForge) talkRead() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.talkReads
}

// failTalk makes every later read of the conversation comments return err. A nil err makes the reads work again.
func (f *fakeForge) failTalk(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.talkErr = err
}

// testRunner is the login that the fake forge posts as.
const testRunner = "beehest-bot"

// Comments gives the conversation of the item number. A set talkErr fails the read.
func (f *fakeForge) Comments(_ context.Context, _ string, number int) ([]model.Comment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.talkReads++
	f.talkAt = append(f.talkAt, time.Now())

	return slices.Clone(f.talk[number]), f.talkErr
}

// Login gives the login that the fake forge posts as.
func (f *fakeForge) Login(context.Context, string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.loginErr != nil {
		return "", f.loginErr
	}

	return cmp.Or(f.runner, testRunner), nil
}

// say adds a comment of login to the conversation of the item number, and returns the id that the forge gave it.
func (f *fakeForge) say(number int, login, text string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.talk == nil {
		f.talk = map[int][]model.Comment{}
	}

	f.nextID++
	f.talk[number] = append(f.talk[number], model.Comment{ID: f.nextID, User: model.Account{Login: login}, Body: text})

	return f.nextID
}

// errEditMoved is the error of Edit for a text that is neither the expected text nor the new text.
var errEditMoved = errors.New("the text changed since the workflow read it")

// editMoved is true when the call expects a text and the pull request has neither that text nor the new one.
func editMoved(current, want, expect string) bool {
	return want != "" && expect != "" && !SameText(current, want) && !SameText(current, expect)
}

// editWrite writes want into current unless the part is left alone or has the text already. It returns the text it replaced, empty when it wrote nothing.
func (f *fakeForge) editWrite(kind string, current *string, want string) string {
	if want == "" || SameText(*current, want) {
		return ""
	}

	before := *current
	*current = want
	f.editWrites = append(f.editWrites, kind+"|"+want)

	return before
}

// Edit records the request, then reads and writes pullTitle and pullBody as the forge of the commands does: a text that is the same writes nothing and a text that moved is refused.
func (f *fakeForge) Edit(_ context.Context, _, _ string, req EditRequest) (EditResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.editAsked = append(f.editAsked, req)

	if f.editErr != nil {
		return EditResult{}, f.editErr
	}

	if editMoved(f.pullBody, req.Body, req.ExpectBody) || editMoved(f.pullTitle, req.Title, req.ExpectTitle) {
		return EditResult{Number: f.editNumber, Title: f.pullTitle, Body: f.pullBody}, errEditMoved
	}

	before := len(f.editWrites)
	out := EditResult{Number: f.editNumber}
	out.OldBody = f.editWrite("body", &f.pullBody, req.Body)

	if f.editTitleErr != nil {
		out.Changed, out.Body, out.Title = len(f.editWrites) > before, f.pullBody, f.pullTitle

		return out, f.editTitleErr
	}

	out.OldTitle = f.editWrite("title", &f.pullTitle, req.Title)
	out.Changed = len(f.editWrites) > before

	if req.Body != "" {
		out.Body = f.pullBody
	}

	if req.Title != "" {
		out.Title = f.pullTitle
	}

	return out, nil
}

// Tag records the request, then reads and writes tagLabels and tagMilestone as the forge of the commands does: a label that is on, or a milestone that is set, writes nothing.
func (f *fakeForge) Tag(_ context.Context, _, _ string, req TagRequest) (TagResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.tagAsked = append(f.tagAsked, req)

	if f.tagErr != nil {
		return TagResult{}, f.tagErr
	}

	out := TagResult{Number: f.tagNumber, OldMilestone: ""}

	for _, name := range req.Add {
		if !slices.Contains(f.tagLabels, name) {
			out.Added = append(out.Added, name)
		}
	}

	if len(out.Added) > 0 {
		f.tagLabels = append(f.tagLabels, out.Added...)
		f.tagWrites = append(f.tagWrites, "add|"+strings.Join(out.Added, ","))
		out.Changed = true
	}

	out.Labels, out.Milestone = slices.Clone(f.tagLabels), f.tagMilestone

	if f.tagLateErr != nil {
		return out, f.tagLateErr
	}

	return f.tagRest(req, out), nil
}

// tagRest removes the labels of the request that are on and sets the milestone when it differs, and returns the result with those writes.
func (f *fakeForge) tagRest(req TagRequest, out TagResult) TagResult {
	for _, name := range req.Remove {
		if slices.Contains(f.tagLabels, name) {
			out.Removed = append(out.Removed, name)
		}
	}

	if len(out.Removed) > 0 {
		f.tagLabels = slices.DeleteFunc(f.tagLabels, func(name string) bool { return slices.Contains(out.Removed, name) })
		f.tagWrites = append(f.tagWrites, "remove|"+strings.Join(out.Removed, ","))
		out.Changed = true
	}

	if req.Milestone != "" && req.Milestone != f.tagMilestone {
		out.OldMilestone, f.tagMilestone = f.tagMilestone, req.Milestone
		f.tagWrites = append(f.tagWrites, "milestone|"+req.Milestone)
		out.Changed = true
	}

	out.Labels, out.Milestone = slices.Clone(f.tagLabels), f.tagMilestone

	return out
}

// Feedback records the call as project|item|pr and answers with feedback.
func (f *fakeForge) Feedback(_ context.Context, project, item string, pr int) (PullFeedback, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.feedbackAsked = append(f.feedbackAsked, fmt.Sprintf("%s|%s|%d", project, item, pr))

	return f.feedback, f.feedbackErr
}

// Checks records the call as project|item|pr and answers with checks.
func (f *fakeForge) Checks(_ context.Context, project, item string, pr int) (PullChecks, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.checksAsked = append(f.checksAsked, fmt.Sprintf("%s|%s|%d", project, item, pr))

	answer := f.checks
	if len(f.checksSeq) > 0 {
		answer, f.checksSeq = f.checksSeq[0], f.checksSeq[1:]
	}

	if answer.Head == "" && f.checksHead != nil {
		answer.Head = f.checksHead()
	}

	return answer, f.checksErr
}

// ResolveThread records the call as project|item|pr|thread and answers with resolveNumber and resolveChanged.
func (f *fakeForge) ResolveThread(_ context.Context, project, item string, pr int, thread string) (int, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	call := fmt.Sprintf("%s|%s|%d|%s", project, item, pr, thread)
	again := slices.Contains(f.resolved, call)
	f.resolved = append(f.resolved, call)

	if f.resolveErr != nil {
		return 0, false, f.resolveErr
	}

	return f.resolveNumber, f.resolveChanged && !again, nil
}

// Push records the call.
func (f *fakeForge) Push(_ context.Context, project, item, branch, head, expect string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.pushed = append(f.pushed, strings.Join([]string{project, item, branch, head, expect}, "|"))

	return f.pushErr
}

// FetchPull records the call and answers with fetchHead.
func (f *fakeForge) FetchPull(_ context.Context, project, item string, pr int) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.fetched = append(f.fetched, strings.Join([]string{project, item, strconv.Itoa(pr)}, "|"))

	return f.fetchHead, f.fetchErr
}

// PushTag records the call.
func (f *fakeForge) PushTag(_ context.Context, project, item, tag, head string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.pushedTags = append(f.pushedTags, strings.Join([]string{project, item, tag, head}, "|"))

	return f.pushTagErr
}

// History records the call and answers with history.
func (f *fakeForge) History(_ context.Context, project, item string) ([]model.PriorPull, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.historyAsked = append(f.historyAsked, project+"|"+item)

	if pulls, named := f.historyOf[item]; named {
		return pulls, f.historyErr
	}

	return f.history, f.historyErr
}

// Comment records the call and answers with the number of the standing.
func (f *fakeForge) Comment(_ context.Context, project, item string, pr int, key, text string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if pr > 0 {
		item = fmt.Sprintf("%s#pr%d", item, pr)
	}

	f.notes = append(f.notes, project+"|"+item+"|"+key+"|"+text)

	if pr > 0 && f.failPR {
		return 0, errFake
	}

	return f.state.Number, f.writeErr
}

// Review records the call as project|item|key|head|event|text and answers with the number of the standing.
func (f *fakeForge) Review(_ context.Context, project, item string, pr int, req ReviewRequest) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if pr > 0 {
		item = fmt.Sprintf("%s#pr%d", item, pr)
	}

	f.reviewed = append(f.reviewed, strings.Join([]string{project, item, req.Key, req.Head, string(req.Event), req.Text}, "|"))

	if f.reviewErr != nil {
		return 0, f.reviewErr
	}

	return f.state.Number, nil
}

// Open records the call as project|item|title|body|issue|base|parent. The first call creates the pull request and the later ones find it.
// A parent gives the stack S_1.
func (f *fakeForge) Open(_ context.Context, project, item string, req OpenRequest) (OpenResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.opened = append(f.opened, strings.Join([]string{project, item, req.Title, req.Body, req.Base, req.Parent}, "|"))

	out := OpenResult{Number: f.state.Number, Created: len(f.opened) == 1}

	prefix := project + "|" + item + "|"
	first := !slices.ContainsFunc(f.opened[:len(f.opened)-1], func(call string) bool { return strings.HasPrefix(call, prefix) })

	if first && f.onCreate != nil {
		f.onCreate(item)
	}

	if req.Parent != "" {
		out.Stack = "S_1"
	}

	return out, f.writeErr
}

func (f *fakeForge) Pull(_ context.Context, _, item string) (review.Standing, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.asked = append(f.asked, item)

	if f.failFrom > 0 && len(f.asked) >= f.failFrom {
		return review.Standing{}, errFake
	}

	standing := f.state
	if head, own := f.heads[item]; own {
		standing.Head = head
	}

	return standing, f.err
}

// ClosingIssues answers with the next of closing and then repeats the last. A set of nil is the empty set. noPull makes it report no pull request. closingErr fails every read.
func (f *fakeForge) ClosingIssues(_ context.Context, _, item string) ([]model.IssueRef, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.closingReads++

	if own, has := f.closingOf[item]; has {
		if f.closingItems == nil {
			f.closingItems = map[string]int{}
		}

		f.closingItems[item]++

		return ownRefs(own[min(f.closingItems[item], len(own))-1]), true, nil
	}

	if f.closingErr != nil && f.closingReads > f.closingOK {
		return nil, false, f.closingErr
	}

	gone := f.noPull && f.closingReads > f.noPullAfter

	if gone || len(f.closing) == 0 {
		return nil, !gone, nil
	}

	read := ownRefs(f.closing[min(f.closingReads, len(f.closing))-1])
	if len(f.closingFar) > 0 {
		read = append(read, f.closingFar[min(f.closingReads, len(f.closingFar))-1]...)
	}

	return read, true, nil
}

// ownRefs turns numbers into references of the own repository. A nil list stays nil.
func ownRefs(numbers []int) []model.IssueRef {
	var refs []model.IssueRef
	for _, number := range numbers {
		refs = append(refs, model.OwnIssue(number))
	}

	return refs
}

// fakeTrees answers every lookup with dir, or fails with err. A fakeTrees with late set has no folder until Ensure makes it.
type fakeTrees struct {
	dir string
	err error
	// ensureErr fails Ensure only.
	ensureErr error
	// headsErr fails Heads only, and Heads still returns the branches it read, so a release that ignores the error sees the tip.
	headsErr error
	late     *lateFolder
	// per, when set, gives the folder of each item and wins over dir and late.
	per func(ctx context.Context, item string) (string, error)
	// repos, when set, is the folder of the clones, for item folders that are not beside their clone.
	repos string
	// ensured records the item of each Ensure call when a test sets it.
	ensured *ensureLog
	// starts records the start of each Ensure call when a test sets it.
	starts *ensureLog
	// bases records the base of each Ensure call when a test sets it.
	bases *ensureLog
	// ensureHook, when set, runs first in each Ensure call with its context, and an error from it fails the call.
	ensureHook func(ctx context.Context) error
	// hold, when set, holds the git calls of the engine while it is armed.
	hold *gitHold
	// held is what Holds answers for each branch, holdsErr fails Holds only.
	held     bool
	holdsErr error
	// heads, when set, is what Heads returns in place of a read of a remote.
	heads string
	// refreshed records "<item> <base>" of each Refresh call when a test sets it, and refreshErr fails Refresh.
	refreshed  *ensureLog
	refreshErr error
	// committed, when set, answers Committed. With none, the answer is the diff of the two commits in dir.
	committed func(bases []string, start, head string) ([]string, error)
}

func (f fakeTrees) Committed(ctx context.Context, _, _ string, bases []string, start, head string) ([]string, error) {
	if f.committed != nil {
		return f.committed(bases, start, head)
	}

	out, err := gitRead(ctx, engineGit(f.dir), "diff", "--name-only", "--no-renames", "-z", start, head)

	return strings.Split(out, "\x00"), err
}

func (f fakeTrees) Refresh(_ context.Context, _, item, base string) error {
	if f.refreshed != nil {
		f.refreshed.add(item + " " + base)
	}

	return f.refreshErr
}

// gitHold holds each git call of the engine while armed is true, until the context of the call ends. held gets a value when a call waits.
type gitHold struct {
	armed atomic.Bool
	held  chan struct{}
}

// heldGit is a git runner with a hold.
type heldGit struct {
	proc.Runner

	hold *gitHold
}

func (g heldGit) Run(ctx context.Context, args []string) model.CommandResult {
	if g.hold.armed.Load() {
		select {
		case g.hold.held <- struct{}{}:
		default:
		}

		<-ctx.Done()
	}

	return g.Runner.Run(ctx, args)
}

// ensureLog is the items that Ensure was called for, in order.
type ensureLog struct {
	mu    sync.Mutex
	items []string
}

func (l *ensureLog) add(item string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.items = append(l.items, item)
}

func (l *ensureLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return append([]string(nil), l.items...)
}

// lateFolder is a worktree that exists only after Ensure.
type lateFolder struct {
	mu   sync.Mutex
	dir  string
	made bool
}

func (l *lateFolder) path() string {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.made {
		return l.dir
	}

	return ""
}

func (l *lateFolder) make() string {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.made = true

	return l.dir
}

func (f fakeTrees) Path(ctx context.Context, _, item string) (string, error) {
	if f.per != nil {
		return f.per(ctx, item)
	}

	if f.late != nil {
		return f.late.path(), f.err
	}

	return f.dir, f.err
}

// engineGit is the runner of the engine for a folder whose parent folder holds the clones: a repository there, or a worktree of one.
func engineGit(dir string) proc.Runner {
	return gitexec.NewRepositories(filepath.Dir(dir), gitexectest.Guard()).Runner(dir, 0)
}

func (f fakeTrees) Identity(ctx context.Context, dir string) agent.GitIdentity {
	repos := cmp.Or(f.repos, filepath.Dir(dir))

	return worktree.GitIdentity(ctx, gitexec.NewRepositories(repos, gitexectest.Guard()).Runner(dir, 0))
}

func (f fakeTrees) IdentityFile(dir string) string {
	return gitexec.NewRepositories(cmp.Or(f.repos, filepath.Dir(dir)), gitexectest.Guard()).Runner(dir, 0).ConfigFile()
}

func (f fakeTrees) Git(dir string) proc.Runner {
	run := engineGit(dir)
	if f.repos != "" {
		run = gitexec.NewRepositories(f.repos, gitexectest.Guard()).Runner(dir, 0)
	}

	if f.hold != nil {
		return heldGit{Runner: run, hold: f.hold}
	}

	return run
}

func (f fakeTrees) WithTree(ctx context.Context, project, item string, fn func(dir string)) error {
	dir, err := f.Path(ctx, project, item)
	if err != nil {
		return err
	}

	fn(dir)

	return nil
}

// Heads reads the branches of the origin remote of the one folder that the fake gives. A fake that gives a folder for each item has no one remote.
func (f fakeTrees) Heads(ctx context.Context, _ string) (string, error) {
	if f.heads != "" {
		return f.heads, f.headsErr
	}

	dir := f.dir
	if f.late != nil {
		dir = f.late.path()
	}

	if dir == "" {
		return "", errFake
	}

	// The read of the branches reaches the remote, so it runs with plain git and not with the local git calls of the release. It allows the ext transport,
	// so a test can give the remote a program that does not answer.
	cmd := proc.GroupCommand(ctx, "git", []string{"ls-remote", "--heads", remoteName}, dir)
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=file:ext")

	var stderr bytes.Buffer

	cmd.Stderr = &stderr

	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}

	return string(out), f.headsErr
}

// RemoteHeads is Heads: the fake takes no lock.
func (f fakeTrees) RemoteHeads(ctx context.Context, project string) (string, error) {
	return f.Heads(ctx, project)
}

func (f fakeTrees) Holds(context.Context, string, string, string, string) (bool, error) {
	return f.held, f.holdsErr
}

func (f fakeTrees) Ensure(ctx context.Context, _, item, start, base string) (string, error) {
	if f.ensureHook != nil {
		if err := f.ensureHook(ctx); err != nil {
			return "", err
		}
	}

	if f.ensured != nil {
		f.ensured.add(item)
	}

	if f.bases != nil {
		f.bases.add(base)
	}

	if f.starts != nil {
		f.starts.add(start)
	}

	if f.ensureErr != nil {
		return "", f.ensureErr
	}

	if f.per != nil {
		return f.per(ctx, item)
	}

	if f.late != nil {
		return f.late.make(), f.err
	}

	return f.dir, f.err
}

// stayOpen is the body of a test workflow that stays open until the test cancels it, and ends with no result.
func stayOpen(ctx dbos.Context) (string, error) {
	_, err := dbos.Sleep(ctx, time.Minute)

	return "", err
}

// sendAnswerEnvelope puts an answer on the inbox of a run, as beehest answer does, with no checks.
func sendAnswerEnvelope(ctx context.Context, box *inbox.Store, run string, v voice) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}

	return sendEnvelope(ctx, box, run, envelope{Topic: answerTopic, ID: v.Text, Value: raw})
}

// sendEnvelope puts an envelope on the inbox of a run, with no checks.
func sendEnvelope(ctx context.Context, box *inbox.Store, run string, env envelope) error {
	return putMessage(ctx, box, run, env.Topic+"."+env.ID, env)
}

// waiter is a script of the engine that waits as the item workflow does.
func waiter(engine *Engine) *script {
	return &script{e: engine, ctx: engine.ctx, in: ItemInput{Project: testProject, Item: testItem}}
}

// fakeRuns is the Actions side of a fakeForge: it answers the active workflow count and the runs of each branch, and it records each cancel and rerun as the id of the run.
type fakeRuns struct {
	f *fakeForge
}

// Runs answers with the workflows and the runs of the fake, or with runsErr.
func (f *fakeForge) Runs(_ context.Context, project string) (ciruns.Runs, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.runsAsked = append(f.runsAsked, project)

	return fakeRuns{f}, f.runsErr
}

func (r fakeRuns) WorkflowRuns(_ context.Context, branch, tip string) ([]model.WorkflowRun, error) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()

	r.f.runsRead = append(r.f.runsRead, branch)

	if r.f.tipsAsked == nil {
		r.f.tipsAsked = map[string]string{}
	}

	r.f.tipsAsked[branch] = tip

	if branch == r.f.runsFail {
		if r.f.onRunsFail != nil {
			r.f.onRunsFail()
		}

		return nil, errFake
	}

	if r.f.runsAt != nil {
		return r.f.runsAt(branch), nil
	}

	return r.f.runsOf[branch], nil
}

func (r fakeRuns) BranchTip(_ context.Context, branch string) (string, error) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()

	if tip, ok := r.f.tipsNow[branch]; ok {
		return tip, nil
	}

	return r.f.tipsAsked[branch], nil
}

func (r fakeRuns) CancelRun(_ context.Context, id int64) error {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()

	r.f.runsCancelled = append(r.f.runsCancelled, id)

	return nil
}

func (r fakeRuns) RerunRun(_ context.Context, id int64) error {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()

	if r.f.rerunErr != nil {
		return r.f.rerunErr
	}

	r.f.runsRerun = append(r.f.runsRerun, id)

	return nil
}

func (r fakeRuns) ActiveWorkflows(context.Context) (int, error) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()

	return r.f.workflows, nil
}
