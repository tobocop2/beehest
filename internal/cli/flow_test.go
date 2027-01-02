package cli_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/review"
)

var errFake = errors.New("fake failure")

const (
	stateDirVariable = "BEEHEST_STATE_DIR"
	validRunners     = "runner(name = \"a\", agent = \"claude\")\n"
	validProject     = "project(repo = \"o/n\", tracker = \"github\", forge = \"github\", claims = \"beads\", beads = beads(prefix = \"p\"), base_branch = \"main\", gate = \"make check\", test_report = \"r.xml\")\n"
)

type fakeRunner struct {
	launchErr, runErr error
	sentBack          string
	closed            string
	stopped           *flow.Stopped
	block             chan struct{}
	mu                sync.Mutex
	items             []string
	files             []string
	// sandboxes lists the sandbox mode that each RunFile call recorded.
	sandboxes []model.SandboxMode
	// onOpens lists the on_open word that each RunFile call recorded.
	onOpens []string
	// debounces lists the debounce window that each RunFile call recorded.
	debounces []time.Duration
	// continues lists the run id that each RunFile call waited for.
	continues []string
	shutdowns int
	// activeHang holds each Active call until it is closed.
	activeHang chan struct{}
	// shutdownCtx is the context of the last Shutdown call.
	shutdownCtx context.Context //nolint:containedctx // the test reads which context the command passed
	// launched is closed by Launch. started is closed by the first Shutdown. slow holds Shutdown until it is closed.
	launched, started, slow chan struct{}
	// shutdownErr is what Shutdown returns.
	shutdownErr error
	// lost is what Lost returns.
	lost chan struct{}
	// onLaunch runs at the start of Launch.
	onLaunch func()
	// active and activeErr are what Active returns, and reads counts its calls.
	active    bool
	activeErr error
	reads     int
}

func (r *fakeRunner) Launch() error {
	if r.onLaunch != nil {
		r.onLaunch()
	}

	if r.launched != nil {
		close(r.launched)
	}

	return r.launchErr
}

func (r *fakeRunner) RunFile(item, project, file string, options ...flow.RunOption) (flow.ItemResult, error) {
	var in flow.ItemInput
	for _, option := range options {
		option(&in)
	}

	r.mu.Lock()
	r.sandboxes = append(r.sandboxes, in.Sandbox)
	r.onOpens = append(r.onOpens, string(in.OnOpen))
	r.debounces = append(r.debounces, in.Debounce)
	r.continues = append(r.continues, in.Continues)
	r.items = append(r.items, item+"@"+project)
	r.files = append(r.files, item+"@"+project+" "+file)
	r.mu.Unlock()

	if r.block != nil {
		<-r.block
	}

	return flow.ItemResult{Item: item, SentBack: r.sentBack, Closed: r.closed, Stopped: r.stopped}, r.runErr
}

// Lost gives the channel that a test closes to take the database from the engine.
func (r *fakeRunner) Lost() <-chan struct{} { return r.lost }

func (r *fakeRunner) Active() (bool, error) {
	r.mu.Lock()
	r.reads++
	hang := r.activeHang
	r.mu.Unlock()

	if hang != nil {
		<-hang
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	return r.active, r.activeErr
}

func (r *fakeRunner) setActive(active bool, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.active, r.activeErr = active, err
}

func (r *fakeRunner) activeReads() int {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.reads
}

// Shutdown releases a blocked Run, as a real engine shutdown ends the run it holds.
func (r *fakeRunner) Shutdown(ctx context.Context) error {
	r.mu.Lock()

	r.shutdownCtx = ctx
	r.shutdowns++
	if r.block != nil {
		close(r.block)
	}

	if r.started != nil && r.shutdowns == 1 {
		close(r.started)
	}

	r.mu.Unlock()

	if r.slow != nil {
		<-r.slow
	}

	return r.shutdownErr
}

// shutdownContext returns the context that the last Shutdown call received.
func (r *fakeRunner) shutdownContext() context.Context {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.shutdownCtx
}

func (r *fakeRunner) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.shutdowns
}

type fakeSteering struct {
	// openProject is the project of the open run.
	openProject string
	poll        *flow.PollOutput
	pollErr     error
	notSched    string
	notSchedE   error
	// schedules and schedulesErr are what Schedules returns.
	schedules    []flow.ScheduleInfo
	schedulesErr error
	// days and daysErr are what Days returns.
	days    []flow.DayFigures
	daysErr error
	// agentsCap, agentsCapOn and agentsCapErr are what AgentsCap returns.
	agentsCap    flow.AgentsCap
	agentsCapOn  bool
	agentsCapErr error
	infos        []flow.RunInfo
	view         flow.RunSteps
	lanes        flow.ItemLanes
	// hosts and hostsErr are what Hosts returns.
	hosts    []host.Reading
	hostsErr error
	// published and publishedErr are what Published returns.
	published    []flow.PublishedValue
	publishedErr error
	err          error
	pinned       string
	pinnedErr    error
	// openMode, openRun and openErr are what OpenRun returns besides the pinned file.
	openMode model.SandboxMode
	openRun  bool
	openErr  error
	// openDelayed makes the open run one that waits in a debounce window.
	openDelayed bool
	// openPass makes the open run a pass of a round.
	openPass bool
	// openID is the id of the open run.
	openID  string
	calls   []string
	closeOK bool
	// answerErrs makes the answer of one item fail, whatever s.err holds.
	answerErrs map[string]error
	// choice is the choice that Answer reports for an answer that the run takes.
	choice string
	// resumeErrs makes the resume of one item fail, whatever s.err holds.
	resumeErrs map[string]error
	// spoken gets each message of Say when it is set. listeningErr is what Listening returns as its error. during runs in Follow after its entries.
	spoken       chan string
	listeningErr error
	during       func()
	// forkErr is what Fork returns as its error.
	forkErr error
	// forked is the run id that Fork returns. Empty means item-12-r2.
	forked string
	// forkWarns is the line that Fork gives to the Warn of its request. Empty gives none.
	forkWarns string
	// failed and failedErr are what FailedRuns returns. filters lists the filter of each call.
	failed    []flow.FailedRun
	failedErr error
	filters   []flow.FailedFilter
	// unreadable is the second list that FailedRuns returns. resumedIDs holds the run that ResumeRun reports for an item that has a newer attempt than its failed run.
	unreadable []flow.UnreadableRun
	resumedIDs map[string]string
	// running is what EngineRuns returns, and runningErr its error.
	running    bool
	runningErr error
	// serving is what ServeContinues returns.
	serving bool
	// engine is what Engine returns while running is true, and engineErr its error.
	engine    flow.EngineInfo
	engineErr error
	// joinResult and joinErr are what JoinRun returns. joined lists its calls.
	joinResult flow.ItemResult
	joinErr    error
	joined     []string
	// joinedSandboxes lists the sandbox mode that each JoinRun call recorded.
	joinedSandboxes []model.SandboxMode
	// joinedOnOpens lists the on_open word that each JoinRun call recorded.
	joinedOnOpens []string
	// joinedDebounces lists the debounce window that each JoinRun call recorded.
	joinedDebounces []time.Duration
	// joinedContinues lists the run id that each JoinRun call waited for.
	joinedContinues []string
	// startRefusal is what CheckStart returns, and checked lists its calls.
	startRefusal error
	checked      []string
	// joinRefusal is what JoinRun returns when the engine refuses the start: before the call says that it joined.
	joinRefusal error
	// joinErrs are the errors of the first calls of JoinRun, one for each call, before joinErr applies.
	joinErrs []error
	// joinBlock holds JoinRun until the context ends.
	joinBlock bool
	// closeErr is what Close returns.
	closeErr error
	// round and roundErr are what OpenRound and CloseRound return. RestartRound returns roundErr.
	round    int
	roundErr error
	// followed are the entries that Follow emits, and followErr is what it returns.
	followed  []flow.FollowedEntry
	followErr error
}

func (s *fakeSteering) ServeContinues() bool { return s.serving }

func (s *fakeSteering) EngineRuns() (bool, error) { return s.running, s.runningErr }

func (s *fakeSteering) Engine() (flow.EngineInfo, bool, error) {
	if s.engineErr != nil {
		return flow.EngineInfo{}, false, s.engineErr
	}

	return s.engine, s.running, s.runningErr
}

func (s *fakeSteering) JoinRun(ctx context.Context, item, project, file string, options ...flow.RunOption) (flow.ItemResult, error) {
	var in flow.ItemInput
	for _, option := range options {
		option(&in)
	}

	s.joinedSandboxes = append(s.joinedSandboxes, in.Sandbox)
	s.joinedOnOpens = append(s.joinedOnOpens, string(in.OnOpen))
	s.joinedDebounces = append(s.joinedDebounces, in.Debounce)
	s.joinedContinues = append(s.joinedContinues, in.Continues)
	s.joined = append(s.joined, item+"@"+project+" "+file)

	if s.joinRefusal != nil {
		return flow.ItemResult{}, s.joinRefusal
	}

	if in.OnJoined != nil {
		in.OnJoined()
	}

	if s.joinBlock {
		<-ctx.Done()

		return flow.ItemResult{}, ctx.Err()
	}

	result := s.joinResult
	result.Item = item

	if len(s.joinErrs) > 0 {
		err := s.joinErrs[0]
		s.joinErrs = s.joinErrs[1:]

		return result, err
	}

	return result, s.joinErr
}

// CheckStart records the call and returns the refusal that the test set.
func (s *fakeSteering) CheckStart(_ context.Context, item, project, file string, options ...flow.RunOption) error {
	var in flow.ItemInput
	for _, option := range options {
		option(&in)
	}

	s.checked = append(s.checked, item+"@"+project+" "+file+" "+in.Continues)

	return s.startRefusal
}

// RunCommand names the project p for every item and run.
func (s *fakeSteering) RunCommand(id string) string { return "beehest run " + id + " p" }

// OpenRun returns the open run that the test set: a pinned file, or openRun with the stored mode openMode. The mode is the one that the real function gives.
func (s *fakeSteering) OpenRun(_ string) (flow.OpenRun, error) {
	if err := cmp.Or(s.pinnedErr, s.openErr); err != nil {
		return flow.OpenRun{}, err
	}

	if !s.openRun && s.pinned == "" {
		return flow.OpenRun{}, nil
	}

	return flow.OpenRun{Open: true, Run: s.openID, Project: s.openProject, File: s.pinned, Sandbox: flow.ItemInput{Project: "p", Sandbox: s.openMode}.UsedSandbox(), Delayed: s.openDelayed, Pass: s.openPass}, nil
}

func (s *fakeSteering) Status() ([]flow.RunInfo, error) { return s.infos, s.err }

func (s *fakeSteering) Lanes(item string) (flow.ItemLanes, error) {
	s.calls = append(s.calls, "lanes "+item)

	return s.lanes, s.err
}

func (s *fakeSteering) Steps(id string) (flow.RunSteps, error) {
	s.calls = append(s.calls, "steps "+id)

	return s.view, s.err
}

func (s *fakeSteering) Published(id string) ([]flow.PublishedValue, error) {
	s.calls = append(s.calls, "published "+id)

	return s.published, s.publishedErr
}

func (s *fakeSteering) Poll() (flow.PollOutput, bool, error) {
	if s.poll == nil {
		return flow.PollOutput{}, false, s.pollErr
	}

	return *s.poll, true, s.pollErr
}

func (s *fakeSteering) PollNotScheduled() (string, error) { return s.notSched, s.notSchedE }

func (s *fakeSteering) Days(since time.Time) ([]flow.DayFigures, error) {
	s.calls = append(s.calls, "days "+since.Format(time.RFC3339))

	return s.days, s.daysErr
}

func (s *fakeSteering) Hosts(context.Context) ([]host.Reading, error) {
	return s.hosts, s.hostsErr
}

func (s *fakeSteering) AgentsCap() (flow.AgentsCap, bool, error) {
	return s.agentsCap, s.agentsCapOn, s.agentsCapErr
}

func (s *fakeSteering) Schedules() ([]flow.ScheduleInfo, error) {
	return s.schedules, s.schedulesErr
}

func (s *fakeSteering) Answer(item string, reply flow.Reply) (string, error) {
	call := "answer " + item + " " + reply.Text
	if reply.From != "" {
		call = "answer-as " + reply.From + " " + item + " " + reply.Text
	}

	if reply.Key != "" {
		call += " key=" + reply.Key
	}

	if reply.Note != "" {
		call += " note=" + reply.Note
	}

	s.calls = append(s.calls, call)

	if err := cmp.Or(s.answerErrs[item], s.err); err != nil {
		return "", err
	}

	return s.choice, nil
}

func (s *fakeSteering) AnswerWithin(_ context.Context, item string, reply flow.Reply) (string, error) {
	return s.Answer(item, reply)
}

func (s *fakeSteering) Send(item string, msg flow.Outgoing) (string, error) {
	s.calls = append(s.calls, "send "+item+" "+msg.Topic+" "+msg.Key+" "+msg.Sender+" "+string(msg.Value))

	return "id-1", s.err
}

func (s *fakeSteering) Resume(item string) error {
	s.calls = append(s.calls, "resume "+item)

	return cmp.Or(s.resumeErrs[item], s.err)
}

func (s *fakeSteering) FailedRuns(filter flow.FailedFilter) ([]flow.FailedRun, []flow.UnreadableRun, error) {
	s.calls = append(s.calls, "failed-runs")
	s.filters = append(s.filters, filter)

	return s.failed, s.unreadable, s.failedErr
}

// ResumeRun resumes through the method that the two flags pick, and returns the id that resumedIDs holds for the item, or the id of its failed run.
func (s *fakeSteering) ResumeRun(item string, onThisBuild, onThisFile bool) (string, error) {
	resume := s.Resume

	switch {
	case onThisBuild && onThisFile:
		resume = s.ResumeOnThisBuildAndFile
	case onThisBuild:
		resume = s.ResumeOnThisBuild
	case onThisFile:
		resume = s.ResumeOnThisFile
	}

	if err := resume(item); err != nil {
		return "", err
	}

	if id, ok := s.resumedIDs[item]; ok {
		return id, nil
	}

	for _, failed := range s.failed {
		if failed.Item == item {
			return failed.ID, nil
		}
	}

	return "item-" + item + "-r1", nil
}

func (s *fakeSteering) Cancel(item string) error {
	s.calls = append(s.calls, "cancel "+item)

	return s.err
}

func (s *fakeSteering) CancelRun(runID string) error {
	s.calls = append(s.calls, "cancel-run "+runID)

	return s.err
}

func (s *fakeSteering) OpenRound(_ context.Context, base string) (int, error) {
	s.calls = append(s.calls, "open-round "+base)

	return s.round, s.roundErr
}

func (s *fakeSteering) CloseRound(_ context.Context, base string) (int, error) {
	s.calls = append(s.calls, "close-round "+base)

	return s.round, s.roundErr
}

func (s *fakeSteering) RestartRound(_ context.Context, base string) error {
	s.calls = append(s.calls, "restart-round "+base)

	return s.roundErr
}

func (s *fakeSteering) SetGatePriority(item, level string) error {
	s.calls = append(s.calls, "gate-priority "+item+" "+level)

	return s.err
}

func (s *fakeSteering) HoldGate(item string) error {
	s.calls = append(s.calls, "gate-hold "+item)

	return s.err
}

func (s *fakeSteering) ReleaseGate(item string) error {
	s.calls = append(s.calls, "gate-release "+item)

	return s.err
}

func (s *fakeSteering) Close() error {
	s.closeOK = true

	return s.closeErr
}

type flowRig struct {
	runner   *fakeRunner
	steering *fakeSteering
	engineOf func() error
	// onEngine runs when the command asks for an engine, with the options it gave. A test uses it to make the fake engine hold the pool of the database, as the real engine does.
	onEngine func(context.Context, flow.Options) error
	clientOf func() error
	options  flow.Options
	// progress is the line that the fake engine writes to the terminal of the run.
	progress string
	config   config.Config
	dir      string
	engines  int // how many times the run command asked for an engine
	env      map[string]string
	// file is a valid workflow file. execute adds it to beehest run as --workflow when useFile is set and the arguments name none.
	file    string
	useFile bool
	// cards adds the tracker "cards", which has no parent link, to the registry of the build.
	cards bool
	// subagentsEdit makes each agent of the registry one whose subagents can edit files in a step with no edits.
	subagentsEdit bool
	// interruptIgnored is what the command line gets when SIGINT was ignored at the start.
	interruptIgnored bool
	// hangupStops is what the command line gets when SIGHUP was not ignored at the start.
	hangupStops bool
	// logins is the usage read of each agent for the warning at the start of a round. It is nil, and so the build reads none, unless a test sets it.
	logins map[model.Agent]func(context.Context, model.Runner) model.Reading
}

func newRig(t *testing.T) *flowRig {
	t.Helper()

	dir := t.TempDir()
	writeConfig(t, dir, "runners.star", validRunners)
	writeConfig(t, dir, "projects/p.star", validProject)

	flowDir := t.TempDir()
	writeConfig(t, flowDir, "flow.star", oneCommandFile)

	return &flowRig{
		file: filepath.Join(flowDir, "flow.star"), useFile: true,
		runner: &fakeRunner{}, steering: &fakeSteering{}, dir: dir,
		env: map[string]string{stateDirVariable: t.TempDir() + "/state"},
	}
}

func (rig *flowRig) factory() cli.Flow {
	var logins func(flow.Options) map[model.Agent]func(context.Context, model.Runner) model.Reading
	if rig.logins != nil {
		logins = func(flow.Options) map[model.Agent]func(context.Context, model.Runner) model.Reading {
			return rig.logins
		}
	}

	return cli.Flow{
		Logins: logins,
		Now:    func() time.Time { return statusNow },
		Engine: rig.engine,
		Client: func(_ context.Context, _ config.Config, opts flow.Options) (cli.Steering, error) {
			rig.options = opts
			if rig.clientOf != nil {
				if err := rig.clientOf(); err != nil {
					return nil, err
				}
			}

			return rig.steering, nil
		},
	}
}

// engine is the engine factory of the rig. It records the options, runs the hook of the test and writes the progress line before it gives the fake runner.
func (rig *flowRig) engine(ctx context.Context, cfg config.Config, opts flow.Options) (cli.Runner, error) {
	rig.config, rig.options = cfg, opts
	rig.engines++

	if rig.onEngine != nil {
		if err := rig.onEngine(ctx, opts); err != nil {
			return nil, err
		}
	}

	if rig.progress != "" && opts.Progress != nil {
		_, err := io.WriteString(opts.Progress, rig.progress)
		if err != nil {
			return nil, err
		}
	}

	if rig.engineOf != nil {
		return nil, rig.engineOf()
	}

	return rig.runner, nil
}

func (rig *flowRig) execute(ctx context.Context, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer

	if len(args) > 0 && args[0] == "run" && !slices.Contains(args, "--workflow") && rig.useFile {
		args = append(args, "--workflow", rig.file)
	}

	registered := registry()
	for _, entry := range registered.Agents {
		entry.SubagentsEdit = rig.subagentsEdit
	}

	if rig.cards {
		registered = cardsRegistry()
	}

	code := cli.Execute(ctx, append(args, "--config", rig.dir), cli.BuildInfo{Modules: modules(), Registry: registered, Version: "v9", Flow: rig.factory(), InterruptIgnored: rig.interruptIgnored, HangupStops: rig.hangupStops}, rig.env, &stdout, &stderr)

	return code, stdout.String(), stderr.String()
}

// The first client of a run can wait for another command before the database opens, and it has a place to say so.
func TestRun_TheFirstClientOfARunWritesItsWaitToTheErrorOutput(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.clientOf = func() error {
		if rig.options.Progress != nil {
			_, err := io.WriteString(rig.options.Progress, "a line of the client\n")
			assert.NoError(t, err)
		}

		return errFake
	}

	_, _, stderr := rig.execute(t.Context(), "run", "12")

	assert.Contains(t, stderr, "a line of the client")
}

func TestRun_ASentBackItemSaysItWentBackToDraft(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.runner.sentBack = "a review asks for changes"

	code, stdout, stderr := rig.execute(t.Context(), "run", "12")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "item 12 went back to draft: a review asks for changes\n", stdout)
}

func TestRun_AClosedItemSaysThePullRequestWasClosed(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.runner.closed = "the pull request\n  was closed"

	code, stdout, stderr := rig.execute(t.Context(), "run", "12")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "item 12 ended: the pull request was closed\n", stdout)
}

func TestRun_AnItemThatAStepStoppedNamesTheStepTheCodeAndTheOutput(t *testing.T) {
	t.Parallel()

	for output, want := range map[string]string{
		"refused: no scope\n": "item 12 stopped at step check with exit code 2\nrefused: no scope\n",
		"refused":             "item 12 stopped at step check with exit code 2\nrefused\n",
		"":                    "item 12 stopped at step check with exit code 2\n",
	} {
		rig := newRig(t)
		rig.runner.stopped = &flow.Stopped{Step: "check", RC: 2, Output: output}

		code, stdout, stderr := rig.execute(t.Context(), "run", "12")

		require.Equal(t, 1, code, "a stop ends the run without done, so the exit code is not 0")
		assert.Empty(t, stderr)
		assert.Equal(t, want, stdout)
	}
}

func TestRun_TakesTheItemToTheEndAndPassesTheSettingsOfTheConfig(t *testing.T) {
	t.Parallel()

	rig := newRig(t)

	code, stdout, stderr := rig.execute(t.Context(), "run", "12")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "item 12 finished\n", stdout)
	assert.Equal(t, []string{"12@p"}, rig.runner.items)
	assert.Equal(t, 1, rig.runner.count())
	assert.Equal(t, "v9", rig.options.Version)
	assert.Equal(t, 2, rig.options.MaxConcurrent)
	assert.Zero(t, rig.options.ReviewPoll, "the poll is off unless the config sets it")
	assert.Equal(t, rig.env[stateDirVariable], rig.options.StateDir)
	assert.Contains(t, rig.config.Projects, "p")
}

type shutdownMark struct{}

func TestShutdown_ReceivesTheContextOfTheCommandOnEveryPath(t *testing.T) {
	t.Parallel()

	// A serve that stops on a signal has its own test, because the signal reaches every running command.
	for name, tc := range map[string]struct {
		args         []string
		launchFailed bool
	}{
		"run ends the item":  {args: []string{"run", "12"}},
		"run launch fails":   {args: []string{"run", "12"}, launchFailed: true},
		"serve launch fails": {args: []string{"serve"}, launchFailed: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newRig(t)
			if tc.launchFailed {
				rig.runner.launchErr = errFake
			}

			rig.execute(context.WithValue(t.Context(), shutdownMark{}, "command"), tc.args...)

			require.NotNil(t, rig.runner.shutdownContext(), "the command shut the engine down")
			assert.Equal(t, "command", rig.runner.shutdownContext().Value(shutdownMark{}), "the shutdown runs under the context of the command")
		})
	}
}

func TestRun_OverCapGoesToTheEngineAndIsOffByDefault(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	code, _, stderr := rig.execute(t.Context(), "run", "12")
	require.Equal(t, 0, code, stderr)
	assert.False(t, rig.options.OverCap)

	rig = newRig(t)
	code, _, stderr = rig.execute(t.Context(), "run", "12", "--over-cap")
	require.Equal(t, 0, code, stderr)
	assert.True(t, rig.options.OverCap)
}

func TestRun_TheProjectIsNamedOrTheOnlyOneAndNeverGuessed(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		extra     string // a second project file, when set
		args      []string
		wantItems []string
		wantErr   []string
	}{
		{"the_name_picks_one_of_two", "q", []string{"run", "12", "q"}, []string{"12@q"}, nil},
		{"one_project_may_be_omitted", "", []string{"run", "12"}, []string{"12@p"}, nil},
		{"two_projects_without_a_name_are_refused_and_listed", "q", []string{"run", "12"}, nil, []string{"2 projects", "p, q"}},
		{"an_unknown_name_is_refused_and_the_projects_listed", "", []string{"run", "12", "zzz"}, nil, []string{`no project "zzz"`, "use one of p"}},
		{"a_third_argument_is_refused", "", []string{"run", "12", "p", "x"}, nil, []string{"accepts between 1 and 2"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			rig := newRig(t)

			if test.extra != "" {
				writeConfig(t, rig.dir, "projects/"+test.extra+".star", validProject)
			}

			code, _, stderr := rig.execute(t.Context(), test.args...)

			if test.wantErr == nil {
				require.Equal(t, 0, code, stderr)
				assert.Equal(t, test.wantItems, rig.runner.items)

				return
			}

			assert.Equal(t, 1, code)
			assert.Empty(t, rig.runner.items)

			for _, want := range test.wantErr {
				assert.Contains(t, stderr, want)
			}
		})
	}
}

func TestRun_WithNoProjectNamedItTakesTheProjectOfTheOpenRun(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	writeConfig(t, rig.dir, "projects/q.star", validProject)
	rig.steering.openRun, rig.steering.openProject = true, "q"

	code, _, stderr := rig.execute(t.Context(), "run", "12")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, []string{"12@q"}, rig.runner.items)
}

func TestRun_WithNoProjectNamedAndNoOpenRunOfAProjectOfTheConfigItIsRefused(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		open    bool
		project string
		err     error
		named   []string
		bare    bool
		down    bool
		want    string
	}{
		"a store that cannot be opened":   {down: true, want: "fake failure"},
		"no open run":                     {want: "the config holds 2 projects: name one after the item: p, q"},
		"a run of a project that is gone": {open: true, project: "gone", want: "name one after the item: p, q"},
		"an open run that cannot be read": {err: errFake, want: "fake failure"},
		"a named project that no file has takes no project of the open run": {open: true, project: "p", named: []string{"other"}, want: `"other"`},
		"a config with no project reads no open run":                        {err: errFake, bare: true, want: "the config holds no project"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newRig(t)
			if test.bare {
				require.NoError(t, os.Remove(filepath.Join(rig.dir, "projects", "p.star")))
			} else {
				writeConfig(t, rig.dir, "projects/q.star", validProject)
			}

			rig.steering.openRun, rig.steering.openProject, rig.steering.openErr = test.open, test.project, test.err
			if test.down {
				rig.clientOf = func() error { return errFake }
			}

			code, _, stderr := rig.execute(t.Context(), append([]string{"run", "12"}, test.named...)...)

			assert.Equal(t, 1, code)
			assert.Contains(t, stderr, test.want)
			assert.Empty(t, rig.runner.items)
		})
	}
}

func TestRun_ARunThatDoesNotFinishSaysItsProjectWhenTheConfigHoldsMore(t *testing.T) {
	t.Parallel()

	const said = "item 12: this command named project p. The config holds 2 projects"

	for name, test := range map[string]struct {
		extra bool
		set   func(*flowRig)
		args  []string
		says  bool
	}{
		"a failed run":     {true, func(r *flowRig) { r.runner.runErr = errFake }, []string{"run", "12", "p"}, true},
		"a stopped run":    {true, func(r *flowRig) { r.runner.stopped = &flow.Stopped{Step: "check", RC: 2} }, []string{"run", "12", "p"}, true},
		"a finished run":   {true, func(*flowRig) {}, []string{"run", "12", "p"}, false},
		"the only project": {false, func(r *flowRig) { r.runner.runErr = errFake }, []string{"run", "12"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newRig(t)
			if test.extra {
				writeConfig(t, rig.dir, "projects/q.star", validProject)
			}

			test.set(rig)

			_, _, stderr := rig.execute(t.Context(), test.args...)

			assert.Equal(t, test.says, strings.Contains(stderr, "this command named project"), stderr)
			assert.Equal(t, test.says, strings.Contains(stderr, said), stderr)
		})
	}
}

func TestRun_RefusesAConfigWithoutAProject(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.dir = t.TempDir()
	writeConfig(t, rig.dir, "runners.star", validRunners)

	code, _, stderr := rig.execute(t.Context(), "run", "12")

	assert.Equal(t, 1, code)
	assert.Empty(t, rig.runner.items)
	assert.Contains(t, stderr, "holds no project")
}

func TestRun_ReportsEachFailureAndStillShutsTheEngineDown(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		set    func(*flowRig)
		want   string
		wantSD int
	}{
		{"engine_cannot_open", func(r *flowRig) { r.engineOf = func() error { return errFake } }, "fake failure", 0},
		{"launch_fails", func(r *flowRig) { r.runner.launchErr = errFake }, "fake failure", 1},
		{"the_item_fails", func(r *flowRig) { r.runner.runErr = errFake }, "fake failure", 1},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			rig := newRig(t)
			test.set(rig)

			code, _, stderr := rig.execute(t.Context(), "run", "12")

			assert.Equal(t, 1, code)
			assert.Contains(t, stderr, test.want)
			assert.Equal(t, test.wantSD, rig.runner.count())
		})
	}
}

func TestRun_StopsOnInterruptAndTellsHowToContinue(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.runner.block = make(chan struct{})

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	code, _, stderr := rig.execute(ctx, "run", "12")

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "run beehest run again to continue it")
	assert.Equal(t, 1, rig.runner.count())
}

func TestCommands_RefuseABadItemBeforeOpeningAnything(t *testing.T) {
	t.Parallel()

	for _, command := range []string{"run", "resume", "cancel", "answer"} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()

			rig := newRig(t)
			rig.engineOf = func() error { return errFake }
			rig.clientOf = func() error { return errFake }

			args := []string{command, "#12"}
			if command == "answer" {
				args = append(args, "yes")
			}

			code, _, stderr := rig.execute(t.Context(), args...)

			assert.Equal(t, 1, code)
			assert.Contains(t, stderr, "use an item id such as 12 or fix-login")
			assert.NotContains(t, stderr, "fake failure")
		})
	}
}

func TestCommands_RefuseAMissingItem(t *testing.T) {
	t.Parallel()

	for _, command := range []string{"run", "resume", "cancel", "answer"} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()

			code, _, stderr := newRig(t).execute(t.Context(), command)

			assert.Equal(t, 1, code)
			assert.NotEmpty(t, stderr)
		})
	}
}

func TestCommands_RefuseAnUnusableConfigAndAnUnknownStateFolder(t *testing.T) {
	t.Parallel()

	for _, command := range [][]string{{"run", "12"}, {"status"}, {"resume", "12"}, {"cancel", "12"}, {"answer", "12", "yes"}} {
		t.Run(command[0], func(t *testing.T) {
			t.Parallel()

			rig := newRig(t)
			writeConfig(t, rig.dir, "runners.star", "agents(max_concurrent = 0)\n"+validRunners)

			code, _, stderr := rig.execute(t.Context(), command...)

			assert.Equal(t, 2, code)
			assert.Contains(t, stderr, "agents.max_concurrent must be 1 or more")
		})

		t.Run(command[0]+"_without_a_state_folder", func(t *testing.T) {
			t.Parallel()

			rig := newRig(t)
			rig.env = map[string]string{stateDirVariable: "relative/state"}

			code, _, stderr := rig.execute(t.Context(), command...)

			assert.Equal(t, 1, code)
			assert.Contains(t, stderr, "BEEHEST_STATE_DIR")
		})
	}
}

func TestCommands_RefuseAnUnknownIssueStoreAtStartAndNameTheKnownOnes(t *testing.T) {
	t.Parallel()

	for _, command := range [][]string{{"run", "12"}, {"status"}, {"resume", "12"}, {"cancel", "12"}, {"answer", "12", "yes"}} {
		t.Run(command[0], func(t *testing.T) {
			t.Parallel()

			rig := newRig(t)
			writeConfig(t, rig.dir, "projects/p.star", "project(repo = \"o/n\", tracker = \"jira\", forge = \"github\", base_branch = \"main\", gate = \"g\")\n")

			code, _, stderr := rig.execute(t.Context(), command...)

			assert.Equal(t, 2, code)
			assert.Contains(t, stderr, `unknown tracker "jira": use one of beads, github, local`)
		})
	}
}

func TestStatus_ShowsEachRunWithItsQuestionOrItsVersion(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.infos = []flow.RunInfo{
		{ID: "item-1-r1", State: "done"},
		{ID: "item-2-r1", State: "running", Question: "pick\n  option a or b"},
		{ID: "item-3-r1", State: "running", Version: "v1", Stranded: true},
		{ID: "item-4-r1", State: "done", SentBack: "a review asks\nfor changes"},
		{ID: "item-5-r1", State: "running", Merge: "owner_merge"},
		{ID: "item-6-r1", State: "stopped", Stopped: &flow.Stopped{Step: "check", RC: 2, Output: "refused"}},
		{ID: "item-7-r1", State: "running", Version: "v1", Stranded: true, OlderSteps: true},
		{ID: "item-8-r1", State: "done", Closed: "the pull request was closed"},
		{ID: "item-9-r1", State: "running", Others: []string{"ann: 3,\n4", "bob: 7"}},
		{ID: "item-10-r1", State: "failed", Kept: "/state/kept/p/round_2Fx/1"},
	}

	code, stdout, stderr := rig.execute(t.Context(), "status")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "item-1-r1\tdone\nitem-2-r1\trunning\tpaused: pick option a or b\n"+
		"item-3-r1\trunning\tstranded: start the beehest build of version v1 to finish it\n"+
		"item-4-r1\tdone\tsent back to draft: a review asks for changes\n"+
		"item-5-r1\trunning\tmerge: owner_merge\n"+
		"item-6-r1\tstopped\tstopped at check rc 2: refused\n"+
		"item-7-r1\trunning\tstranded: made by an older step format. Start the beehest build that made it to finish it\n"+
		"item-8-r1\tdone\tended: the pull request was closed\n"+
		"item-9-r1\trunning\tother orchestrators: ann: 3, 4; bob: 7\n"+
		"item-10-r1\tfailed\tkept worktree: /state/kept/p/round_2Fx/1\n\nno engine runs\n", stdout)
	assert.True(t, rig.steering.closeOK)
}

func TestStatus_ShowsTheCostTheStepTheGateAndTheRoundsOfEachRun(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.infos = []flow.RunInfo{{
		ID: "a-r1", State: "running",
		RunProgress: flow.RunProgress{
			Spent: agent.Spend{Cost: 3.5}, Cap: 20, Now: "agent:fix#2", Gate: &flow.GateSeen{Passed: boolPtr(false), Head: "abc123"},
			Label: "fix 2/5",
		},
	}, {
		ID: "b-r1", State: "running", Question: "go on?",
		RunProgress: flow.RunProgress{Deadline: statusNow.Add(90 * time.Minute)},
	}, {
		ID: "c-r1", State: "running", RunProgress: flow.RunProgress{Now: "gate", Gate: &flow.GateSeen{State: "queued"}},
	}}

	code, stdout, stderr := rig.execute(t.Context(), "status")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "a-r1\trunning\tspent $3.5 of $20\tnow agent:fix#2\tgate fail at abc123\tfix 2/5\n"+
		"b-r1\trunning\tpaused: go on?\tanswer by 2026-11-03T12:00:00Z, 1h30m left\n"+
		"c-r1\trunning\tnow gate\tgate queued\n\nno engine runs\n", stdout)
}

func TestStatus_CutsLongStopOutputAndOmitsEmptyOutput(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.infos = []flow.RunInfo{
		{ID: "a-r1", State: "stopped", Stopped: &flow.Stopped{Step: "check", RC: 3}},
		{ID: "b-r1", State: "stopped", Stopped: &flow.Stopped{Step: "check", RC: 3, Output: strings.Repeat("x", 200)}},
	}

	code, stdout, stderr := rig.execute(t.Context(), "status")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "a-r1\tstopped\tstopped at check rc 3\n"+
		"b-r1\tstopped\tstopped at check rc 3: "+strings.Repeat("x", 120)+"…\n\nno engine runs\n", stdout)
}

func TestStatus_SaysWhenThereAreNoRunsAndReportsAnError(t *testing.T) {
	t.Parallel()

	rig := newRig(t)

	_, stdout, _ := rig.execute(t.Context(), "status")
	assert.Equal(t, "no runs\n\nno engine runs\n", stdout)

	rig.steering.err = errFake
	code, _, stderr := rig.execute(t.Context(), "status")
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "fake failure")

	rig.clientOf = func() error { return errFake }
	code, _, _ = rig.execute(t.Context(), "status")
	assert.Equal(t, 1, code)
}

func TestStatus_ShowsTheNewestReviewPollInItsOwnSection(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.poll = &flow.PollOutput{At: time.Date(2026, 10, 31, 9, 0, 0, 0, time.UTC), Projects: []flow.PollProject{
		{Project: "alpha", Rows: []review.Row{{Kind: review.KindCIRed, Number: 7, Failed: 2}}},
		{Project: "beta", Unread: "could not read beta: cannot list\nour pull requests"},
		{Project: "gamma"},
		{Project: "delta", NoForge: true},
	}}

	code, stdout, stderr := rig.execute(t.Context(), "status")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "no runs\n\nno engine runs\n\nreview poll at 2026-10-31T09:00:00Z\n"+
		"alpha\tCI-RED     #7 failed=2 not_started=0\n"+
		"beta\tcould not read beta: cannot list our pull requests\n"+
		"gamma\tnothing to review\n"+
		"delta: no forge, not polled\n", stdout)
}

func TestStatus_ShowsAReviewPollThatGaveUpAsAFailureWithItsStatus(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.poll = &flow.PollOutput{At: time.Date(2026, 10, 31, 9, 0, 0, 0, time.UTC), Failure: "MAX_RECOVERY_ATTEMPTS_EXCEEDED"}

	code, stdout, stderr := rig.execute(t.Context(), "status")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "no runs\n\nno engine runs\n\nthe review poll failed at 2026-10-31T09:00:00Z: MAX_RECOVERY_ATTEMPTS_EXCEEDED\n", stdout)
}

func TestStatus_ShowsWhyTheReviewPollIsNotScheduled(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.notSched = "the store\nis locked"

	code, stdout, stderr := rig.execute(t.Context(), "status")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "no runs\n\nno engine runs\n\nthe review poll is not scheduled: the store is locked\n", stdout)

	rig.steering.notSched, rig.steering.notSchedE = "", errFake
	code, _, stderr = rig.execute(t.Context(), "status")

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "fake failure")
}

func TestStatus_ShowsAFailedReviewPollWithItsCause(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.poll = &flow.PollOutput{At: time.Date(2026, 10, 31, 9, 0, 0, 0, time.UTC), Failure: "the store\nis locked"}

	code, stdout, stderr := rig.execute(t.Context(), "status")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "no runs\n\nno engine runs\n\nthe review poll failed at 2026-10-31T09:00:00Z: the store is locked\n", stdout)
}

func TestOptions_TheReviewPollMinutesBecomeTheIntervalOfTheEngine(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	writeConfig(t, rig.dir, "runners.star", "agents(review_poll_minutes = 45)\n"+validRunners)

	code, _, stderr := rig.execute(t.Context(), "run", "12")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, 45*time.Minute, rig.options.ReviewPoll)
}

func TestOptions_TheReviewLookbackIsTheDefaultOfTheConfigAndTheWrittenValueOtherwise(t *testing.T) {
	t.Parallel()

	rig := newRig(t)

	code, _, stderr := rig.execute(t.Context(), "run", "12")
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, 3, rig.options.ReviewLookbackDays)

	rig = newRig(t)
	writeConfig(t, rig.dir, "runners.star", "agents(review_lookback_days = 9)\n"+validRunners)

	code, _, stderr = rig.execute(t.Context(), "run", "12")
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, 9, rig.options.ReviewLookbackDays)
}

func TestOptions_TheCapsOfTheRunTheTreeAndTheWeekReachTheEngine(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	writeConfig(t, rig.dir, "runners.star", "agents(max_run_budget_usd = 20, max_tree_budget_usd = 60, max_week_budget_usd = 250)\n"+validRunners)

	code, _, stderr := rig.execute(t.Context(), "run", "12")

	require.Equal(t, 0, code, stderr)
	assert.InDelta(t, 20.0, rig.options.MaxRunBudget, 0)
	assert.InDelta(t, 60.0, rig.options.MaxTreeBudget, 0)
	assert.InDelta(t, 250.0, rig.options.MaxWeekBudget, 0)
}

func TestOptions_OnlyTheModelsWithADeclaredFreePriceReachTheEngineAsFree(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	writeConfig(t, rig.dir, "runners.star", "price(model = \"m/free\", input = 0, output = 0)\nprice(model = \"m/paid\", input = 0, output = 1)\n"+validRunners)

	code, _, stderr := rig.execute(t.Context(), "run", "12")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, map[string]bool{"m/free": true}, rig.options.FreeModels)
}

func TestOptions_TheDatabaseAddressReachesTheEngineAndNoAddressLeavesSQLite(t *testing.T) {
	t.Parallel()

	rig := newRig(t)

	code, _, stderr := rig.execute(t.Context(), "run", "12")
	require.Equal(t, 0, code, stderr)
	assert.False(t, rig.options.Database.Postgres(), "no address keeps the SQLite files")

	address := url.URL{Scheme: "postgres", User: url.UserPassword("user", "secret"), Host: "db.example:5432", Path: "/beehest"}
	rig.env["BEEHEST_DATABASE_URL"] = address.String()

	code, _, stderr = rig.execute(t.Context(), "run", "12")
	require.Equal(t, 0, code, stderr)
	assert.True(t, rig.options.Database.Postgres())
	assert.Equal(t, "db.example", rig.options.Database.Host())
}

func TestCommands_RefuseADatabaseAddressOfAnotherSchemeBeforeTheEngineStartsAndNeverPrintItsPassword(t *testing.T) {
	t.Parallel()

	for _, command := range [][]string{{"run", "12"}, {"status"}, {"resume", "12"}, {"cancel", "12"}, {"answer", "12", "yes"}} {
		t.Run(command[0], func(t *testing.T) {
			t.Parallel()

			rig := newRig(t)
			address := url.URL{Scheme: "mysql", User: url.UserPassword("user", "secret"), Host: "db.example", Path: "/beehest"}
			rig.env["BEEHEST_DATABASE_URL"] = address.String()

			code, stdout, stderr := rig.execute(t.Context(), command...)

			assert.Equal(t, 1, code)
			assert.Contains(t, stderr, "BEEHEST_DATABASE_URL")
			assert.NotContains(t, stdout+stderr, "secret")
			assert.Zero(t, rig.engines, "the engine never starts")
		})
	}
}

func TestOptions_ThePostgresAddressOfTheEnvironmentReachesTheOptionsOfTheEngineAndNoAddressKeepsSQLite(t *testing.T) {
	t.Parallel()

	rig := newRig(t)

	code, _, stderr := rig.execute(t.Context(), "run", "12")
	require.Equal(t, 0, code, stderr)
	assert.False(t, rig.options.Database.Postgres(), "an unset variable keeps SQLite")

	rig = newRig(t)
	address := url.URL{Scheme: "postgres", User: url.UserPassword("user", "secret"), Host: "db.example:5432", Path: "/beehest"}
	rig.env["BEEHEST_DATABASE_URL"] = address.String()

	code, _, stderr = rig.execute(t.Context(), "run", "12")
	require.Equal(t, 0, code, stderr)
	assert.True(t, rig.options.Database.Postgres())
	assert.Equal(t, "db.example", rig.options.Database.Host())
}

func TestOptions_MaxWaitingIsMaxConcurrentByDefaultAndTheWrittenValueOtherwise(t *testing.T) {
	t.Parallel()

	for text, want := range map[string]int{"agents(max_concurrent = 3)\n": 3, "agents(max_concurrent = 3, max_waiting = 0)\n": 0} {
		rig := newRig(t)
		writeConfig(t, rig.dir, "runners.star", text+validRunners)

		code, _, stderr := rig.execute(t.Context(), "run", "12")
		require.Equal(t, 0, code, stderr)
		assert.Equal(t, want, rig.options.MaxWaiting, text)
	}
}

func TestOptions_PerLoginIsTheOneOfTheConfigByDefaultAndTheWrittenValueOtherwise(t *testing.T) {
	t.Parallel()

	rig := newRig(t)

	code, _, stderr := rig.execute(t.Context(), "run", "12")
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, 1, rig.options.PerLogin)

	rig = newRig(t)
	writeConfig(t, rig.dir, "runners.star", "agents(per_login = 2)\n"+validRunners)

	code, _, stderr = rig.execute(t.Context(), "run", "12")
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, 2, rig.options.PerLogin)
}

func TestOptions_TheRetentionDaysBecomeTheAgeOfTheEngineAndZeroKeepsTheRuns(t *testing.T) {
	t.Parallel()

	rig := newRig(t)

	code, _, stderr := rig.execute(t.Context(), "run", "12")
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, 7*24*time.Hour, rig.options.Retention, "the default is the 7 days that the engine always used")
	assert.False(t, rig.options.KeepRuns)

	rig = newRig(t)
	writeConfig(t, rig.dir, "runners.star", "agents(retention_days = 30)\n"+validRunners)

	code, _, stderr = rig.execute(t.Context(), "run", "12")
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, 30*24*time.Hour, rig.options.Retention)

	rig = newRig(t)
	writeConfig(t, rig.dir, "runners.star", "agents(retention_days = 0)\n"+validRunners)

	code, _, stderr = rig.execute(t.Context(), "run", "12")
	require.Equal(t, 0, code, stderr)
	assert.True(t, rig.options.KeepRuns)
}

func TestStatus_ReportsAReviewPollThatCannotBeRead(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.pollErr = errFake

	code, _, stderr := rig.execute(t.Context(), "status")

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "fake failure")
}

func TestSteeringCommands_PassTheItemAndTheJoinedAnswerToTheClient(t *testing.T) {
	t.Parallel()

	rig := newRig(t)

	for _, args := range [][]string{{"answer", "12", "use", "option", "b"}, {"resume", "12"}, {"cancel", "12"}} {
		code, _, stderr := rig.execute(t.Context(), args...)
		require.Equal(t, 0, code, stderr)
	}

	assert.Equal(t, []string{"answer 12 use option b", "resume 12", "cancel 12"}, rig.steering.calls)
}

func TestAnswerCommand_TheAsFlagNamesThePersonWhoAnswers(t *testing.T) {
	t.Parallel()

	rig := newRig(t)

	code, _, stderr := rig.execute(t.Context(), "answer", "12", "--as", "ana", "yes", "please")
	require.Equal(t, 0, code, stderr)

	assert.Equal(t, []string{"answer-as ana 12 yes please"}, rig.steering.calls)
}

func TestAnswerCommand_TheKeyFlagGoesWithTheAnswerOfOneItemAndOfEveryItem(t *testing.T) {
	t.Parallel()

	rig := newRig(t)

	code, _, stderr := rig.execute(t.Context(), "answer", "12", "--key", "k1", "yes")
	require.Equal(t, 0, code, stderr)

	assert.Equal(t, []string{"answer 12 yes key=k1"}, rig.steering.calls)
}

func TestStatus_ShowsThePeopleTheChoicesAndWhoAnswered(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.infos = []flow.RunInfo{{
		ID: "run-1", State: "running", Question: "Ship it?",
		Asked: &flow.Asked{From: []string{"ana", "bo", "cy"}, Quorum: 2, Choices: []string{"yes", "no\nway"}, Heard: []string{"ana"}},
	}}

	code, stdout, stderr := rig.execute(t.Context(), "status")
	require.Equal(t, 0, code, stderr)

	assert.Contains(t, stdout, "paused: Ship it?\tasks ana, bo, cy, 1 of 2 answered (ana); choices yes, no way")
}

func TestResumeCommand_TheOnThisBuildFlagMovesTheRunToThisBuild(t *testing.T) {
	t.Parallel()

	rig := newRig(t)

	code, _, stderr := rig.execute(t.Context(), "resume", "12", "--on-this-build")
	require.Equal(t, 0, code, stderr)

	assert.Equal(t, []string{"resume-here 12"}, rig.steering.calls)
}

func (s *fakeSteering) ResumeOnThisBuild(item string) error {
	s.calls = append(s.calls, "resume-here "+item)

	return cmp.Or(s.resumeErrs[item], s.err)
}

func (s *fakeSteering) ResumeOnThisFile(item string) error {
	s.calls = append(s.calls, "resume-file "+item)

	return cmp.Or(s.resumeErrs[item], s.err)
}

func (s *fakeSteering) ResumeOnThisBuildAndFile(item string) error {
	s.calls = append(s.calls, "resume-here-file "+item)

	return cmp.Or(s.resumeErrs[item], s.err)
}

func TestResumeCommand_TheOnThisFileFlagPutsTheRunOnTheFileAsItIsNow(t *testing.T) {
	t.Parallel()

	rig := newRig(t)

	code, _, stderr := rig.execute(t.Context(), "resume", "12", "--on-this-file")
	require.Equal(t, 0, code, stderr)

	assert.Equal(t, []string{"resume-file 12"}, rig.steering.calls)
}

func TestResumeCommand_TheHelpOfTheOnThisFileFlagNamesTheCallsThatCostAgain(t *testing.T) {
	t.Parallel()

	code, stdout, stderr := newRig(t).execute(t.Context(), "resume", "--help")
	require.Equal(t, 0, code, stderr)

	assert.Equal(t, 2, strings.Count(stdout, "an agent call whose line or column moved runs again and costs again"), "the text of the command and the flag name the cost:\n%s", stdout)
}

func TestResumeCommand_TheTwoFlagsTogetherMakeOneMove(t *testing.T) {
	t.Parallel()

	rig := newRig(t)

	code, _, stderr := rig.execute(t.Context(), "resume", "12", "--on-this-build", "--on-this-file")
	require.Equal(t, 0, code, stderr)

	assert.Equal(t, []string{"resume-here-file 12"}, rig.steering.calls, "one call does both, so the run is canceled and rewound once")
}

func TestResumeCommand_TheOnThisFileRefusalOfTheRunReachesTheOwner(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.resumeErrs = map[string]error{"12": errors.New("item-12-r1 is done")}

	code, _, stderr := rig.execute(t.Context(), "resume", "12", "--on-this-file")

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "item-12-r1 is done")
}

func TestFlowCommands_AreAbsentWithoutTheirFactories(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer

	code := cli.Execute(t.Context(), []string{"status"}, cli.BuildInfo{Registry: registry(), Version: "x"}, map[string]string{}, &stdout, &stderr)

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr.String(), "unknown command")
}

func TestFlowCommands_FailWhenThereIsNoConfigFolderToFind(t *testing.T) {
	t.Setenv("HOME", "")

	var stdout, stderr bytes.Buffer

	code := cli.Execute(t.Context(), []string{"status"}, cli.BuildInfo{Modules: modules(), Registry: registry(), Version: "x", Flow: newRig(t).factory()}, map[string]string{}, &stdout, &stderr)

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr.String(), "cannot find the home folder")
}

func TestRoundItem_RunCancelAndStatusAcceptARoundIdWithASlash(t *testing.T) {
	t.Parallel()

	rig := newRig(t)

	code, stdout, stderr := rig.execute(t.Context(), "run", "round/integration/s1")
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "item round/integration/s1 finished\n", stdout)
	assert.Equal(t, []string{"round/integration/s1@p"}, rig.runner.items)

	code, _, stderr = rig.execute(t.Context(), "cancel", "round/integration/s1")
	require.Equal(t, 0, code, stderr)

	assert.Equal(t, []string{"cancel round/integration/s1"}, rig.steering.calls)

	rig.steering.infos = []flow.RunInfo{
		{ID: "item-round/integration/s1-r1", State: "done", Item: "round/integration/s1", Project: "p"},
		{ID: "round-integration/s1-r1-p1", State: "running", Item: "round/integration/s1", Project: "p"},
	}

	code, stdout, stderr = rig.execute(t.Context(), "status", "--json")
	require.Equal(t, 0, code, stderr)

	var list struct {
		Runs []runFields `json:"runs"`
	}

	require.NoError(t, json.Unmarshal([]byte(stdout), &list), stdout)
	require.Len(t, list.Runs, 2)
	assert.Equal(t, "round-integration/s1-r1-p1", list.Runs[1].ID, "the pass run is listed beside the item run")
	assert.Equal(t, "round/integration/s1", list.Runs[1].Item)
}

func TestCancel_RunStopsTheOneRunByItsIdAndRefusesAnItemBesideIt(t *testing.T) {
	t.Parallel()

	rig := newRig(t)

	code, _, stderr := rig.execute(t.Context(), "cancel", "--run", "round-integration/s1-r1-p1")
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, []string{"cancel-run round-integration/s1-r1-p1"}, rig.steering.calls)

	rig = newRig(t)

	code, _, stderr = rig.execute(t.Context(), "cancel", "--run", "item-12-r1", "12")
	assert.NotEqual(t, 0, code)
	assert.Contains(t, stderr, "give a run id with --run and no item")
	assert.Empty(t, rig.steering.calls)
}

func TestRun_RefusesABinaryWithNoStepModulesBeforeItChecksTheFile(t *testing.T) {
	t.Parallel()

	rig := newRig(t)

	var stdout, stderr bytes.Buffer

	code := cli.Execute(t.Context(), []string{"run", "12", "--workflow", rig.file, "--config", rig.dir}, cli.BuildInfo{Registry: registry(), Version: "v9", Flow: rig.factory()}, rig.env, &stdout, &stderr)

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr.String(), "the composition root passed no step modules")
}

func TestOptions_AStateFolderInsideTheSourceFolderOfAProjectStopsTheEngineBeforeItStarts(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	source := t.TempDir()
	state := filepath.Join(source, "a", "state")
	rig.env[stateDirVariable] = state
	writeConfig(t, rig.dir, "projects/p.star", localSourceProject(source))

	code, _, stderr := rig.execute(t.Context(), "run", "12")

	require.NotEqual(t, 0, code)
	assert.Equal(t, 0, rig.engines)
	assert.Contains(t, stderr, "the state folder "+state+" is inside the source folder "+source+" of project p. Set BEEHEST_STATE_DIR to a folder outside the source folder.")
}

func TestFlowOptions_RefuseATempFolderInsideTheSourceFolder(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	source := t.TempDir()
	temp := filepath.Join(source, "tmp")
	rig.env["TMPDIR"] = temp
	writeConfig(t, rig.dir, "projects/p.star", localSourceProject(source))

	code, _, stderr := rig.execute(t.Context(), "run", "12")

	require.NotEqual(t, 0, code)
	assert.Equal(t, 0, rig.engines)
	assert.Contains(t, stderr, "the temporary folder "+temp+" is inside the source folder "+source+" of project p. Set TMPDIR to a folder outside the source folder.")
}

func TestFlowOptions_RefuseTheStateFolderBeforeTheTempFolderWhenBothLieInsideTheSourceFolder(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	source := t.TempDir()
	rig.env[stateDirVariable] = filepath.Join(source, "state")
	rig.env["TMPDIR"] = filepath.Join(source, "tmp")
	writeConfig(t, rig.dir, "projects/p.star", localSourceProject(source))

	code, _, stderr := rig.execute(t.Context(), "run", "12")

	require.NotEqual(t, 0, code)
	assert.Contains(t, stderr, "the state folder ")
	assert.NotContains(t, stderr, "the temporary folder")
}

func TestFlowOptions_AcceptAnEmptyTMPDIRInsideASourceFolder(t *testing.T) {
	rig := newRig(t)
	source := t.TempDir()
	rig.env["TMPDIR"] = ""
	writeConfig(t, rig.dir, "projects/p.star", localSourceProject(source))
	t.Chdir(source)

	code, _, stderr := rig.execute(t.Context(), "run", "12")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, 1, rig.engines)
}
