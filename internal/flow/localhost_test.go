package flow

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// buildsHere returns the facts of a project that builds on this machine, with the host block, or with none when it is nil.
func buildsHere(block *model.HostConfig) func(string) model.Project {
	return func(project string) model.Project {
		return model.Project{Name: project, BuildHost: config.LocalHost, Host: block}
	}
}

// grantHere gives every slot class the count on this machine.
func grantHere(count int) func(string, string, string) (SlotGrant, error) {
	return func(string, string, string) (SlotGrant, error) {
		return SlotGrant{Host: config.LocalHost, Count: count}, nil
	}
}

func TestReviewFix_AProjectThatBuildsOnThisMachineReachesItsMutationStep(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, approveAfter(0))
	rig.h.slots = grantHere(1)
	rig.h.commands.jobs = &fakeHostJobs{submitErr: assert.AnError}
	replyInOrder(rig, CommandOutput{Stdout: wholeCleanLog})

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.True(t, childOf(t, result).Approved)
	assert.Len(t, mutationRuns(rig), 1, "the mutation step runs as one program here, and no host gets a job")
}

func TestHostJob_TwoItemsWithOneSlotOnThisMachineNeverOverlap(t *testing.T) {
	t.Parallel()

	jobs := newSlotJobs("a", "b")
	h := newHarness(t)
	h.slots = grantHere(1)
	h.commands.before = jobs.hold
	engine := h.engine(t)

	first := runSlotItem(t, engine, "1", slotFlow("a", "mutation"))
	require.Equal(t, "a", receive(t, jobs.started))

	second := runSlotItem(t, engine, "2", slotFlow("b", "mutation"))

	waitOn(t, waiting[struct{}]{what: "the second job to wait", read: func() (struct{}, bool, error) {
		return struct{}{}, enqueuedJobs(t, engine) == 1, nil
	}})

	jobs.let("a")
	require.NoError(t, receive(t, first))
	require.Equal(t, "b", receive(t, jobs.started))
	jobs.let("b")
	require.NoError(t, receive(t, second))

	assert.Equal(t, []string{"start a", "end a", "start b", "end b"}, jobs.order())
}

func TestGateHost_AGateOnThisMachineTakesASlotOnlyWithAHostBlock(t *testing.T) {
	t.Parallel()

	project := ExclusiveInput{Kind: kindGate, Project: "p"}
	program := ExclusiveInput{Kind: kindGate, Project: "p", Request: CommandRequest{Run: []string{"true"}}}

	bare := &Engine{deps: Deps{Facts: buildsHere(nil)}}
	assert.Empty(t, bare.gateHost(project))

	blocked := &Engine{deps: Deps{Facts: buildsHere(&model.HostConfig{Local: true}), Slots: grantHere(2)}}
	assert.Equal(t, config.LocalHost, blocked.gateHost(project))
	assert.Empty(t, blocked.gateHost(program), "a program gate with no host takes no slot")

	placed, err := blocked.placeOnHost(project)
	require.NoError(t, err)
	assert.Equal(t, localKey, placed.HostKey)
	assert.Equal(t, 2, placed.SlotCount)
}

func TestGate_AProjectGateOnThisMachineWithAHostBlockAsksNoHostToStart(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.facts = buildsHere(&model.HostConfig{Local: true})
	h.slots = grantHere(1)

	_, err := walkBody(t, h, "gate(name = \"check\")\n")

	require.NoError(t, err)

	started, err := (&Engine{deps: Deps{Hosts: dryHosts{}}}).hostToStart(nil, ExclusiveInput{HostKey: localKey})
	require.NoError(t, err)
	assert.Empty(t, started)
}

func TestGateRefusal_AProgramGateWhoseHostIsThisMachineIsRefused(t *testing.T) {
	t.Parallel()

	for name, block := range map[string]*model.HostConfig{"no host block": nil, "a host block": {Local: true}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.facts = buildsHere(block)
			h.slots = grantHere(1)
			h.refuseGate = func(string, bool) error { return errNoGateHere }

			_, err := walkBody(t, h, "gate(run = [\"true\"], host = \"build\", name = \"links\")\n")

			require.ErrorContains(t, err, errNoGateHere.Error())
			assert.Empty(t, h.commands.ran())
		})
	}
}

// jobScope is the scope of the process that noteSleeper starts.
const jobScope = "beehest-test-job"

// recordedJobs returns the process id and the scope of each row of the process file of the engine.
// It runs inside a step too, where a FailNow ends the goroutine of the engine and the run never ends, so it reports an error and returns.
func recordedJobs(t *testing.T, path string) []string {
	t.Helper()

	data, err := os.ReadFile(path) //nolint:gosec // the process file of the test engine
	if err != nil {
		t.Error(err)

		return nil
	}

	var jobs []string

	for line := range strings.Lines(string(data)) {
		fields := strings.Split(strings.TrimSuffix(line, "\n"), rowSeparator)
		jobs = append(jobs, fields[0]+" "+fields[len(fields)-1])
	}

	return jobs
}

// noteSleeper starts a process as a runner of a job in a scope does, and gives its start to the function in ctx. It returns the row that recordedJobs reads for it.
func noteSleeper(ctx context.Context, t *testing.T) string {
	t.Helper()

	cmd := proc.GroupCommand(context.WithoutCancel(ctx), "sleep", []string{"60"}, t.TempDir())

	if err := cmd.Start(); err != nil {
		t.Error(err) // not require, see recordedJobs

		return ""
	}

	t.Cleanup(func() {
		_ = proc.KillGroup(cmd) //nolint:errcheck // the sleeper is gone when the test killed it
		_ = cmd.Wait()          //nolint:errcheck // the exit status of the killed sleeper is not read
	})

	proc.NoteStarted(ctx, cmd, jobScope)

	return strconv.Itoa(cmd.Process.Pid) + " " + jobScope
}

func TestCommand_TheProcessOfACommandIsInTheProcessFileWhileItRuns(t *testing.T) {
	t.Parallel()

	for name, body := range map[string]string{
		"a slot job":           hostCommand,
		"a command with tries": `command(name = "mutate", run = ["x"], host = "build", retries = 1, backoff = "1s")` + "\n",
		"a program gate":       `gate(name = "links", run = ["x"], host = "build")` + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.facts = buildsHere(nil)
			h.slots = grantHere(1)

			var started string

			engine := h.engine(t)
			h.commands.before = func(ctx context.Context, _ CommandRequest) error {
				started = noteSleeper(ctx, t)
				assert.Equal(t, []string{started}, recordedJobs(t, engine.procs.path), "a crash now leaves the row for the next engine")

				return nil
			}

			_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow(body)), modeOff())

			require.NoError(t, err)
			assert.NotEmpty(t, started)
			assert.Empty(t, recordedJobs(t, engine.procs.path), "a command that ended leaves no row")
		})
	}
}

// startingGate is a gate that starts a process, as the gate of a project that builds here does.
type startingGate struct {
	supersedeGate
	run func(ctx context.Context)
}

func (g startingGate) Run(ctx context.Context, _, _, _ string, _ GateJob) (GateResult, error) {
	g.run(ctx)

	return GateResult{Passed: true, Head: gatedHead, Steps: commandStep(true)}, nil
}

func TestGate_TheProcessOfAProjectGateIsInTheProcessFileWhileItRuns(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.facts = buildsHere(nil)

	var started string

	engine := h.engine(t)
	h.gate.via = startingGate{supersedeGate: newSupersedeGate(""), run: func(ctx context.Context) {
		started = noteSleeper(ctx, t)
		assert.Equal(t, []string{started}, recordedJobs(t, engine.procs.path), "a crash now leaves the row for the next engine")
	}}

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow("gate(name = \"check\")\n")), modeOff())

	require.NoError(t, err)
	assert.NotEmpty(t, started)
	assert.Empty(t, recordedJobs(t, engine.procs.path), "a gate that ended leaves no row")
}

// A shutdown ends the context of a project gate, and the job of that gate then stops itself. The shutdown must not kill its group before that stop ends.
func TestGate_AShutdownLeavesTheJobOfAProjectGateToItsOwnStop(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.facts = buildsHere(nil)
	dir := t.TempDir()
	written := filepath.Join(dir, "written")
	line := `trap 'sleep 0.5; echo closing >> written; exit 0' TERM; echo ready >> written; while :; do sleep 0.1; done`

	engine := h.engine(t)
	h.gate.via = startingGate{supersedeGate: newSupersedeGate(""), run: func(ctx context.Context) {
		cmd := proc.GroupCommand(proc.WithTerminate(ctx, 30*time.Second), "sh", []string{"-c", line}, dir)
		if err := cmd.Start(); err != nil {
			t.Error(err) // not require, see recordedJobs

			return
		}

		proc.NoteStarted(ctx, cmd, "")
		assert.Error(t, cmd.Wait(), "the stop ended the job")
	}}

	file := writeFlow(t, bodyFlow("gate(name = \"check\")\n"))
	ended := make(chan struct{})

	go func() {
		defer close(ended)

		if _, err := engine.RunFile(testItem, testProject, file, modeOff()); err != nil {
			t.Log(err) // the shutdown ends the run before its result
		}
	}()

	read := func() string {
		raw, err := os.ReadFile(written) //nolint:gosec // the file that the job of this test writes
		if err != nil {
			return ""
		}

		return string(raw)
	}
	// The engine records the group after the start of the job, so the row can be later than the first line of the job.
	recorded := func() bool {
		rows, err := os.ReadFile(engine.procs.path)

		return err == nil && len(rows) > 0
	}
	soon(t, func() bool { return read() == "ready\n" && recorded() }, "the job of the gate did not start")

	require.NoError(t, engine.Shutdown(t.Context()))
	<-ended

	soon(t, func() bool { return read() == "ready\nclosing\n" }, "the job did not end its own stop")
}

func TestTrackJobs_LogsAProcessThatCannotBeRecorded(t *testing.T) {
	t.Parallel()

	engine := newProcEngine(t, nil)

	var logged bytes.Buffer

	engine.logger = newLogger(&logged, runRedactor(nil))

	tracked, forget := engine.trackJobs(t.Context())
	defer forget()

	cmd := proc.GroupCommand(t.Context(), "true", nil, t.TempDir())
	require.NoError(t, cmd.Run())
	proc.NoteStarted(tracked, cmd, "")

	assert.Contains(t, logged.String(), "cannot record the process of a command")
}
