package flow

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/ledger"
	"github.com/tobocop2/beehest/internal/proc"
)

const (
	groupPoll = 10 * time.Millisecond
	// groupStay is longer than the time a SIGKILL needs to land and be reaped, so a kill sent by the code under test is seen inside the window.
	groupStay = 500 * time.Millisecond
)

// startSleeper starts a real sleep in its own process group and reaps it when it dies. The sleep is longer than any wait of a test, so its own end is not read as a kill.
func startSleeper(t *testing.T) int {
	t.Helper()

	cmd := proc.GroupCommand(context.Background(), "sleep", []string{"600"}, t.TempDir())
	require.NoError(t, cmd.Start())

	go func() { _ = cmd.Wait() }() //nolint:errcheck // the exit status of the killed sleeper is not read

	t.Cleanup(func() { _ = proc.KillGroupID(cmd.Process.Pid) }) //nolint:errcheck // ESRCH means the test killed it already

	return cmd.Process.Pid
}

func alive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}

func requireDies(t *testing.T, pid int) {
	t.Helper()

	waitOn(t, waiting[struct{}]{what: "process " + strconv.Itoa(pid) + " to die", read: func() (struct{}, bool, error) { return struct{}{}, !alive(pid), nil }})
}

// requireStayAlive fails when any of the processes dies inside the window groupStay.
func requireStayAlive(t *testing.T, msg string, pids ...int) {
	t.Helper()

	require.Never(t, func() bool {
		for _, pid := range pids {
			if !alive(pid) {
				return true
			}
		}

		return false
	}, groupStay, groupPoll, msg)
}

func newGroups(t *testing.T) *groups {
	t.Helper()

	return &groups{path: groupsFile(t.TempDir())}
}

func writeRow(t *testing.T, g *groups, pid int, started string) {
	t.Helper()
	require.NoError(t, os.WriteFile(g.path, []byte(strconv.Itoa(pid)+rowSeparator+started+"\n"), pgidFileMode))
}

func TestGroups_ReapKillsTheGroupAnEarlierWorkerLeft(t *testing.T) {
	t.Parallel()

	g := newGroups(t)
	pid := startSleeper(t)
	started, err := proc.StartTime(t.Context(), pid)
	require.NoError(t, err)
	writeRow(t, g, pid, started)

	done, err := g.reap(t.Context())

	require.NoError(t, err)
	assert.Equal(t, 1, done.killed)
	assert.Empty(t, done.left)
	requireDies(t, pid)

	data, err := os.ReadFile(g.path)
	require.NoError(t, err)
	assert.Empty(t, data, "the file is empty after the reap")
}

func TestGroups_ReapSparesAProcessThatReusedTheIdWithAnotherStartTime(t *testing.T) {
	t.Parallel()

	g := newGroups(t)
	pid := startSleeper(t)
	writeRow(t, g, pid, "Thu Jan  1 00:00:00 1970")

	done, err := g.reap(t.Context())

	require.NoError(t, err)
	assert.Zero(t, done.killed)
	assert.Equal(t, []int{pid}, done.left)
	assert.True(t, alive(pid), "the unrelated process must live")
}

// startOrphan starts a group whose leader ends at once and leaves a sleeper in it. It returns the id of the group, the start time of its leader and the sleeper.
func startOrphan(t *testing.T) (int, string, int) {
	t.Helper()

	release := filepath.Join(t.TempDir(), "release")
	cmd := proc.GroupCommand(context.Background(), "sh", []string{"-c", "sleep 60 > /dev/null & echo $!; " + exectest.LoopUntil(`[ -e "$0" ]`), release}, "")
	out, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = proc.KillGroupID(cmd.Process.Pid) }) //nolint:errcheck // ESRCH means the group has no member left

	var sleeper int

	_, err = fmt.Fscan(out, &sleeper)
	require.NoError(t, err)

	started, err := proc.StartTime(t.Context(), cmd.Process.Pid)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(release, nil, 0o600))
	require.NoError(t, cmd.Wait())

	return cmd.Process.Pid, started, sleeper
}

func TestGroups_AGroupWhoseLeaderIsGoneStaysBecauseNothingProvesIt(t *testing.T) {
	t.Parallel()

	g := newGroups(t)
	pgid, started, sleeper := startOrphan(t)
	writeRow(t, g, pgid, started)

	done, err := g.reap(t.Context())
	require.NoError(t, err)
	assert.Zero(t, done.killed)
	assert.Equal(t, []int{pgid}, done.left)

	g.stop = (&stopping{err: errors.New("Access denied")}).stop
	writeUnitRow(t, g, pgid, started, "beehest-denied")

	done, err = g.reap(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []int{pgid}, done.left, "a scope that did not stop can still hold the group")

	g.rows = []groupRow{{pgid: pgid, started: started}}
	_, err = g.killAll(t.Context())
	require.NoError(t, err)

	requireStayAlive(t, "a restart or a shutdown killed a group by its id alone", sleeper)
}

func TestGroups_KillAllSparesAProcessThatReusedTheIdWithAnotherStartTime(t *testing.T) {
	t.Parallel()

	g := newGroups(t)
	pid := startSleeper(t)
	g.rows = []groupRow{{pgid: pid, started: "Thu Jan  1 00:00:00 1970"}}

	_, err := g.killAll(t.Context())

	require.NoError(t, err)
	requireStayAlive(t, "the unrelated process must live", pid)
}

func TestGroups_EndKillsAProvenGroupAfterTheContextEnded(t *testing.T) {
	t.Parallel()

	g := newGroups(t)
	pid := startSleeper(t)
	require.NoError(t, g.add(t.Context(), &attempt{id: "a"}, pid, ""))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	end := g.end(ctx, g.rows[0])

	require.NoError(t, end.failed)
	require.True(t, end.killed, "a shutdown whose context ended still reads the start time and kills")
	requireDies(t, pid)
}

func TestGroups_ReapSkipsLinesThatDoNotParseAndAMissingFile(t *testing.T) {
	t.Parallel()

	g := newGroups(t)
	done, err := g.reap(t.Context())
	require.NoError(t, err)
	assert.Zero(t, done.killed)

	require.NoError(t, os.WriteFile(g.path, []byte("junk\nx"+rowSeparator+"y\n0"+rowSeparator+"y\n"), pgidFileMode))

	done, err = g.reap(t.Context())
	require.NoError(t, err)
	assert.Zero(t, done.killed)
}

func TestGroups_ReapReportsAnUnreadableFile(t *testing.T) {
	t.Parallel()

	g := &groups{path: t.TempDir()}

	_, err := g.reap(t.Context())

	require.Error(t, err)
}

func TestGroups_AddKeepsTheFilePrivateAndRecordsTheStartTime(t *testing.T) {
	t.Parallel()

	g := newGroups(t)
	pid := startSleeper(t)

	require.NoError(t, g.add(t.Context(), &attempt{id: "12/implement/0"}, pid, ""))

	info, err := os.Stat(g.path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(pgidFileMode), info.Mode().Perm())

	started, err := proc.StartTime(t.Context(), pid)
	require.NoError(t, err)

	data, err := os.ReadFile(g.path)
	require.NoError(t, err)
	assert.Equal(t, strconv.Itoa(pid)+rowSeparator+started+strings.Repeat(rowSeparator, 3)+"\n", string(data), "an agent with no scope has an empty unit")
}

func TestGroups_ARowHoldsTheUnitOfTheScope(t *testing.T) {
	t.Parallel()

	g := newGroups(t)
	pid := startSleeper(t)

	require.NoError(t, g.add(t.Context(), &attempt{id: "12/implement/0"}, pid, "beehest-abc"))

	started, err := proc.StartTime(t.Context(), pid)
	require.NoError(t, err)

	data, err := os.ReadFile(g.path)
	require.NoError(t, err)
	assert.Equal(t, strconv.Itoa(pid)+rowSeparator+started+rowSeparator+"beehest-abc"+strings.Repeat(rowSeparator, 2)+"\n", string(data), "the unit is the third field of the row")
}

// stopping is a stop of a scope that records each unit it gets and answers with err.
type stopping struct {
	mu    sync.Mutex
	units []string
	err   error
}

func (s *stopping) stop(_ context.Context, unit string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.units = append(s.units, unit)

	return s.err
}

// writeUnitRow writes a row of three fields.
func writeUnitRow(t *testing.T, g *groups, pid int, started, unit string) {
	t.Helper()
	require.NoError(t, os.WriteFile(g.path, []byte(strconv.Itoa(pid)+rowSeparator+started+rowSeparator+unit+"\n"), pgidFileMode))
}

// The group is killed before the unit stops. The name keeps the old order because examples/remediation/CONFORMANCE.md cites it.
func TestGroups_ReapStopsTheUnitOfARowThenKillsTheGroup(t *testing.T) {
	t.Parallel()

	g := newGroups(t)
	stops := &stopping{}
	g.stop = stops.stop
	pid := startSleeper(t)
	started, err := proc.StartTime(t.Context(), pid)
	require.NoError(t, err)
	writeUnitRow(t, g, pid, started, "beehest-abc")

	done, err := g.reap(t.Context())

	require.NoError(t, err)
	require.NoError(t, done.failed)
	assert.Equal(t, 1, done.killed)
	assert.Equal(t, []string{"beehest-abc"}, stops.units, "the scope of the row stopped")
	requireDies(t, pid)
}

func TestGroups_ReapStopsTheUnitOfARowWhoseLeaderIsGoneOrWasReused(t *testing.T) {
	t.Parallel()

	g := newGroups(t)
	stops := &stopping{}
	g.stop = stops.stop
	pid := startSleeper(t)
	writeUnitRow(t, g, pid, "Thu Jan  1 00:00:00 1970", "beehest-reused")

	done, err := g.reap(t.Context())

	require.NoError(t, err)
	assert.Zero(t, done.killed, "the group of the reused id stays")
	assert.Empty(t, done.left, "the scope held every process of the row, so the group is of another program")
	assert.True(t, alive(pid), "the unrelated process lives")
	assert.Equal(t, []string{"beehest-reused"}, stops.units, "a unit has a name that no other process has, so its stop needs no start time")
}

func TestGroups_ARowWithNoUnitIsKilledByGroupOnly(t *testing.T) {
	t.Parallel()

	for name, text := range map[string]string{"two_fields": "", "three_fields_with_an_empty_unit": rowSeparator} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			g := newGroups(t)
			stops := &stopping{}
			g.stop = stops.stop
			pid := startSleeper(t)
			started, err := proc.StartTime(t.Context(), pid)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(g.path, []byte(strconv.Itoa(pid)+rowSeparator+started+text+"\n"), pgidFileMode))

			done, err := g.reap(t.Context())

			require.NoError(t, err)
			assert.Equal(t, 1, done.killed)
			assert.Empty(t, stops.units, "no scope to stop")
			requireDies(t, pid)
		})
	}
}

func TestGroups_AScopeThatCannotStopIsReportedAndTheGroupIsStillKilled(t *testing.T) {
	t.Parallel()

	g := newGroups(t)
	stops := &stopping{err: errors.New("Access denied")}
	g.stop = stops.stop
	pid := startSleeper(t)
	started, err := proc.StartTime(t.Context(), pid)
	require.NoError(t, err)
	writeUnitRow(t, g, pid, started, "beehest-denied")

	done, err := g.reap(t.Context())

	require.NoError(t, err, "a scope that cannot stop does not stop the start")
	require.ErrorContains(t, done.failed, "Access denied")
	assert.Equal(t, 1, done.killed)
	requireDies(t, pid)
}

func TestGroups_AddRefusesAProcessThatIsGone(t *testing.T) {
	t.Parallel()

	g := newGroups(t)

	require.ErrorIs(t, g.add(t.Context(), &attempt{id: "12/implement/0"}, 1<<22, ""), proc.ErrNoProcess)
}

func TestGroups_WriteReportsAFolderThatIsGone(t *testing.T) {
	t.Parallel()

	g := &groups{path: filepath.Join(t.TempDir(), "missing", pgidFileName)}

	require.Error(t, g.write())
}

func TestGroups_KillAllKillsEveryRecordedGroup(t *testing.T) {
	t.Parallel()

	g := newGroups(t)
	first, second := startSleeper(t), startSleeper(t)
	require.NoError(t, g.add(t.Context(), &attempt{id: "a"}, first, ""))
	require.NoError(t, g.add(t.Context(), &attempt{id: "b"}, second, ""))

	done, err := g.killAll(t.Context())

	require.NoError(t, err)
	require.NoError(t, done.failed)
	requireDies(t, first)
	requireDies(t, second)
}

// A stop of a scope can hang, so the group of the row dies before it: the group is dead while the stop of the scope still waits.
func TestGroups_KillAllKillsTheGroupBeforeItStopsTheScope(t *testing.T) {
	t.Parallel()

	g := newGroups(t)
	waits, release := make(chan struct{}), make(chan struct{})
	g.stop = func(context.Context, string) error {
		close(waits)
		<-release

		return nil
	}
	letGo := sync.OnceFunc(func() { close(release) })

	defer letGo()

	pid := startSleeper(t)
	require.NoError(t, g.add(t.Context(), &attempt{id: "a"}, pid, "beehest-a"))

	ended := make(chan error, 1)

	go func() {
		_, err := g.killAll(t.Context())
		ended <- err
	}()

	waitOn(t, waiting[struct{}]{what: "the stop of the scope", ch: waits})
	requireDies(t, pid)

	letGo()
	require.NoError(t, waitOn(t, waiting[error]{what: "the end of killAll", ch: ended}))
}

func TestGroups_KillAllStopsEachScopeWhileItsRowIsStillInTheFileThenEmptiesTheFile(t *testing.T) {
	t.Parallel()

	g := newGroups(t)

	var (
		mu            sync.Mutex
		units, inFile []string
	)

	g.stop = func(_ context.Context, unit string) error {
		data, err := os.ReadFile(g.path)
		if err != nil {
			return err
		}

		mu.Lock()
		defer mu.Unlock()

		units = append(units, unit)
		if strings.Contains(string(data), rowSeparator+unit+rowSeparator) {
			inFile = append(inFile, unit)
		}

		return nil
	}

	first, second, bare := startSleeper(t), startSleeper(t), startSleeper(t)
	require.NoError(t, g.add(t.Context(), &attempt{id: "a"}, first, "beehest-a"))
	require.NoError(t, g.add(t.Context(), &attempt{id: "b"}, bare, ""))
	require.NoError(t, g.add(t.Context(), &attempt{id: "c"}, second, "beehest-c"))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	done, err := g.killAll(ctx)

	require.NoError(t, err)
	require.NoError(t, done.failed)
	assert.ElementsMatch(t, []string{"beehest-a", "beehest-c"}, units, "each scope stops once, and a row with no scope calls no stop")
	assert.ElementsMatch(t, units, inFile, "each row was in the file when its stop ran")
	data, err := os.ReadFile(g.path)
	require.NoError(t, err)
	assert.Empty(t, data)
	requireDies(t, first)
	requireDies(t, second)
	requireDies(t, bare)
}

func TestGroups_KillAllKeepsTheRowOfAScopeThatCannotStopAndKillsEveryGroup(t *testing.T) {
	t.Parallel()

	g := newGroups(t)
	g.stop = func(_ context.Context, unit string) error {
		if unit == "beehest-denied" {
			return errors.New("Access denied")
		}

		return nil
	}

	denied, fine := startSleeper(t), startSleeper(t)
	require.NoError(t, g.add(t.Context(), &attempt{id: "a"}, denied, "beehest-denied"))
	require.NoError(t, g.add(t.Context(), &attempt{id: "b"}, fine, "beehest-fine"))

	done, err := g.killAll(t.Context())

	require.NoError(t, err, "a scope that cannot stop does not stop the shutdown")
	require.ErrorContains(t, done.failed, "Access denied")
	data, err := os.ReadFile(g.path)
	require.NoError(t, err)
	assert.Contains(t, string(data), "beehest-denied", "the next start tries the stop again")
	assert.NotContains(t, string(data), "beehest-fine")
	requireDies(t, denied)
	requireDies(t, fine)
}

func TestGroups_ReleaseKeepsTheRowOfAScopeThatKillAllCouldNotStopAndDropsTheOthers(t *testing.T) {
	t.Parallel()

	g := newGroups(t)
	g.stop = func(_ context.Context, unit string) error {
		if unit == "beehest-denied" {
			return errors.New("Access denied")
		}

		return nil
	}

	denied, fine := &attempt{id: "a"}, &attempt{id: "b"}
	require.NoError(t, g.add(t.Context(), denied, startSleeper(t), "beehest-denied"))
	require.NoError(t, g.add(t.Context(), fine, startSleeper(t), "beehest-fine"))

	_, err := g.killAll(t.Context())
	require.NoError(t, err)

	require.NoError(t, g.release(denied))
	require.NoError(t, g.release(fine))

	data, err := os.ReadFile(g.path)
	require.NoError(t, err)
	assert.Contains(t, string(data), "beehest-denied", "the end of the attempt does not drop the row that the next start must stop")
	assert.NotContains(t, string(data), "beehest-fine")
}

func TestGroups_KillAllReportsAFileThatCannotBeWritten(t *testing.T) {
	t.Parallel()

	g := &groups{path: filepath.Join(t.TempDir(), "missing", pgidFileName)}

	_, err := g.killAll(t.Context())

	require.Error(t, err)
}

func TestShutdown_LogsAScopeThatCannotStop(t *testing.T) {
	t.Parallel()

	engine := idleEngine(t, newHarness(t))
	stops := &stopping{err: errors.New("Access denied")}
	engine.procs.stop = stops.stop
	pid := startSleeper(t)
	require.NoError(t, engine.procs.add(t.Context(), &attempt{id: "a"}, pid, "beehest-denied"))

	var logged bytes.Buffer

	engine.logger = newLogger(&logged, runRedactor(nil))

	require.NoError(t, engine.Shutdown(t.Context()))

	assert.Contains(t, logged.String(), "cannot stop the systemd scope of an agent at shutdown")
	assert.Contains(t, logged.String(), "Access denied")
	assert.Equal(t, []string{"beehest-denied"}, stops.units)
	data, err := os.ReadFile(engine.procs.path)
	require.NoError(t, err)
	assert.Contains(t, string(data), "beehest-denied", "the row of the scope that did not stop stays for the next start")
	requireDies(t, pid)
}

func TestShutdown_KeepsTheRowOfAScopeThatCannotStopWhenTheAttemptEndsAfterIt(t *testing.T) {
	t.Parallel()

	engine := idleEngine(t, newHarness(t))
	engine.procs.stop = (&stopping{err: errors.New("Access denied")}).stop
	a := &attempt{id: "a"}
	require.NoError(t, engine.procs.add(t.Context(), a, startSleeper(t), "beehest-denied"))

	require.NoError(t, engine.Shutdown(t.Context()))
	engine.endGroups(a)

	data, err := os.ReadFile(engine.procs.path)
	require.NoError(t, err)
	assert.Contains(t, string(data), "beehest-denied", "the agent phase ends after the shutdown, and the next start still has the scope to stop")
}

// blockingAgents starts a real sleeper under the context of the request, as the runner of the agent does, reports it, and returns only when the test lets it.
type blockingAgents struct {
	pid     chan int
	proceed chan struct{}
}

func (b blockingAgents) Run(ctx context.Context, request AgentRequest) (agent.Result, error) {
	// The sleeper outlives the wait of requireDies, so only a kill of the group ends it in time.
	cmd := proc.GroupCommand(ctx, "sleep", []string{"600"}, "")
	if err := cmd.Start(); err != nil {
		return agent.Result{}, err
	}

	go func() { _ = cmd.Wait() }() //nolint:errcheck // the exit status of the killed sleeper is not read

	request.Started(cmd.Process.Pid, request.Scope)
	b.pid <- cmd.Process.Pid
	hang(b.proceed)

	return agent.Result{Outcome: agent.OutcomeExited}, nil
}

// procRun is the run that holds a trusted claim in an engine from newProcEngine: the phases of these tests belong to it.
const procRun = "run-proc"

// runningEngine is the context of an engine that nothing stopped, for an engine with no store.
type runningEngine struct{ dbos.Context }

func (runningEngine) Err() error { return nil }

func (runningEngine) Done() <-chan struct{} { return nil }

func (runningEngine) GetWorkflowSteps(dbos.Client, string, ...dbos.GetWorkflowStepsOption) ([]dbos.StepInfo, error) {
	return nil, errors.New("the engine of this test has no store")
}

func newProcEngine(t *testing.T, agents agents) *Engine {
	t.Helper()

	held, err := ledger.Open(t.Context(), config.Database{}, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, held.Close()) })

	engine := &Engine{ctx: runningEngine{}, deps: Deps{Agents: agents, Trees: fakeTrees{}}, procs: newGroups(t), logger: newLogger(io.Discard, runRedactor(nil)), ledger: held, perLogin: 8, maxConcurrent: 8, maxReviewConcurrent: 8}
	holdClaim(engine, procRun, claimHold{renewed: time.Now()})

	return engine
}

// runAgentOf waits for the claim of the run of the phase, then runs the agent of the phase under it, as the phase does.
func runAgentOf(ctx context.Context, engine *Engine, in PhaseInput) (PhaseOutput, error) {
	claim, _, err := engine.awaitClaim(ctx, in)
	if err != nil {
		return PhaseOutput{}, err
	}

	slot, err := engine.takeAgentSlot(ctx, in)
	if err != nil {
		return PhaseOutput{}, err
	}

	defer engine.slots.leaveUnstarted(slot)

	return engine.runAgent(ctx, claim, slot, in, nil)
}

// The slot of a running agent holds its process number.
func TestRunAgent_TheSlotOfARunningAgentHoldsItsProcess(t *testing.T) {
	t.Parallel()

	agents := blockingAgents{pid: make(chan int, 1), proceed: make(chan struct{})}
	engine := newProcEngine(t, agents)
	done := make(chan error, 1)

	go func() {
		_, err := runAgentOf(t.Context(), engine, PhaseInput{Run: procRun, Item: testItem})
		done <- err
	}()

	pid := receive(t, agents.pid)
	assert.Equal(t, []int{pid}, slotProcesses(engine))
	close(agents.proceed)
	require.NoError(t, receive(t, done))
}

func TestRunAgent_AGroupDiesWhenThePhaseIsCancelled(t *testing.T) {
	t.Parallel()

	agents := blockingAgents{pid: make(chan int, 1), proceed: make(chan struct{})}
	engine := newProcEngine(t, agents)
	ctx, cancel := context.WithCancel(t.Context())

	done := make(chan error, 1)

	go func() {
		_, err := runAgentOf(ctx, engine, PhaseInput{Run: procRun, Item: testItem})
		done <- err
	}()

	pid := receive(t, agents.pid)
	cancel()
	requireDies(t, pid)
	close(agents.proceed)
	require.NoError(t, receive(t, done))
}

func TestRunAgent_AGroupDiesWhenThePhaseTimesOut(t *testing.T) {
	t.Parallel()

	agents := blockingAgents{pid: make(chan int, 1), proceed: make(chan struct{})}
	engine := newProcEngine(t, agents)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)

	defer cancel()

	done := make(chan error, 1)

	go func() {
		_, err := runAgentOf(ctx, engine, PhaseInput{Run: procRun, Item: testItem})
		done <- err
	}()

	requireDies(t, receive(t, agents.pid))
	close(agents.proceed)
	require.NoError(t, receive(t, done))
}

func TestRunAgent_APhaseThatEndsEmptiesTheFileAndTheEndOfItsContextKillsTheGroup(t *testing.T) {
	t.Parallel()

	agents := blockingAgents{pid: make(chan int, 1), proceed: make(chan struct{})}
	close(agents.proceed)

	engine := newProcEngine(t, agents)

	_, err := runAgentOf(t.Context(), engine, PhaseInput{Run: procRun, Item: testItem})

	require.NoError(t, err)

	requireDies(t, receive(t, agents.pid))

	data, err := os.ReadFile(engine.procs.path)
	require.NoError(t, err)
	assert.Empty(t, data)
}

func TestRunAgent_LogsAnAgentThatCannotBeRecorded(t *testing.T) {
	t.Parallel()

	engine := newProcEngine(t, agentFunc(func(_ context.Context, request AgentRequest) (agent.Result, error) {
		request.Started(1<<22, request.Scope)

		return agent.Result{Outcome: agent.OutcomeExited}, nil
	}))

	_, err := runAgentOf(t.Context(), engine, PhaseInput{Run: procRun, Item: testItem})

	require.NoError(t, err)
}

func TestEndGroups_LogsAFileThatCannotBeWritten(t *testing.T) {
	t.Parallel()

	engine := newProcEngine(t, nil)
	engine.procs.path = filepath.Join(t.TempDir(), "missing", pgidFileName)

	var logged bytes.Buffer

	engine.logger = newLogger(&logged, runRedactor(nil))

	engine.endGroups(&attempt{id: "x"})

	assert.Contains(t, logged.String(), "cannot update the agent process file")
}

type agentFunc func(context.Context, AgentRequest) (agent.Result, error)

func (f agentFunc) Run(ctx context.Context, request AgentRequest) (agent.Result, error) {
	return f(ctx, request)
}

func TestRunAgent_ALostClaimKillsTheGroupWhileTheRunStaysOpen(t *testing.T) {
	t.Parallel()

	agents := blockingAgents{pid: make(chan int, 1), proceed: make(chan struct{})}
	engine := newProcEngine(t, agents)

	done := make(chan error, 1)

	go func() {
		_, err := runAgentOf(t.Context(), engine, PhaseInput{Run: procRun, Item: testItem})
		done <- err
	}()

	pid := receive(t, agents.pid)

	// The run is not dropped and the phase does not end: only the loss ends the context of the claim.
	engine.holds.fail(claimAttempt(engine, procRun), "the claim is lost")
	requireDies(t, pid)

	close(agents.proceed)
	require.NoError(t, receive(t, done))
}

func TestHolds_AddEndsTheContextOfTheRowItReplaces(t *testing.T) {
	t.Parallel()

	var h holds

	earlier, later := &attempt{id: "run"}, &attempt{id: "run"}

	first := h.add(earlier, claimHold{})

	h.add(later, claimHold{})

	require.Error(t, first.Err(), "the first context is done")
	require.NoError(t, h.rows[later].ctx.Err(), "the new row keeps a live context")
}

// runsOf returns the run of each row.
func runsOf(rows []groupRow) []string {
	runs := make([]string, 0, len(rows))

	for _, row := range rows {
		runs = append(runs, row.attempt.id)
	}

	return runs
}

// withoutStart returns the rows with the start time of each leader cleared, so a test compares the group and the run.
func withoutStart(rows []groupRow) []groupRow {
	out := make([]groupRow, 0, len(rows))

	for _, row := range rows {
		row.started = ""
		out = append(out, row)
	}

	return out
}

func TestGroups_ReleaseForgetsEveryGroupOfTheRunAndKillsNone(t *testing.T) {
	t.Parallel()

	g := newGroups(t)
	first, second := startSleeper(t), startSleeper(t)
	longer, other := startSleeper(t), startSleeper(t)

	r1, r10, r13 := &attempt{id: "item-12-r1"}, &attempt{id: "item-12-r10"}, &attempt{id: "item-13-r1"}

	for a, pid := range map[*attempt]int{r1: first, r10: longer, r13: other} {
		require.NoError(t, g.add(t.Context(), a, pid, ""))
	}

	require.NoError(t, g.add(t.Context(), r1, second, ""))

	require.NoError(t, g.release(r1))

	requireStayAlive(t, "a release kills no group", first, second, longer, other)
	assert.ElementsMatch(t, []groupRow{{pgid: longer, attempt: r10}, {pgid: other, attempt: r13}}, withoutStart(g.rows), "run r10 is not run r1")
}

func TestGroups_ReleaseOfAnEarlierAttemptKeepsTheGroupsOfTheResumedOne(t *testing.T) {
	t.Parallel()

	g := newGroups(t)
	earlier, resumed := &attempt{id: "item-12-r1"}, &attempt{id: "item-12-r1"}
	mine, theirs := startSleeper(t), startSleeper(t)

	require.NoError(t, g.add(t.Context(), earlier, mine, ""))
	require.NoError(t, g.add(t.Context(), resumed, theirs, ""))

	require.NoError(t, g.release(earlier))

	require.Len(t, g.rows, 1, "the release of the earlier attempt forgot the groups of the resumed attempt of the same run id")
	assert.Same(t, resumed, g.rows[0].attempt)
	assert.Equal(t, theirs, g.rows[0].pgid)
}

func TestRunAgent_TheRowOfTheAgentHoldsTheScopeNameOfItsRequest(t *testing.T) {
	t.Parallel()

	var scope, row string

	engine := newProcEngine(t, nil)
	engine.deps.Scoped = func() bool { return true }
	pid := startSleeper(t)
	engine.deps.Agents = agentFunc(func(_ context.Context, request AgentRequest) (agent.Result, error) {
		request.Started(pid, request.Scope)

		data, err := os.ReadFile(engine.procs.path)
		require.NoError(t, err)

		scope, row = request.Scope, string(data)

		return agent.Result{Outcome: agent.OutcomeExited}, nil
	})

	_, err := runAgentOf(t.Context(), engine, PhaseInput{Run: procRun, Item: testItem})

	require.NoError(t, err)
	require.True(t, strings.HasPrefix(scope, "beehest-"), "the request names a scope: %q", scope)
	assert.Contains(t, row, rowSeparator+scope+rowSeparator+testItem+rowSeparator, "the third field of the row is the scope of the request")
}

func TestRunAgent_EachRequestGetsAScopeNameOfItsOwn(t *testing.T) {
	t.Parallel()

	engine := newProcEngine(t, nil)
	engine.deps.Scoped = func() bool { return true }

	first := engine.agentRequest(t.Context(), &attempt{}, PhaseInput{}, "", nil)
	second := engine.agentRequest(t.Context(), &attempt{}, PhaseInput{}, "", nil)

	assert.NotEmpty(t, first.Scope)
	assert.NotEqual(t, first.Scope, second.Scope)
}

func TestReapLeft_AScopeThatCannotStopIsLoggedAndTheStartGoesOn(t *testing.T) {
	t.Parallel()

	engine := idleEngine(t, newHarness(t))
	stops := &stopping{err: errors.New("Access denied")}
	engine.procs.stop = stops.stop
	pid := startSleeper(t)
	started, err := proc.StartTime(t.Context(), pid)
	require.NoError(t, err)
	writeUnitRow(t, engine.procs, pid, started, "beehest-denied")

	var logged bytes.Buffer

	engine.logger = newLogger(&logged, runRedactor(nil))

	require.NoError(t, engine.reapLeft())

	assert.Contains(t, logged.String(), "cannot stop the systemd scope of an agent that a crashed worker left")
	assert.Contains(t, logged.String(), "Access denied")
	assert.Contains(t, logged.String(), "stopped agent processes that a crashed worker left", "the group of the row still died")
	requireDies(t, pid)
}

func TestReapLeft_AGroupThatStaysIsNamedInTheLogOnce(t *testing.T) {
	t.Parallel()

	engine := idleEngine(t, newHarness(t))
	pgid, started, _ := startOrphan(t)
	writeRow(t, engine.procs, pgid, started)

	var logged bytes.Buffer

	engine.logger = newLogger(&logged, runRedactor(nil))

	require.NoError(t, engine.reapLeft())
	require.NoError(t, engine.reapLeft(), "the next start")

	assert.Equal(t, 1, strings.Count(logged.String(), "left process groups of a crashed worker alone"), logged.String())
	assert.Contains(t, logged.String(), strconv.Itoa(pgid))
}

func TestNewEngine_AnAgentRequestHasAScopeOnlyWhenScopesStart(t *testing.T) {
	t.Parallel()

	engine := idleEngine(t, newHarness(t))

	for name, tc := range map[string]struct {
		scoped func() bool
		want   bool
	}{
		"a scope starts":  {func() bool { return true }, true},
		"no scope starts": {func() bool { return false }, false},
		"none is given":   {nil, false},
	} {
		engine.deps.Scoped = tc.scoped

		for _, in := range []PhaseInput{{Call: "implement"}, {Call: "review", NoEdits: true}, {Call: "fix", Resume: "s1"}} {
			request := engine.agentRequest(t.Context(), &attempt{}, in, "", nil)

			assert.Equal(t, tc.want, strings.HasPrefix(request.Scope, "beehest-"), "%s, %s: %q", name, in.Call, request.Scope)
			assert.Equal(t, tc.want, request.Scope != "", "%s, %s: %q", name, in.Call, request.Scope)
		}
	}
}

func TestRunAgent_WhenNoScopeStartsTheRequestHasNoScopeAndACrashRowCallsNoStop(t *testing.T) {
	t.Parallel()

	var scope string

	var row []byte

	engine := newProcEngine(t, nil)
	engine.deps.Scoped = func() bool { return false }
	pid := startSleeper(t)
	engine.deps.Agents = agentFunc(func(_ context.Context, request AgentRequest) (agent.Result, error) {
		request.Started(pid, request.Scope)

		data, err := os.ReadFile(engine.procs.path)
		require.NoError(t, err)

		scope, row = request.Scope, data

		return agent.Result{Outcome: agent.OutcomeExited}, nil
	})

	_, err := runAgentOf(t.Context(), engine, PhaseInput{Run: procRun, Item: testItem})
	require.NoError(t, err)
	require.Empty(t, scope, "the request names no scope")
	require.NotEmpty(t, row, "the row of the agent was written")

	stops := &stopping{}
	engine.procs.stop = stops.stop

	require.NoError(t, os.WriteFile(engine.procs.path, row, pgidFileMode))

	done, err := engine.procs.reap(t.Context())

	require.NoError(t, err)
	assert.Empty(t, stops.units, "a row of a run with no scope calls no stop")
	require.NoError(t, done.failed)
	assert.Equal(t, 1, done.killed, "the group of the row still dies")
	requireDies(t, pid)
}

func TestGroups_DropForgetsOnlyTheRowOfThatProcessAndAttempt(t *testing.T) {
	t.Parallel()

	g := newGroups(t)
	a, other := &attempt{id: "12/implement/0"}, &attempt{id: "13/implement/0"}
	lost, listening := startSleeper(t), startSleeper(t)

	require.NoError(t, g.add(t.Context(), a, lost, ""))
	require.NoError(t, g.add(t.Context(), a, listening, ""))
	require.NoError(t, g.drop(other, lost))
	require.Len(t, g.rows, 2, "a row of another attempt stays")

	require.NoError(t, g.drop(a, lost))

	require.Len(t, g.rows, 1)
	assert.Equal(t, listening, g.rows[0].pgid)

	data, err := os.ReadFile(g.path)
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(data), "\n"), "the file holds one record")
	assert.True(t, alive(lost), "drop kills nothing")
}

func TestRunAgent_AServerThatIsReplacedLeavesNoRecordForTheNextStart(t *testing.T) {
	t.Parallel()

	lost, listening := startSleeper(t), startSleeper(t)

	var (
		engine                    *Engine
		betweenTries, afterSecond string
	)

	read := func() string {
		data, err := os.ReadFile(engine.procs.path)
		require.NoError(t, err)

		return string(data)
	}

	engine = newProcEngine(t, agentFunc(func(_ context.Context, request AgentRequest) (agent.Result, error) {
		request.Started(lost, "")
		require.NoError(t, proc.KillGroupID(lost))
		requireDies(t, lost)
		request.Replaced(lost)

		betweenTries = read()

		request.Started(listening, "")
		afterSecond = read()

		return agent.Result{Outcome: agent.OutcomeExited}, nil
	}))

	_, err := runAgentOf(t.Context(), engine, PhaseInput{Run: procRun, Item: testItem})

	require.NoError(t, err)
	assert.Empty(t, betweenTries, "a hard stop between the two tries leaves no record, so a restart reaps nothing")
	assert.Equal(t, 1, strings.Count(afterSecond, "\n"), "the second try has the only record")
	assert.True(t, strings.HasPrefix(afterSecond, strconv.Itoa(listening)+rowSeparator), afterSecond)
}

func TestDropGroup_LogsAFileThatCannotBeWritten(t *testing.T) {
	t.Parallel()

	engine := newProcEngine(t, nil)
	engine.procs.path = filepath.Join(t.TempDir(), "missing", pgidFileName)

	var logged bytes.Buffer

	engine.logger = newLogger(&logged, runRedactor(nil))

	engine.dropGroup(t.Context(), &attempt{id: "x"}, PhaseInput{Item: testItem})(1)

	assert.Contains(t, logged.String(), "cannot remove the agent process")
}
