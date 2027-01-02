package flow

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/agent"
	gatepkg "github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/model"
)

// errEmptyLogin is returned when no agent login is set for an agent step.
var errEmptyLogin = errors.New("no agent login for this step: add a runner to runners.star and name it in the step with `runner`")

// AgentRequest asks for one agent run. Prompt is the rendered prompt of the agent step.
// Started receives the pid and the scope of each process that the run of the agent starts and keeps, as soon as it runs: each server of its CLI, then the agent.
// Each one leads its own process group. The scope is empty for a process that runs in none.
// Resume is the session to continue, empty for a fresh session. Model, Timeout and IdleTimeout are zero when the step sets none.
type AgentRequest struct {
	// Run is the id of the run that queued the step. Call is the name of the agent call, such as agent:fix#1. Both stay the same on a replay.
	Run     string
	Call    string
	Item    string
	Project string
	// StateID names the state folder that started the run. It is empty for a run that recorded none.
	StateID     string
	Login       string
	Prompt      string
	Resume      string
	Model       string
	Timeout     time.Duration
	IdleTimeout time.Duration
	// MaxBudget is the most dollars that the run may spend, passed to the budget option of the agent CLI. 0 means the step sets no cap.
	MaxBudget float64
	// MaxContextPercent is the share of the context window, in percent, at which the run stops with the stop reason context. 0 means the step sets no limit.
	MaxContextPercent int
	// NoEdits starts the agent so that it cannot edit files. Shell commands stay allowed.
	NoEdits bool
	// At is the commit that a step with NoEdits reads in its checkout, or empty for the head of the item folder.
	At string
	// Subagents leaves the subagent tools of the agent on. The agent of any other request starts with none.
	Subagents bool
	// Sandbox is the sandbox the shell of the step runs in, or nil for none.
	Sandbox *model.Sandbox
	// Skills are the skills that the prompt of the step declares, each by the name of its folder in the config folder of the runner. The agent gets these, with or without a sandbox.
	Skills []string
	// OutputFile is the file where the agent writes its declared outputs as a JSON object. Outputs names them. Outputs is empty for a call that declares none.
	OutputFile string
	Outputs    []string
	// Shapes holds the JSON Schema of each typed output, by name. Only the dry run reads it. It is empty for a call with no typed output.
	Shapes map[string]json.RawMessage
	// DataFile is the file that holds the data of the call, which the engine wrote before the start. The sandbox reads this one path. It is empty for a call with no data.
	DataFile string
	Started  func(pid int, scope string)
	// Replaced receives the pid of each server that Started got and that the run stopped because its port was in use.
	Replaced func(pid int)
	// Stopped is called once when the run tells its agent to stop: at a time limit, at a cap or at the end of its context. A run whose agent ends on its own never calls it.
	Stopped func()
	// Scope is the name of the systemd user scope for the agent of this request. The caller gives it back through Started, and the engine records it with the process row, so the next start can stop a scope that a crash left.
	// The engine leaves it empty when agents.reap_leftovers is off and on a host where no scope starts. The caller runs the agent in the scope when it is not empty, and gives each server of the CLI a scope of its own.
	Scope string
	// Prepared, when set, is called after every preparation of the step that can change the item folder (the module fill) and just before the agent CLI starts.
	// A run that does not start never calls it. The engine reads the start of the tracked files there, so a write of the preparation is not a change of the agent.
	Prepared func(ctx context.Context)
	// Named receives each new session id of the agent at the output line that holds it, before the run ends. The engine saves the id at once,
	// so a replay of a lost step can resume the session.
	Named func(session string)
	// Said receives each message text and tool call of the agent at the output line that holds it, in order, while the run goes on. It may be nil.
	Said func(agent.Said)
	// Talk gives the agent the messages of the people who follow the run. The runner says through it which ones the agent got.
	Talk *agent.Talk
	// Redact is the redactor of the engine. The runner applies it to the output of the agent.
	Redact func(string) string
	// Warn shows the user one line about the step that does not stop it. The engine redacts the line, prints it and logs it.
	Warn func(ctx context.Context, text string)
	// Paid returns the dollars that the item run holds for a session, so a run that resumes the session does not count them again. It may be nil.
	Paid func(session string) float64
	// Lost is set for a start that follows an earlier run that named a session: a lost start, or a run that a provider limit stopped. It is nil for any other start.
	Lost *LostRun
}

// LostRun is what the agent of a step needs after an earlier run that named a session: a lost start, or a run that a provider limit stopped. Session is the session to resume.
// Continue is the prompt of the resumed session. Note goes after the prompt of a fresh run, when the session cannot resume:
// the CLI has no resume option, or the transcript file of the session is missing.
type LostRun struct {
	Session  string `json:"session"`
	Note     string `json:"note"`
	Continue string `json:"continue"`
}

// then is the run that holds both this correction and a later loss or limit of the run that does it. The later session is the one to resume.
// Either may be nil.
func (r *LostRun) then(later *LostRun) *LostRun {
	if r == nil || later == nil {
		return cmp.Or(later, r)
	}

	return &LostRun{Session: later.Session, Note: r.Note + "\n\n" + later.Note, Continue: later.Continue + "\n\n" + r.Continue}
}

// session is the session to resume, or "" for no run.
func (r *LostRun) session() string {
	if r == nil {
		return ""
	}

	return r.Session
}

// GateResult is the outcome of a gate that ran. Report holds the findings when Passed is false. Head is the commit the gate ran on.
// Tree is the tree id of that commit, or empty when the gate did not read it. The gate step records it as the output `tree`, and a merge call can pass it on.
// A gate that could not run returns an error instead: that ends the run and spends no fix round.
// Steps holds one result for each step of the gate: pass, fail or unknown. The gate step records it as the output `steps`, and a merge call can check it.
type GateResult struct {
	Passed bool   `json:"passed"`
	Report string `json:"report"`
	// Printed is the end of what the commands of a gate that did not pass printed, with no line that beehest adds. The failure is built from it.
	Printed string     `json:"printed,omitempty"`
	Head    string     `json:"head"`
	Tree    string     `json:"tree"`
	Steps   []GateStep `json:"steps"`
	// Host and Log are the build host of the gate and the path of the log of its job there, or empty for a gate that keeps no log file.
	Host string `json:"build_host,omitempty"`
	Log  string `json:"log,omitempty"`
	// Failure says what failed in a recorded result, see gateFailure. It is empty for a gate that passed and for the result of a gate itself.
	Failure string `json:"failure,omitempty"`
	// StepTests is the test counts by step name in a recorded result. The result of a gate itself carries them on its steps.
	StepTests map[string]*gatepkg.TestCount `json:"step_tests,omitempty"`
}

// GateStep is the result of one step of a gate. Status is "pass", "fail" or "unknown". RC is the exit code of the step, or -1 when it gave none.
// Output is the last bytes of what the step printed.
type GateStep struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	RC     int    `json:"rc"`
	Output string `json:"output"`
	// Tests is the test counts of the reports of the step, or nil for a step with no count.
	Tests *gatepkg.TestCount `json:"tests,omitempty"`
}

// agents runs one agent phase for a login. The context of Run ends when the run loses its claim, as well as when the phase is canceled or times out.
// Run starts the process of the agent under that context, in its own process group, and the end of the context kills the group.
// A context that is done before the start means no process starts.
type agents interface {
	Run(ctx context.Context, request AgentRequest) (agent.Result, error)
}

// GateKey names the gate that Run would start for an item: ID is the same for the same tree, gate command, test report, build host and pins.
// Head and Tree are the commit and tree id of the item. An empty ID means that no earlier pass may stand in for the gate.
// BaseSHA is the commit of the base branch that the key read. Submit takes it, so the key and the job of one gate name the same base commit.
type GateKey struct {
	ID      string
	Head    string
	Tree    string
	BaseSHA string
}

// GateJob is the host job that a gate started: its id and the head that it judges. A gate with no host job has an empty GateJob.
// The engine records it as a step of its own, so a run that starts again waits on the same job and starts none.
type GateJob struct {
	ID   string `json:"id,omitempty"`
	Head string `json:"head,omitempty"`
	// Plan is what the job runs and the steps that it reports, fixed when the job text was made. Run judges the job by it.
	Plan gatepkg.Plan `json:"plan"`
	// Call is the key of the gate call that asked for the job, such as gate:check. The engine sets it only in a dry run, and it is never encoded. It is empty in a real run.
	Call string `json:"-"`
}

// gate runs the gate of an item. Key reads the key of that gate and starts nothing.
// Submit starts the host job and returns at once. A base names the base branch of a candidate head: the job then gives each step the base commit.
// An empty base is a sync head or a landing gate, and the job runs the gate command only. Key and Submit read the pin file at the pinBase, else at the base, else at the base branch of the project.
// A baseSHA is the base commit that Key read: Submit uses it and reads no tip. An empty baseSHA makes Submit read the tip itself.
// A pinBase turns on no candidate check. Run then waits for that job and judges the result; given an empty GateJob it starts the job itself.
// host is the build host that the run recorded in host_up. An empty host is the default build host of the project.
// A slot is the limit that the host job takes on the host, shared with every engine that uses it. The zero Slot means no limit.
type gate interface {
	Submit(ctx context.Context, project, item, host, base, pinBase, baseSHA string, slot model.Slot) (GateJob, error)
	Run(ctx context.Context, project, item, host string, job GateJob) (GateResult, error)
	Key(ctx context.Context, project, item, host, base, pinBase string) (GateKey, error)
	// State reads the worktree of the item with the reader of the project gate: its folder, its head, the tree of that head and whether it has no change
	// that is not committed. The program of a gate call reads it before and after the program runs. It reads only.
	State(ctx context.Context, project, item string) (dir string, state gatepkg.State, err error)
}

// Gate is the gate contract of the engine, for a build that gives one through Deps.GateAt.
type Gate = gate

// logins picks the agent login for an item of a project and returns its runner name.
// A pick with overCap set takes the runner with the lowest use even when every runner is over a cap.
// When no runner has room, the error is one with a ResetAt method, and the engine waits for that time.
type logins interface {
	Pick(ctx context.Context, project, item string, busy []string, overCap bool) (string, error)
	// Reset reads the usage of one login and returns the time when it gets room again, and false when the usage read knows none.
	Reset(ctx context.Context, project, login string) (time.Time, bool, error)
	// Headroom reads the usage of every login and says whether each one is known and under both usage caps. It reads only: the controller of an adaptive agents queue calls it at any time after Launch.
	Headroom(ctx context.Context) bool
	// Standing reads the usage of one login and says whether it has room under the usage caps, is spent, or has a usage that is unknown.
	Standing(ctx context.Context, project, login string) (Standing, error)
}

// StandingState is how a login stands against the usage caps of its pool.
type StandingState int

const (
	// StandingUnknown is the state of a login whose usage is not known, so it is never judged spent. It is the zero value.
	StandingUnknown StandingState = iota
	// StandingRoom is the state of a login with every usage window under its cap.
	StandingRoom
	// StandingSpent is the state of a login with a usage window at or over its cap.
	StandingSpent
)

// Standing is the answer of a read of the usage of one login. Reset is the time that a spent login gets room again, and the zero time when none is known.
type Standing struct {
	State StandingState
	Reset time.Time
	// Wait names what a wait until Reset depends on, and is the zero value when no reset time is known.
	Wait model.UsageWait
	// Reason says why the state is unknown, and is empty for any other state.
	Reason string
}

// resetter is the error of a pick that found no runner under the usage caps. ResetAt returns the earliest time a runner gets room,
// and false when none is known.
type resetter interface {
	ResetAt() (time.Time, bool)
}

// usageWaiter is the refusal that also names what the wait until the reset time depends on.
type usageWaiter interface {
	UsageWait() (model.UsageWait, bool)
}

// lifecycle holds the claim of one item. Claim runs first and Release last, on every exit.
// Claim returns the owner token of the claim. The same key gives the same token, and a claim that this token holds already is renewed and is no refusal. Two keys never give one token. The engine renews that claim through Beats until Release runs, and Release gets the same token.
// A resumed run takes a fresh claim, so its token differs from the one of the claim step it replays.
// Owner returns the token that Claim gives for the key. It takes nothing and asks no store, so a caller knows the token before the take and after a take whose answer it did not get.
type lifecycle interface {
	Owner(key string) string
	Claim(ctx context.Context, project, item, key string) (string, error)
	Release(ctx context.Context, project, item, owner string) error
}

// keptTrees lists the folders that hold the worktrees that new attempts of an item moved away, so a run can name the one that its attempt made.
type keptTrees interface {
	Kept(ctx context.Context, project, item string) ([]string, error)
}

// orchestrators lists the other orchestrators that run in the claim store of a project: one line for each, naming the owner and its items.
// A store that cannot be read is an error and gives no list, so a failed read is never read as "nobody else runs".
type orchestrators interface {
	Others(ctx context.Context, project, owner string) ([]string, error)
}

// beats renews the claims of one owner in the tracker of a project.
// A non-empty text means the tracker says the claim is gone. An error means the renewal could not run, and the claim can still be live.
// The signature matches claim.Claims.Beat, plus the project.
// Renewed returns when the lease of the claim of the owner on the item was last renewed, or the zero time when the owner holds no claim on the item or the claim has no lease.
type beats interface {
	Beat(ctx context.Context, project, owner string) (string, error)
	Renewed(ctx context.Context, project, owner, item string) (time.Time, error)
}

// clock sets the intervals the engine waits on. The zero value uses the real ones.
// Tick replaces the ticker of the status tick: each value received runs one tick.
// Adapt replaces the ticker of the controller of an adaptive agents queue: each value received runs one step at that time.
// Poll replaces the interval at which the agents queue looks for work, at which a run looks for the result of a phase,
// at which a phase looks again for the first trust of its run, and at which a run tries again the first renewal of a claim it did not take.
// Release replaces the time that the git calls of one worktree release share.
// Beat replaces the time that one claim renewal may take. OwnerWait replaces the time of one wait for the owner before the wait starts again.
// Retain replaces the age at which Launch deletes a finished run. Now replaces the monotonic reading of the clock that measures the time since the last good claim renewal.
// Wall replaces the wall reading of that clock: when it is nil, the wall reading is the one that Now returns.
// Reading replaces the time that the now builtin returns, and the time from which a wait counts its deadline and its reminders. The lease age keeps using Wall.
// After replaces the timer that ends the trust in a claim: it starts f once d has passed, and the function it returns stops the timer.
// Grace replaces the time that a phase waits for the first trust of a run that is not open.
// Settle replaces the time of the durable sleep between two reads of a batch member whose mergeable state is UNKNOWN.
// Queued replaces the time of the durable sleep between two reads of a pull request whose merge the forge holds.
// Watch replaces the time of the durable sleep between two reads of a pull request that a hand-off of merge watches.
// CommentsFirst replaces the time of the first durable sleep before a read of the comments that answer a wait with people. CommentsCap replaces the longest such sleep.
// Draft replaces the limit of each member, and of the notice, when a hand-off that ends puts its pull requests back to draft.
// CapWait replaces the least time of the durable sleep that waits for a usage cap to reset.
// Overload replaces the first wait of the backoff after an overload of the provider.
// LostPoll replaces the time of the durable sleep between two looks for the proof that a lost gate job can no longer run.
// Look replaces the time between two safety reads of the inbox that the engine makes for all its open waits.
// Window replaces the longest time that one turn of first_of waits before it reads its runs again.
// Result replaces the interval at which a wait for the result of a run reads the store, apart from the queues and the loops that Poll paces. When it is zero, a result wait uses Poll.
type clock struct {
	Look      time.Duration
	Window    time.Duration
	Result    time.Duration
	CapWait   time.Duration
	Overload  time.Duration
	LostPoll  time.Duration
	Tick      <-chan time.Time
	Adapt     <-chan time.Time
	Poll      time.Duration
	Release   time.Duration
	Beat      time.Duration
	OwnerWait time.Duration
	Retain    time.Duration
	Now       func() time.Time
	Wall      func() time.Time
	Reading   func() time.Time
	After     func(d time.Duration, f func()) (stop func())
	Grace     time.Duration
	Settle    time.Duration
	Queued    time.Duration
	Watch     time.Duration
	Draft     time.Duration
	// CommentsFirst and CommentsCap pace the reads of the comments of a wait with people.
	CommentsFirst time.Duration
	CommentsCap   time.Duration
	// JobStop replaces the longest time that a reopen waits for the earlier run of a job to end, and that a canceled job keeps its place while its program stops.
	JobStop time.Duration
	// Takeover replaces the time that an engine waits before it resumes the runs of a Postgres database, so that an engine that lost the database ends its agents first.
	Takeover time.Duration
	// GiveUp replaces the time without an answer of the Postgres server after which an engine stops.
	GiveUp time.Duration
	// Gone is how long a joining run waits for an engine to come back before it reports that the engine stopped.
	Gone time.Duration
	// Pause replaces the wait inside a step between two reads of a pull request whose head is still the one from before a push.
	Pause func(ctx context.Context, d time.Duration) error
	// Start is the time that the clock of each run starts at. With a Start, only a wait of the run that ends at its time moves that clock. Only the dry run sets it.
	Start time.Time
}

// now reads the clock of the process. The reading carries the monotonic clock, so a difference of two readings counts the time that the machine ran.
func (c clock) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}

	return time.Now()
}

// wall reads the wall clock, which keeps counting while the machine sleeps.
func (c clock) wall() time.Time {
	if c.Wall != nil {
		return c.Wall()
	}

	return c.now().Round(0)
}

// reading is the time that the waits of the engine compare with. It is the wall clock, unless Reading replaces it; the lease age never uses Reading.
func (c clock) reading() time.Time {
	if c.Reading != nil {
		return c.Reading()
	}

	return c.wall()
}

// age returns how long ago since began, a reading of now. It counts the larger of the monotonic and the wall time, because the monotonic clock stops
// while the machine sleeps and the lease in the tracker does not. The larger count can only make the engine stop trusting the claim early.
func (c clock) age(since time.Time) time.Duration {
	return c.ageWall(since, since.Round(0))
}

// ageWall is age for a start whose wall reading is known: the monotonic age of since, or the wall age of wall, whichever is larger.
func (c clock) ageWall(since, wall time.Time) time.Duration {
	return max(c.now().Sub(since), c.wall().Sub(wall))
}

// after starts f once d has passed and returns the function that stops the timer.
func (c clock) after(d time.Duration, f func()) func() {
	if c.After != nil {
		return c.After(d, f)
	}

	timer := time.AfterFunc(d, f)

	return func() { timer.Stop() }
}

// resultPoll is the interval of a result wait: Result, or Poll when Result is zero.
func (c clock) resultPoll() time.Duration { return cmp.Or(c.Result, c.Poll) }

// resultOptions makes a result wait poll at the interval of the clock.
func (c clock) resultOptions() []dbos.GetResultOption {
	poll := c.resultPoll()
	if poll <= 0 {
		return nil
	}

	return []dbos.GetResultOption{dbos.WithHandlePollingInterval(poll)}
}

// CommandRequest is one program that a command call or a gate call runs. Host is empty for the item folder.
type CommandRequest struct {
	Project string
	Item    string
	Run     []string
	Host    string
	// Base is the base branch of a gate call that judges a candidate head. It is empty for a sync head, a landing gate and a command call.
	Base string
	// PinBase is the branch that a gate call reads the pin file from, with no candidate check: a sync head names the round base. When a gate call has both, PinBase names the pin file branch and Base turns on the checks.
	PinBase string
	// BuildHost is the build host that the run recorded in host_up. The gate and a call with Host run there. Empty means the default of the project.
	BuildHost string
	Timeout   time.Duration
	// Gate is true for the program of a gate call with run. A gate on this machine runs under the sandbox of its project.
	Gate bool
	// MaxNewProcesses is the number of tasks that the tree of the command may hold besides the command (on Linux), or the process count of the user at the start plus this number (elsewhere). It is zero for a call that sets no cap.
	MaxNewProcesses int
	// SlotClass names the slot class of a call with Host. The host runs at most the count of its host block for the class at once. It is empty for a call that names none.
	SlotClass string
	// SlotCount is the count of SlotClass on the host. The engine sets it when it runs the call, and the host job takes a slot of that class and count.
	SlotCount int
	// WholeHost is true when a job of SlotClass runs with nothing beside it on the host. The engine sets it with SlotCount.
	WholeHost bool
	// Place is the place of the call in the queue of the engine (the lowest number runs first). The engine sets it when it runs the call, and the wait for the host job carries it to the disk guard. Zero means the place is not known.
	Place uint
	// Stdin is the text that the program reads. It is empty when the call sets none.
	Stdin string
	// Env is the whole environment of the program as NAME=value pairs. It is nil for a request that keeps the environment of the process.
	Env []string
	// TreeStart is the commit that the recorded step made the worktree of a round item at. A worktree that someone removed is made again there. It is empty for any other item.
	TreeStart string
	// TreeBase is the branch that a new worktree of the item starts at. It is empty for the base branch of the project.
	TreeBase string
	// Sandbox is the sandbox keyword of a command call. A program on this machine with a Sandbox runs under the enforcer of its project, with the network list of the Sandbox. It is nil for a call with no sandbox.
	Sandbox *model.Sandbox
	// EmptyFolder is true for a request that runs in a new empty folder, whatever worktree the item has. The folder is removed when the program ends.
	EmptyFolder bool
	// KeepEnd is the most bytes that the output holds of the end of each stream, for a program on this machine with no sandbox. Zero means the whole output.
	KeepEnd int
	// At is the commit that a gate or a command call names: the head of a fetched pull request, or for a command also the head of a gate of the run.
	// The program or the gate runs in a checkout at that commit, and a command on a host runs in a clone there. It is empty for the item folder.
	At string
}

// CommandOutput is what a program printed and its exit code. A non-zero RC is data, not an error.
// Stderr is empty for a program on a host, which keeps no output, and for a dry run. A host job whose log cannot be read gives one line on Stderr that says so.
type CommandOutput struct {
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
	RC     int    `json:"rc"`
	// Printed is the end of what the program of a gate printed, with no line that beehest adds.
	Printed string `json:"printed,omitempty"`
}

// commands runs the programs of command calls.
type commands interface {
	Run(ctx context.Context, request CommandRequest) (CommandOutput, error)
	// HostJobs returns the runner that serves a command call with a host as two calls (see HostJobRunner), or nil when the commands run such a call in one call of Run.
	// Each wrapper of commands must pass HostJobs on, so the compiler finds a wrapper that hides it.
	HostJobs() HostJobRunner
}

// waitSource ends the sleeps, waits and receives of a run at once and answers each wait and receive. A nil waitSource means each one takes its real time.
// The dry run is the only build that sets it. label is the name of the call, empty for a call with no name.
// Wait gives the answer of a wait call, and refuses a wait that has no deadline and no answer. Recv gives the message of a recv call, and whether it timed out.
type waitSource interface {
	Wait(label string, deadline bool) (heard, error)
	Recv(label string) (envelope, bool, error)
}

// items reads the fields of an item, which are the `item` argument of main in a workflow file.
type items interface {
	Fields(ctx context.Context, project, item string) (map[string]string, error)
}

// reader reads the comments and the parent of an item of the tracker of a project. Each method is the method of store.Reader with the project in front.
type reader interface {
	Comments(ctx context.Context, project, id string) ([]model.ItemComment, error)
	Parent(ctx context.Context, project, id string) (string, error)
}

// absentError is the error of a step that needs a collaborator the build does not set. step says what the step does.
// A dry run leaves such a collaborator out on purpose, so it reports the step as not run instead of as a failure.
type absentError struct{ message, step string }

func (e *absentError) Error() string { return e.message }

// Deps holds the collaborators of the workflows. A nil Merge means the build cannot merge: a merge step with `merge = true` fails.
type Deps struct {
	Clock  clock
	Agents agents
	Gate   gate
	// GateAt returns the gate that tests the commit in a checkout of its own, and not the item folder. A nil GateAt means the build has none: a gate or a command call that names a commit in at is refused.
	GateAt    func(commit string) Gate
	Logins    logins
	Lifecycle lifecycle
	Forge     forge
	Trees     treeMaker
	Beats     beats
	Merge     merger
	// KeptTrees lists the worktrees that new attempts moved away. A nil KeptTrees means the build keeps none: a run names none.
	KeptTrees keptTrees
	// Rounds serves the builtins that write the forge for a round (round_sync, round_land, round_cut, integration_pull and pr_take). A nil Rounds means the build cannot run them: a call fails.
	Rounds rounds
	// Preflight serves preflight. A nil Preflight means the build cannot run it: a preflight call fails.
	Preflight preflighter
	Commands  commands
	Items     items
	// Waits replaces the time of a sleep, a wait and a recv. A nil Waits means they take their real time.
	Waits  waitSource
	Writer writer
	// Reader serves item_read. A nil Reader means the tracker of the build cannot read comments or parents: an item_read call fails and says so.
	Reader reader
	// ReaderTrackers names the trackers of the build that can read comments and parents. The refusal of an item_read call on a nil Reader offers them.
	ReaderTrackers []string
	// Batch serves merge. A nil Batch means the build cannot run it.
	Batch batchHost
	// Queue serves item_list, pr_list, pr_state and the hold check at the start of a run that spawn started. A nil Queue means the build cannot read the open work: a call of those builtins fails.
	Queue queueReader
	// Others lists the other orchestrators at the start of a run. A nil Others means the build cannot list them: the run lists none.
	Others orchestrators
	// GateStatus reads the beehest/gate status of a head on the forge, so a green status stands in for a gate. A nil GateStatus means the build reads none: every gate runs.
	GateStatus gateStatuses
	// Poll serves the scheduled review poll. A nil Poll means the build cannot read the forges: the engine sets no poll schedule.
	Poll pollReader
	// Hosts serves host_up and host_teardown. A nil Hosts means the build cannot start or stop a host: both calls fail.
	// Hosts also reads the proof that a lost gate job can no longer run. With a nil Hosts no proof comes, and the wait for it ends at host.lost_job_wait.
	Hosts hostKeeper
	// RefuseGate returns the error of a gate that must not run on this machine, or nil. program is true for a gate that names its own program.
	// A nil RefuseGate means every gate runs. The engine asks inside a recorded step that comes before the gate key, an earlier pass, any git work or any program
	// (for merge, the first step of the call), so a replay of a recorded gate returns the record and is never refused.
	RefuseGate func(project string, program bool) error
	// Repository says whether a project has a git repository. A nil Repository means every project has one.
	// The item folder of a project with no repository is a plain folder: no step reads git there, and the git builtins refuse the project.
	Repository func(project string) bool
	// GitFolders reads and keeps the git folder of an item of a project with no repository. A nil value reads none.
	GitFolders gitFolders
	// Facts returns the project as the config holds it. The `facts` builtin reads it in a recorded step. A nil Facts means every project has no facts.
	Facts func(project string) model.Project
	// SkillLine returns the line that makes the agent CLI of a runner load a skill before its first turn, as the first line of the prompt, or an empty text when the CLI has none.
	// A step with the skill keyword puts the line first in its prompt, and does not start when the line is empty. A nil SkillLine means no runner has a line.
	SkillLine func(runner, skill string) string
	// CapsCost says whether the agent CLI of a runner can cap the cost of a step. The refusal of a step under a cap advises max_budget_usd only for such a runner.
	// A nil CapsCost means no runner can.
	CapsCost func(runner string) bool
	// SandboxCheck says why an agent step does not start on the runner for its sandbox, or returns "". boxed says whether the step has a sandbox, and an empty
	// runner is a call that names none. Only a dry run sets it: in a run of an engine, the start of the agent refuses the step.
	SandboxCheck func(runner string, boxed bool) string
	// Slots resolves the slot class of a command call to the build host that runs it and the number of jobs of the class that the host runs at once.
	// An empty cluster means the build host of the project. It refuses a class that the host does not name. A nil Slots means the build has no slot classes: a call with `slots` fails.
	Slots func(project, cluster, class string) (SlotGrant, error)
	// Kept lists errors, besides the errors of the gate and the host, that a gate or a merge keeps for errors.Is when it fails. A call that runs in
	// a child run returns its error as text, and the parent finds each listed error again from that text.
	Kept []error
	// Scoped says whether an agent runs in a systemd user scope. The engine asks before it names the scope of a request, so neither the request nor the process row names a scope on a host where none starts.
	// The answer never changes while the engine runs. A nil Scoped means no agent has a scope.
	Scoped func() bool
}
