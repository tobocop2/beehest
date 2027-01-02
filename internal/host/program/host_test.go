package program

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

func TestRun_AHostProgramRunsAsOneQuotedJob(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		hosted  *fakeHost
		want    Output
		wantErr error
	}{
		{"succeeded with an unreadable log", &fakeHost{state: model.JobSucceeded}, Output{Stderr: "beehest: the log of the host job could not be read: fake failure"}, nil},
		{"failed with an unreadable log", &fakeHost{state: model.JobFailed}, Output{Stderr: "beehest: the log of the host job could not be read: fake failure", RC: 1}, nil},
		{"failed with a log", &fakeHost{state: model.JobFailed, log: "a.go:3: a mutant lived\n"}, Output{Stdout: "a.go:3: a mutant lived\n", RC: 1}, nil},
		{"succeeded with a log", &fakeHost{state: model.JobSucceeded, log: "mutation-pr: end count=0 printed=0\n"}, Output{Stdout: "mutation-pr: end count=0 printed=0\n"}, nil},
		{"canceled", &fakeHost{state: model.JobCanceled}, Output{}, ErrHostJob},
		{"submit fails", &fakeHost{submitErr: errFake}, Output{}, errFake},
		{"wait fails", &fakeHost{waitErr: errFake}, Output{}, errFake},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			runs := Programs{Hosts: hostOf(test.hosted)}

			got, err := runs.Run(host.WithJobKey(t.Context(), "run-1:6"), Request{Project: "p", Item: "1", Host: "h", Run: []string{"echo", "it's"}, SlotClass: "mutation", SlotCount: 2, Place: 3})
			if test.wantErr != nil {
				require.ErrorIs(t, err, test.wantErr)
			} else {
				require.NoError(t, err)
			}

			assert.Equal(t, test.want, got)
			assert.Equal(t, `echo 'it'\''s'`, test.hosted.spec.Command)
			assert.Equal(t, "beehest-1", test.hosted.spec.Name)
			assert.Equal(t, "run-1:6", test.hosted.spec.Key, "the key of the step reaches the job")
			assert.Equal(t, model.Slot{Class: "mutation", Count: 2}, test.hosted.spec.Slot)

			if test.hosted.submitErr == nil {
				assert.Equal(t, uint(3), test.hosted.waitPlace, "the place of the request reaches the wait for the job")
			} else {
				assert.Zero(t, test.hosted.waitPlace, "a submit that fails starts no wait")
			}
		})
	}
}

func TestRun_OnlyACancelStopsTheHostJobOfAProgram(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		cause    error
		stopErr  error
		canceled []model.JobID
	}{
		"a cancel":                       {host.ErrCanceled, nil, []model.JobID{"job-1"}},
		"a cancel that the host refuses": {host.ErrCanceled, host.ErrJobState, []model.JobID{"job-1"}},
		"a stop of the engine":           {context.Canceled, nil, nil},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx, end := context.WithCancelCause(t.Context())
			end(test.cause)

			hosted := &fakeHost{waitErr: errFake, cancelErr: test.stopErr}
			_, err := Programs{Hosts: hostOf(hosted)}.Run(ctx, Request{Item: "1", Host: "h", Run: []string{"x"}})

			require.ErrorIs(t, err, errFake)
			assert.Equal(t, test.canceled, hosted.canceled)

			if test.stopErr != nil {
				require.ErrorIs(t, err, test.stopErr)
				assert.ErrorContains(t, err, "stop job job-1 of item 1 on the host")
			}
		})
	}
}

func TestRun_AHostThatCannotBeBuiltIsAnError(t *testing.T) {
	t.Parallel()

	runs := Programs{Hosts: noHost}

	_, err := runs.Run(t.Context(), Request{Host: "h", Run: []string{"x"}})
	require.ErrorIs(t, err, errFake)
}

func TestHostJobs_IsNilWithNoHostsAndRunsTheTwoCallsOfAHostJobOtherwise(t *testing.T) {
	t.Parallel()

	assert.Nil(t, Programs{}.HostJobs(), "a build with no hosts runs a call with a host in one call of Run")

	hosted := &fakeHost{state: model.JobFailed, log: "a.go:3: a mutant lived\n"}
	jobs := Programs{Hosts: hostOf(hosted)}.HostJobs()
	require.NotNil(t, jobs)

	request := Request{Project: "p", Item: "1", Host: "h", Run: []string{"echo", "it's"}}

	id, err := jobs.Submit(t.Context(), request)
	require.NoError(t, err)
	assert.Equal(t, model.JobID("job-1"), id)
	assert.Equal(t, `echo 'it'\''s'`, hosted.spec.Command)

	got, err := jobs.Await(t.Context(), request, id)
	require.NoError(t, err)
	assert.Equal(t, Output{Stdout: "a.go:3: a mutant lived\n", RC: 1}, got)

	request.Gate = true
	got, err = jobs.Await(t.Context(), request, id)
	require.NoError(t, err)
	assert.Equal(t, "a.go:3: a mutant lived\n", got.Printed, "the log of the job of a gate is what its program printed")
}

func TestHostJobs_TheTwoCallsReturnTheErrorOfTheirHost(t *testing.T) {
	t.Parallel()

	request := Request{Item: "1", Host: "h", Run: []string{"x"}}
	noHosts := Programs{Hosts: noHost}

	_, err := noHosts.Submit(t.Context(), request)
	require.ErrorIs(t, err, errFake)

	_, err = noHosts.Await(t.Context(), request, "job-1")
	require.ErrorIs(t, err, errFake)

	runs := Programs{Hosts: hostOf(&fakeHost{submitErr: errFake, waitErr: errFake})}

	_, err = runs.Submit(t.Context(), request)
	require.ErrorIs(t, err, errFake)
	require.ErrorContains(t, err, "submit the command of item 1 to the host")

	_, err = runs.Await(t.Context(), request, "job-1")
	require.ErrorIs(t, err, errFake)
	require.ErrorContains(t, err, "wait for the command of item 1 on the host")
}

func TestHostOutput_ADiedOrStaleJobSaysWhatAPersonCanDo(t *testing.T) {
	t.Parallel()

	tests := []struct {
		state model.JobState
		want  string
	}{
		{model.JobDied, "scheduler holds no record"},
		{model.JobStale, "host.stale_minutes"},
		{model.JobTimedOut, "host.max_run"},
		{model.JobDiskFull, "host.disk_floor_gb"},
		{model.JobCanceled, "the state is canceled"},
	}

	for _, test := range tests {
		t.Run(string(test.state), func(t *testing.T) {
			t.Parallel()

			_, err := hostOutput(test.state)
			require.ErrorIs(t, err, ErrHostJob)
			assert.Contains(t, err.Error(), test.want)
		})
	}
}

func TestHostOutput_ASucceededJobHasExitCodeZeroAndAFailedJobHasExitCodeOne(t *testing.T) {
	t.Parallel()

	got, err := hostOutput(model.JobSucceeded)
	require.NoError(t, err)
	assert.Equal(t, Output{}, got)

	got, err = hostOutput(model.JobFailed)
	require.NoError(t, err)
	assert.Equal(t, Output{RC: 1}, got)
}

func TestShellLine_QuotesEachWordAndJoinsThemWithSpaces(t *testing.T) {
	t.Parallel()

	assert.Equal(t, `echo 'a b' 'it'\''s' x`, shellLine([]string{"echo", "a b", "it's", "x"}))
	assert.Empty(t, shellLine(nil))
}
