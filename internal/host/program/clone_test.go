package program

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

func TestSubmit_ACommandWithNoCommitSendsTheSameJobAsWithNoClone(t *testing.T) {
	t.Parallel()

	request := Request{Project: "p", Item: "1", Host: "h", Run: []string{"echo", "it's"}, SlotClass: "mutation", SlotCount: 2}
	never := func(context.Context, host.Host, string, string, string, string) (string, string, error) {
		return "", "", errFake
	}

	hosted := &fakeHost{state: model.JobSucceeded}
	_, err := Programs{Hosts: hostOf(hosted), Clone: never}.Submit(host.WithJobKey(t.Context(), "run-1:6"), request)

	require.NoError(t, err, "no clone is asked for")
	assert.Equal(t, model.JobSpec{Name: "beehest-1", Command: `echo 'it'\''s'`, Key: "run-1:6", Slot: model.Slot{Class: "mutation", Count: 2}}, hosted.spec)
}

func TestSubmit_ACommandAtACommitRunsInTheCloneOfItsProject(t *testing.T) {
	t.Parallel()

	hosted := &fakeHost{state: model.JobSucceeded}
	wiring := Wiring{Clone: func(_ context.Context, h host.Host, project model.Project, at, line string) (string, string, error) {
		assert.Same(t, hosted, h)

		return "/work/" + project.Name + "-" + project.BuildHost + "-" + at, "clone && " + line, nil
	}}
	cfg := config.Config{Projects: map[string]config.Project{"h": clusterProject("")}}
	runs := Programs{Hosts: hostOf(hosted), Clone: New(cfg, wiring).Clone}

	_, err := runs.Submit(t.Context(), Request{Project: "h", BuildHost: "gpu-b", Item: "1", Host: "build", Run: []string{"sh", "m.sh"}, At: "a1b2c3"})

	require.NoError(t, err)
	assert.Equal(t, "/work/h-gpu-b-a1b2c3", hosted.spec.Folder, "the clone is on the cluster that the run chose")
	assert.Equal(t, "clone && sh m.sh", hosted.spec.Command)

	_, err = runs.Submit(t.Context(), Request{Project: "h", BuildHost: "rogue", Item: "1", Host: "build", Run: []string{"sh"}, At: "a1b2c3"})
	require.ErrorIs(t, err, model.ErrUndeclaredHost)
}

func TestSubmit_ACommandAtACommitStartsNoJobWhenThereIsNoClone(t *testing.T) {
	t.Parallel()

	request := Request{Project: "p", Item: "1", Host: "h", Run: []string{"sh", "m.sh"}, At: "a1b2c3"}
	hosted := &fakeHost{}

	assert.Nil(t, New(emptyConfig(), Wiring{}).Clone)

	_, err := Programs{Hosts: hostOf(hosted)}.Run(t.Context(), request)
	require.ErrorIs(t, err, errNoCheckout)

	failing := func(context.Context, host.Host, string, string, string, string) (string, string, error) {
		return "", "", errFake
	}
	_, err = Programs{Hosts: hostOf(hosted), Clone: failing}.Submit(t.Context(), request)
	require.ErrorIs(t, err, errFake)
	require.ErrorContains(t, err, "give the command of item 1 the code of commit a1b2c3")

	assert.Empty(t, hosted.spec.Command, "no job starts")
}

func TestAwait_TheErrorOfTheJobComesBeforeASecondRefusal(t *testing.T) {
	t.Parallel()

	var lines []string
	for n := range 30 {
		lines = append(lines, fmt.Sprintf("line %d;", n))
	}

	long := strings.Join(lines, "\n") + "\n"

	tests := map[string]struct {
		hosted *fakeHost
		want   string
	}{
		"a failed job":              {&fakeHost{state: model.JobFailed, log: "sh: 0: cannot open scripts/m.sh\n"}, "the command ended as failed. The end of its log:\nsh: 0: cannot open scripts/m.sh\nwait for the command of item 1 on the host: wait for job job-1: fake failure"},
		"a long log":                {&fakeHost{state: model.JobFailed, log: long}, "the command ended as failed. The end of its log:\n" + strings.Join(lines[10:], "\n") + "\nwait for the command of item 1 on the host: wait for job job-1: fake failure"},
		"a log that cannot be read": {&fakeHost{state: model.JobFailed}, "the command ended as failed, and its log could not be read: fake failure\nwait for the command of item 1 on the host: wait for job job-1: fake failure"},
		"a job that has not ended":  {&fakeHost{state: model.JobLost, log: "x\n"}, "wait for the command of item 1 on the host: wait for job job-1: fake failure"},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			test.hosted.waitErr = errFake

			_, err := Programs{Hosts: hostOf(test.hosted)}.Await(t.Context(), Request{Item: "1", Host: "h"}, "job-1")

			require.ErrorIs(t, err, errFake)
			assert.EqualError(t, err, test.want)
		})
	}
}
