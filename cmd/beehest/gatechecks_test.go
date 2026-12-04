package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/model"
)

// loggedHost is a host whose job log holds the marker lines of a candidate job.
type loggedHost struct {
	fakeHost

	log string
}

func (l *loggedHost) Log(context.Context, model.JobID) (string, error) { return l.log, nil }

// candidateChecks runs a candidate gate whose host job succeeded with log, and returns the checks that the engine gets.
func candidateChecks(t *testing.T, log string) flow.GateChecks {
	t.Helper()

	hosted := &loggedHost{fakeHost: fakeHost{state: model.JobSucceeded}, log: log}
	projects := clusterProject()
	repo := projects["p"]
	repo.Source = "/repo"
	projects["p"] = repo

	gate := projectGate{
		tip:      fixedTip(anchorOld, nil),
		projects: projects,
		programs: program.Programs{
			Trees: treeAt("/tree"),
			Local: gateRunner(&gateCalls{}, model.CommandResult{Stdout: "abc123"}, model.CommandResult{}),
			Hosts: func(string, string) (host.Host, error) { return hosted, nil },
		},
		forge: forgeAt("https://example.test/repo.git"),
	}

	job, err := gate.Submit(t.Context(), "p", "1", "", "main", "", "", model.Slot{})
	require.NoError(t, err)

	got, err := gate.Run(t.Context(), "p", "1", "", job)

	require.NoError(t, err)
	require.NotNil(t, got.Checks)

	return *got.Checks
}

func TestProjectGate_ACandidateGateGivesTheSecretScanOfItsLogToTheEngine(t *testing.T) {
	t.Parallel()

	got := candidateChecks(t, "beehest-gate-step command rc=0\nbeehest-gate-step secret-scan rc=1\n")

	one := 1

	assert.Equal(t, flow.GateChecks{Secrets: &one}, got)
}

func TestProjectGate_ACandidateGateWhoseLogHasNoScanLineGivesNoScanCode(t *testing.T) {
	t.Parallel()

	got := candidateChecks(t, "beehest-gate-step command rc=0\n")

	assert.Equal(t, flow.GateChecks{}, got)
}
