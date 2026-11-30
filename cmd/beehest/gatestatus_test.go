package main

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

var errStatusRead = errors.New("the forge is down")

// statusForge is a forge that posts and reads statuses but cannot tell its login.
type statusForge struct {
	*shipForge
	posted  []model.PostedStatus
	readErr error
}

func (statusForge) PostStatus(context.Context, model.CommitStatus) error { return nil }

func (statusForge) Protection(context.Context, string) (model.Protection, error) {
	return model.Protection{}, nil
}

func (f statusForge) ReadStatuses(context.Context, string, string) ([]model.PostedStatus, error) {
	return f.posted, f.readErr
}

// loggedForge is a statusForge that tells its login.
type loggedForge struct {
	statusForge
	login    string
	loginErr error
}

func (f loggedForge) Login(context.Context) (string, error) { return f.login, f.loginErr }

func posted(creator string, state model.StatusState) model.PostedStatus {
	return model.PostedStatus{CommitStatus: model.CommitStatus{SHA: gated, Context: model.ContextGate, State: state}, Creator: creator}
}

// gateReads is the reader over a project with a writer role whose forge is built by build.
func gateReads(t *testing.T, build func(*shipForge) forge.Forge) gateStatusReads {
	t.Helper()

	p, f, _ := shipping(t, nil)
	p = withWriter(p)
	p.forge = func(model.Project) (forge.Forge, error) { return build(f), nil }

	return gateStatusReads{pulls: p}
}

func logged(statuses ...model.PostedStatus) func(*shipForge) forge.Forge {
	return func(f *shipForge) forge.Forge {
		return loggedForge{statusForge: statusForge{shipForge: f, posted: statuses}, login: "Writer"}
	}
}

func TestGatePassed_OnlyTheNewestStatusOfTheWriterAccountThatIsASuccessPasses(t *testing.T) {
	t.Parallel()

	ok := model.StatusSuccess
	bad := model.StatusFailure

	for _, tc := range []struct {
		name     string
		statuses []model.PostedStatus
		want     bool
	}{
		{"a success of the writer", []model.PostedStatus{posted("writer", ok)}, true},
		{"the login in another case", []model.PostedStatus{posted("WRITER", ok)}, true},
		{"a success of another account only", []model.PostedStatus{posted("intruder", ok)}, false},
		{"a failure of the writer after a success", []model.PostedStatus{posted("writer", bad), posted("writer", ok)}, false},
		{"a success of the writer after a failure", []model.PostedStatus{posted("writer", ok), posted("writer", bad)}, true},
		{"a failure of another account before our success", []model.PostedStatus{posted("intruder", bad), posted("writer", ok)}, true},
		{"a success of another account before our failure", []model.PostedStatus{posted("intruder", ok), posted("writer", bad)}, false},
		{"no status", nil, false},
		{"a pending status of the writer", []model.PostedStatus{posted("writer", model.StatusPending)}, false},
		{"an error status of the writer", []model.PostedStatus{posted("writer", model.StatusError)}, false},
	} {
		got, err := gateReads(t, logged(tc.statuses...)).GatePassed(t.Context(), "p", gated)

		require.NoError(t, err, tc.name)
		assert.Equal(t, tc.want, got, tc.name)
	}
}

func TestGatePassed_ARefusedReadIsAnErrorAndNeverAPass(t *testing.T) {
	t.Parallel()

	_, err := gateReads(t, func(f *shipForge) forge.Forge {
		return loggedForge{statusForge: statusForge{shipForge: f, readErr: errStatusRead}, login: "writer"}
	}).GatePassed(t.Context(), "p", gated)

	require.ErrorIs(t, err, errStatusRead)

	_, err = gateReads(t, func(f *shipForge) forge.Forge {
		return loggedForge{statusForge: statusForge{shipForge: f}, loginErr: errStatusRead}
	}).GatePassed(t.Context(), "p", gated)

	require.ErrorIs(t, err, errStatusRead)
}

func TestGatePassed_AForgeThatCannotReadStatusesOrTellItsLoginHasNoPassToTrust(t *testing.T) {
	t.Parallel()

	got, err := gateReads(t, func(f *shipForge) forge.Forge { return f }).GatePassed(t.Context(), "p", gated)

	require.NoError(t, err)
	assert.False(t, got, "a forge with no status side")

	got, err = gateReads(t, func(f *shipForge) forge.Forge {
		return statusForge{shipForge: f, posted: []model.PostedStatus{posted("writer", model.StatusSuccess)}}
	}).GatePassed(t.Context(), "p", gated)

	require.NoError(t, err)
	assert.False(t, got, "a forge that cannot tell whose status is whose")
}

func TestGatePassed_AProjectWithNoWriterRoleReadsNothing(t *testing.T) {
	t.Parallel()

	p, _, _ := shipping(t, nil)
	p.forge = func(model.Project) (forge.Forge, error) { return nil, errStatusRead }

	got, err := gateStatusReads{pulls: p}.GatePassed(t.Context(), "p", gated)

	require.NoError(t, err, "the forge is never built for a project that posts no status")
	assert.False(t, got)
}

func TestGatePassed_AnUnknownProjectAndAForgeThatFailsToBuildAreErrors(t *testing.T) {
	t.Parallel()

	reads := gateReads(t, logged())

	_, err := reads.GatePassed(t.Context(), "other", gated)
	require.ErrorIs(t, err, errUnknownProject)

	reads.pulls.forge = func(model.Project) (forge.Forge, error) { return nil, errStatusRead }

	_, err = reads.GatePassed(t.Context(), "p", gated)
	require.ErrorIs(t, err, errStatusRead)
}
