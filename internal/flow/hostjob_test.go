package flow

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// fakeHostJobs counts the submits and the waits of host jobs. onAwait runs at the start of each wait, and its error fails the wait.
type fakeHostJobs struct {
	mu            sync.Mutex
	submits       []string
	requests      []CommandRequest
	awaits        []model.JobID
	awaitRequests []CommandRequest
	onAwait       func(call int)
	out           CommandOutput
	submitErr     error
}

func (f *fakeHostJobs) Submit(_ context.Context, request CommandRequest) (model.JobID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.submits = append(f.submits, request.Run[0])
	f.requests = append(f.requests, request)

	return model.JobID("job-1"), f.submitErr
}

func (f *fakeHostJobs) Await(_ context.Context, request CommandRequest, job model.JobID) (CommandOutput, error) {
	f.mu.Lock()
	f.awaits = append(f.awaits, job)
	f.awaitRequests = append(f.awaitRequests, request)
	call := len(f.awaits)
	f.mu.Unlock()

	if f.onAwait != nil {
		f.onAwait(call)
	}

	return f.out, nil
}

const hostCommand = `command(name = "mutate", run = ["x"], host = "build", slots = "mutation")` + "\n"

func TestHostJob_TheRedactingWrapperOfTheEngineKeepsTheHostJobRunner(t *testing.T) {
	t.Parallel()

	jobs := &fakeHostJobs{}
	inner := &fakeCommands{jobs: jobs}
	wrapped := redactedCommands{inner: inner, redact: func(text string) string { return text }}

	assert.Same(t, jobs, wrapped.HostJobs(), "the wrapper that NewEngine puts around the commands passes the runner on")
	assert.Nil(t, redactedCommands{inner: &fakeCommands{}}.HostJobs(), "commands with no runner run a call with a host in one step")
}

func TestHostJob_ACommandWithAHostRecordsTheJobBeforeItWaits(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.slots = func(string, string, string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 1}, nil }
	jobs := &fakeHostJobs{}
	deps := h.deps()
	h.commands.jobs = jobs
	engine, err := NewEngine(t.Context(), h.opts, deps)
	require.NoError(t, err)
	require.NoError(t, engine.Launch())
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })

	_, err = engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow(hostCommand)), modeOff())

	require.NoError(t, err)
	assert.Equal(t, []string{"x"}, jobs.submits)
	assert.Equal(t, []model.JobID{"job-1"}, jobs.awaits)
	assert.Empty(t, h.commands.ran(), "the job runs through the host, not through the program runner")
}

func TestHostJob_ACrashDuringTheWaitWaitsForTheRecordedJobAndSubmitsNothingAgain(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.slots = func(string, string, string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 1}, nil }
	crash := newCrash(t, h)
	jobs := &fakeHostJobs{onAwait: func(call int) {
		if call == 1 {
			crash.after()
		}
	}}
	deps := h.deps()
	h.commands.jobs = jobs

	crashAndResume(t, h, deps, hostCommand)

	assert.Equal(t, []string{"x"}, jobs.submits, "the submit has its record, so the resume submits no second job")
	assert.Equal(t, []model.JobID{"job-1", "job-1"}, jobs.awaits, "both waits read the same job")
}

func TestHostJob_ACommandAtTheHeadOfAGateResumesAfterACrashWithTheSameCommit(t *testing.T) {
	t.Parallel()

	h := pullHarness(t)
	h.slots = func(string, string, string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 1}, nil }
	crash := newCrash(t, h)
	jobs := &fakeHostJobs{onAwait: func(call int) {
		if call == 1 {
			crash.after()
		}
	}}
	deps := h.deps()
	h.commands.jobs = jobs

	crashAndResume(t, h, deps, "g = gate()\ncommand(name = \"mutate\", run = [\"x\"], host = \"build\", slots = \"mutation\", at = g.head)\n")

	assert.Equal(t, []string{"x"}, jobs.submits, "the resume waits for the clone of the first run")
	require.Len(t, jobs.awaitRequests, 2)
	assert.Equal(t, []string{gatedHead, gatedHead}, []string{jobs.awaitRequests[0].At, jobs.awaitRequests[1].At}, "the recorded gate still allows its head")
}

func TestCommandRecord_ACallWithNoCommitWritesTheRecordOfAnOlderBuildAndReadsIt(t *testing.T) {
	t.Parallel()

	raw, err := json.Marshal(commandRecord("x", CommandOutput{Stdout: "out"}, commandPlan{}, 1))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), `"at"`)

	var read stepResult

	require.NoError(t, json.Unmarshal(raw, &read))
	assert.Empty(t, read.At)
}

func TestHostJob_ASubmitThatFailsFailsTheCommandAndNothingWaits(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.slots = func(string, string, string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 1}, nil }
	jobs := &fakeHostJobs{submitErr: errors.New("the host refused the job")}
	deps := h.deps()
	h.commands.jobs = jobs
	engine, err := NewEngine(t.Context(), h.opts, deps)
	require.NoError(t, err)
	require.NoError(t, engine.Launch())
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })

	_, err = engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow(hostCommand)), modeOff())

	require.ErrorContains(t, err, "the host refused the job")
	assert.Empty(t, jobs.awaits, "a job that was never submitted has nothing to wait for")
}

func TestHostJob_TheSubmitCarriesTheSlotCountOfTheGrant(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.slots = func(string, string, string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 3}, nil }
	jobs := &fakeHostJobs{}
	h.commands.jobs = jobs
	engine := launchedWith(t, h, func(*Deps) {})

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow(hostCommand)), modeOff())

	require.NoError(t, err)
	require.Len(t, jobs.requests, 1)
	assert.Equal(t, 3, jobs.requests[0].SlotCount, "the host starts the job with the count of slots that the queue granted")
}

func TestWholeHost_TheSubmitOfAHostJobTakesTheWholeHostOfTheGrant(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.slots = func(string, string, string) (SlotGrant, error) {
		return SlotGrant{Host: "box", Count: 1, WholeHost: true}, nil
	}
	jobs := &fakeHostJobs{}
	h.commands.jobs = jobs
	engine := launchedWith(t, h, func(*Deps) {})

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow(hostCommand)), modeOff())

	require.NoError(t, err)
	require.Len(t, jobs.requests, 1)
	assert.True(t, jobs.requests[0].WholeHost, "the job that the host starts has nothing beside it")
}

func TestHostJob_TheOutputOfAHostJobHoldsNoSecretOfTheRun(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	withRunSecrets(h)
	h.slots = func(string, string, string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 1}, nil }
	jobs := &fakeHostJobs{out: CommandOutput{Stdout: "out " + plantedAWS, Stderr: "err " + plantedForge}}
	h.commands.jobs = jobs
	engine := launchedWith(t, h, func(*Deps) {})

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow("job = "+hostCommand+"command(run = [\"log\", job.stdout, job.stderr], name = \"log\")\n")), modeOff())

	require.NoError(t, err)
	assert.Equal(t, "log out [redacted] err [redacted]", logged(h), "the wait of the host job removes the secrets of the run, as the wrapper does for a program on this machine")
}

func TestHostJob_ASubmitAfterTheLeaseLapsedWithNoTickSubmitsNothing(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	clk := &leaseClock{now: time.Unix(1_000_000, 0)}
	// The lease lapses when the queue grants the slot, which is before the submit. No tick runs, so the context of the run stays live and only the read of the claim sees the lapse.
	h.slots = func(string, string, string) (SlotGrant, error) {
		clk.advance(trustLimit)

		return SlotGrant{Host: "box", Count: 1}, nil
	}
	jobs := &fakeHostJobs{}
	h.commands.jobs = jobs
	engine := launchedWith(t, h, func(deps *Deps) { clk.install(&deps.Clock) })

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow(hostCommand)), modeOff())

	require.ErrorIs(t, err, errClaimLost)
	assert.Empty(t, jobs.submits, "the submit runs under the claim of the run, so a run that lost it starts no job")
}

// lapsingSubmitJobs lets the lease of the run lapse when the submit returns, so the claim is lost between the submit and the wait.
type lapsingSubmitJobs struct {
	*fakeHostJobs
	lapse func()
}

func (l lapsingSubmitJobs) Submit(ctx context.Context, request CommandRequest) (model.JobID, error) {
	job, err := l.fakeHostJobs.Submit(ctx, request)
	l.lapse()

	return job, err
}

func TestHostJob_AWaitAfterTheLeaseLapsedWithNoTickStillWaitsForTheJob(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	clk := &leaseClock{now: time.Unix(1_000_000, 0)}
	h.slots = func(string, string, string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 1}, nil }
	// The lease lapses when the submit returns, which is before the wait. No tick runs, so the context of the run stays live and only the read of the claim sees the lapse.
	jobs := &fakeHostJobs{}
	h.commands.jobs = lapsingSubmitJobs{fakeHostJobs: jobs, lapse: func() { clk.advance(trustLimit) }}
	engine := launchedWith(t, h, func(deps *Deps) { clk.install(&deps.Clock) })

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow(hostCommand)), modeOff())

	require.ErrorIs(t, err, errClaimLost)
	assert.Equal(t, []string{"x"}, jobs.submits, "the submit ran before the lease lapsed, so the job exists")
	assert.Equal(t, []model.JobID{"job-1"}, jobs.awaits, "the wait asks no claim: the job goes on, so the call still reads its end")
}

func TestSplitsHostJob_OnlyACallWithAHostAndACommandsRunnerSplits(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		jobs HostJobRunner
		host string
		key  string
		want bool
	}{
		{"a runner and a host", &fakeHostJobs{}, "build", "host:box", true},
		{"a runner and no host", &fakeHostJobs{}, "", "", false},
		{"no runner and a host", nil, "build", "host:box", false},
		{"a runner and this machine", &fakeHostJobs{}, "build", "host:local", false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.want, splitsHostJob(test.jobs, ExclusiveInput{HostKey: test.key, Request: CommandRequest{Host: test.host}}))
		})
	}
}

func TestHostJob_TheCommandsOfADryRunGiveNoRunner(t *testing.T) {
	t.Parallel()

	assert.Nil(t, dryCommands{}.HostJobs(), "a dry run runs no job, so no call of it splits into a submit and a wait")
}
