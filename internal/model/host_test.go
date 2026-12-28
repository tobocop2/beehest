package model_test

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestHostConfig_RunLimitSecondsRoundsAPartOfASecondUp(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		limit time.Duration
		want  int64
	}{
		"one second":                {limit: time.Second, want: 1},
		"exact seconds are kept":    {limit: 2 * time.Second, want: 2},
		"a day":                     {limit: 24 * time.Hour, want: 86400},
		"one nanosecond over":       {limit: time.Second + 1, want: 2},
		"1.0000001s":                {limit: 1000000100 * time.Nanosecond, want: 2},
		"1.9s":                      {limit: 1900 * time.Millisecond, want: 2},
		"the largest duration":      {limit: math.MaxInt64, want: 9223372037},
		"one second below the last": {limit: math.MaxInt64 - time.Second, want: 9223372036},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tt.want, model.HostConfig{MaxRun: tt.limit}.RunLimitSeconds())
		})
	}
}

func TestProject_LocalBlockIsTheBlockOfThisMachineAndIsNoHostedCluster(t *testing.T) {
	t.Parallel()

	here, cluster := &model.HostConfig{Local: true}, &model.HostConfig{Provider: "ssh"}

	tests := map[string]struct {
		project model.Project
		block   *model.HostConfig
		hosted  []string
	}{
		"no host block":           {project: model.Project{BuildHost: "local"}},
		"a block here":            {project: model.Project{BuildHost: "local", Host: here}, block: here},
		"a block of a cluster":    {project: model.Project{BuildHost: "box", Host: cluster}, hosted: []string{"box"}},
		"a block for each of two": {project: model.Project{BuildHost: "box", BuildHosts: []string{"box", "local"}, ClusterHosts: map[string]*model.HostConfig{"box": cluster, "local": here}}, block: here, hosted: []string{"box"}},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Same(t, tt.block, tt.project.LocalBlock())
			assert.ElementsMatch(t, tt.hosted, tt.project.HostedClusters())
		})
	}
}

func TestConfig_AHostDictStillPlacesNoGate(t *testing.T) {
	t.Parallel()

	project := model.Project{BuildHost: "a", BuildHosts: []string{"a", "b"}, ClusterHosts: map[string]*model.HostConfig{"a": {GateSlots: 0}, "b": {GateSlots: 1}}}

	assert.Empty(t, project.PlacedHosts())
	assert.Equal(t, "a", project.GateHost(), "a gate stays on the default host, also when that host takes none")
}

func TestProject_AGateStartsAtTheFirstHostOfTheListThatTakesGates(t *testing.T) {
	t.Parallel()

	project := model.Project{BuildHost: "none", BuildHosts: []string{"none", "a", "b"}, LikeHosts: true, ClusterHosts: map[string]*model.HostConfig{"none": {}, "a": {GateSlots: 1}, "b": {GateSlots: 2}}}

	assert.Equal(t, []string{"none", "a", "b"}, project.PlacedHosts())
	assert.False(t, project.TakesGates("none"))
	assert.True(t, project.TakesGates("b"))
	assert.Equal(t, "a", project.GateHost())

	assert.True(t, model.Project{BuildHost: "local"}.TakesGates("local"), "this machine needs no host block to run a gate")
	assert.Equal(t, "gpu", model.Project{BuildHost: "gpu", Host: &model.HostConfig{GateSlots: 1}}.GateHost())
}

func TestJobState_Terminal(t *testing.T) {
	t.Parallel()

	for state, want := range map[model.JobState]bool{
		model.JobPending: false, model.JobRunning: false, model.JobUnknown: false, "": false,
		model.JobSucceeded: true, model.JobFailed: true, model.JobCanceled: true,
		model.JobDied: true, model.JobStale: true, model.JobTimedOut: true, model.JobDiskFull: true, model.JobLost: false,
	} {
		assert.Equal(t, want, state.Terminal(), string(state))
	}
}

func TestRemoteHasHost(t *testing.T) {
	t.Parallel()

	cases := map[string]bool{
		"git@github.com:org/repo.git":   true,
		"github.com:org/repo.git":       true,
		"ssh://git@example.com/org/r":   true,
		"https://example.com/org/r.git": true,
		"file:///srv/repo.git":          false,
		"/srv/repo.git":                 false,
		"../repo.git":                   false,
		"./a:b":                         false,
		"":                              false,
		"https:///nohost":               false,
		"https://[bad":                  false,
		":path":                         false,
		"--upload-pack=x:y":             false,
		"-oProxyCommand=x@h:p":          false,
		"ext::sh -c id":                 false,
		"fd::17":                        false,
		"https://example.com/a::b":      false,
	}

	for remote, want := range cases {
		assert.Equal(t, want, model.RemoteHasHost(remote), remote)
	}
}

func TestParseHostCredentials_TakesOnlyNone(t *testing.T) {
	t.Parallel()

	got, err := model.ParseHostCredentials("none")
	require.NoError(t, err)
	assert.Equal(t, model.HostCredentialsNone, got)

	for _, text := range []string{"some", "None", "", "owner"} {
		_, err = model.ParseHostCredentials(text)
		require.ErrorIs(t, err, model.ErrUnknownHostCredentials, text)
		require.ErrorContains(t, err, `"none"`, text)
	}
}

func TestRemnant_StringNamesTheKindTheNameAndTheState(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		remnant model.Remnant
		want    string
	}{
		"an instance": {remnant: model.Remnant{Kind: model.RemnantInstance, Name: "build-1", State: "STOPPED"}, want: "instance build-1 (STOPPED)"},
		"a disk":      {remnant: model.Remnant{Kind: model.RemnantDisk, Name: "vol-9", State: "READY"}, want: "disk vol-9 (READY)"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tt.want, tt.remnant.String())
		})
	}
}
