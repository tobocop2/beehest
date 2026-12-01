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

var keyDigest = model.GateKeyDigest("the gate key")

func posted(creator string, state model.StatusState) model.PostedStatus {
	return postedWith(creator, state, model.GatePassedDescription(keyDigest))
}

func postedWith(creator string, state model.StatusState, description string) model.PostedStatus {
	return model.PostedStatus{CommitStatus: model.CommitStatus{SHA: gated, Context: model.ContextGate, State: state, Description: description}, Creator: creator}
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
		{"a success of the writer with another key digest", []model.PostedStatus{postedWith("writer", ok, model.GatePassedDescription(model.GateKeyDigest("changed")))}, false},
		{"a success of an older engine with no key digest", []model.PostedStatus{postedWith("writer", ok, "The gate passed on this head.")}, false},
		{"a success of the writer that names a bot login", []model.PostedStatus{posted("beehest-app[bot]", ok)}, false},
		{"no status", nil, false},
		{"a pending status of the writer", []model.PostedStatus{posted("writer", model.StatusPending)}, false},
		{"an error status of the writer", []model.PostedStatus{posted("writer", model.StatusError)}, false},
	} {
		got, err := gateReads(t, logged(tc.statuses...)).GatePassed(t.Context(), "p", gated, keyDigest)

		require.NoError(t, err, tc.name)
		assert.Equal(t, tc.want, got, tc.name)
	}
}

func TestGatePassed_ARefusedReadIsAnErrorAndNeverAPass(t *testing.T) {
	t.Parallel()

	_, err := gateReads(t, func(f *shipForge) forge.Forge {
		return loggedForge{statusForge: statusForge{shipForge: f, readErr: errStatusRead}, login: "writer"}
	}).GatePassed(t.Context(), "p", gated, keyDigest)

	require.ErrorIs(t, err, errStatusRead)

	_, err = gateReads(t, func(f *shipForge) forge.Forge {
		return loggedForge{statusForge: statusForge{shipForge: f}, loginErr: errStatusRead}
	}).GatePassed(t.Context(), "p", gated, keyDigest)

	require.ErrorIs(t, err, errStatusRead)
}

func TestGatePassed_AForgeThatCannotReadStatusesOrTellItsLoginHasNoPassToTrust(t *testing.T) {
	t.Parallel()

	got, err := gateReads(t, func(f *shipForge) forge.Forge { return f }).GatePassed(t.Context(), "p", gated, keyDigest)

	require.NoError(t, err)
	assert.False(t, got, "a forge with no status side")

	got, err = gateReads(t, func(f *shipForge) forge.Forge {
		return statusForge{shipForge: f, posted: []model.PostedStatus{posted("writer", model.StatusSuccess)}}
	}).GatePassed(t.Context(), "p", gated, keyDigest)

	require.NoError(t, err)
	assert.False(t, got, "a forge that cannot tell whose status is whose")
}

func TestGatePassed_AProjectWithNoWriterRoleReadsNothing(t *testing.T) {
	t.Parallel()

	p, _, _ := shipping(t, nil)
	p.forge = func(model.Project) (forge.Forge, error) { return nil, errStatusRead }

	got, err := gateStatusReads{pulls: p}.GatePassed(t.Context(), "p", gated, keyDigest)

	require.NoError(t, err, "the forge is never built for a project that posts no status")
	assert.False(t, got)
}

func TestGatePassed_AnUnknownProjectAndAForgeThatFailsToBuildAreErrors(t *testing.T) {
	t.Parallel()

	reads := gateReads(t, logged())

	_, err := reads.GatePassed(t.Context(), "other", gated, keyDigest)
	require.ErrorIs(t, err, errUnknownProject)

	reads.pulls.forge = func(model.Project) (forge.Forge, error) { return nil, errStatusRead }

	_, err = reads.GatePassed(t.Context(), "p", gated, keyDigest)
	require.ErrorIs(t, err, errStatusRead)
}

func TestGatePassed_AnAppAccountThatTheForgeReportsAsABotLoginIsTheOneThatCounts(t *testing.T) {
	t.Parallel()

	statuses := []model.PostedStatus{posted("Beehest-App[bot]", model.StatusSuccess), posted("beehest[bot]", model.StatusFailure)}
	build := func(f *shipForge) forge.Forge {
		return loggedForge{statusForge: statusForge{shipForge: f, posted: statuses}, login: "beehest-app[bot]"}
	}

	got, err := gateReads(t, build).GatePassed(t.Context(), "p", gated, keyDigest)

	require.NoError(t, err)
	assert.True(t, got, "the newest status of the bot login that the forge reports passes, and the other bot is not us")
}

func TestGatePassed_AnEmptyDigestPassesNothing(t *testing.T) {
	t.Parallel()

	got, err := gateReads(t, logged(posted("writer", model.StatusSuccess))).GatePassed(t.Context(), "p", gated, "")

	require.NoError(t, err)
	assert.False(t, got)
}

// postRecorder is a forge that records the status that it is asked to post.
type postRecorder struct {
	loggedForge
	sent *[]model.CommitStatus
	err  error
}

func (f postRecorder) PostStatus(_ context.Context, status model.CommitStatus) error {
	*f.sent = append(*f.sent, status)

	return f.err
}

func TestPostPassed_PostsASuccessWithTheKeyDigestInTheDescription(t *testing.T) {
	t.Parallel()

	var sent []model.CommitStatus

	reads := gateReads(t, func(f *shipForge) forge.Forge {
		return postRecorder{loggedForge: loggedForge{statusForge: statusForge{shipForge: f}}, sent: &sent}
	})

	require.NoError(t, reads.PostPassed(t.Context(), "p", gated, keyDigest))

	want := model.CommitStatus{SHA: gated, Context: model.ContextGate, State: model.StatusSuccess, Description: "The gate passed on this head (key " + keyDigest + ")."}
	assert.Equal(t, []model.CommitStatus{want}, sent)
	assert.Equal(t, keyDigest, model.DigestOfGateStatus(sent[0].Description), "the reader finds the digest in what the poster wrote")
}

func TestPostPassed_AFailedPostIsAnErrorAndAForgeWithNoStatusSidePostsNothing(t *testing.T) {
	t.Parallel()

	var sent []model.CommitStatus

	reads := gateReads(t, func(f *shipForge) forge.Forge {
		return postRecorder{loggedForge: loggedForge{statusForge: statusForge{shipForge: f}}, sent: &sent, err: errStatusRead}
	})

	require.ErrorIs(t, reads.PostPassed(t.Context(), "p", gated, keyDigest), errStatusRead)

	bare := gateReads(t, func(f *shipForge) forge.Forge { return f })

	require.NoError(t, bare.PostPassed(t.Context(), "p", gated, keyDigest))
	assert.Len(t, sent, 1, "only the first forge was asked to post")
}

func TestPostPassed_AProjectWithNoWriterRoleAnUnknownProjectAndABrokenForgeBuild(t *testing.T) {
	t.Parallel()

	p, _, _ := shipping(t, nil)
	p.forge = func(model.Project) (forge.Forge, error) { return nil, errStatusRead }

	require.NoError(t, gateStatusReads{pulls: p}.PostPassed(t.Context(), "p", gated, keyDigest), "no writer role: no status, and the forge is never built")

	reads := gateReads(t, logged())

	require.ErrorIs(t, reads.PostPassed(t.Context(), "other", gated, keyDigest), errUnknownProject)

	reads.pulls.forge = func(model.Project) (forge.Forge, error) { return nil, errStatusRead }

	require.ErrorIs(t, reads.PostPassed(t.Context(), "p", gated, keyDigest), errStatusRead)
}

// brokenProbe is a forge that records its posts and whose probe of the statuses ability fails with a real error.
type brokenProbe struct{ postRecorder }

func (brokenProbe) Probe(context.Context, forge.Ability) error { return errStatusRead }

func TestGateStatus_AProbeThatFailsIsAnErrorForTheCallerAndWritesNothing(t *testing.T) {
	t.Parallel()

	var sent []model.CommitStatus

	reads := gateReads(t, func(f *shipForge) forge.Forge {
		return brokenProbe{postRecorder{loggedForge: loggedForge{statusForge: statusForge{shipForge: f}, login: "writer"}, sent: &sent}}
	})

	got, err := reads.GatePassed(t.Context(), "p", gated, keyDigest)

	require.ErrorIs(t, err, errStatusRead)
	assert.False(t, got, "a probe that fails is never a pass")

	err = reads.PostPassed(t.Context(), "p", gated, keyDigest)

	require.ErrorIs(t, err, errStatusRead)
	assert.Empty(t, sent, "nothing is posted when the probe fails")
}
