package gate_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/model"
)

func programProject() model.Project {
	project := hostProject()
	project.GateProgram = []string{"Makefile", "scripts/"}

	return project
}

func TestRun_AHostGateWithAGateProgramPutsTheProgramWordsInTheJob(t *testing.T) {
	t.Parallel()

	remote := &fakeRemote{state: model.JobSucceeded}
	g := build(&fakeShell{}, &fakeTree{states: []gate.State{clean(headA)}}, remote)

	_, err := g.Run(context.Background(), hostRequest(programProject()))
	require.NoError(t, err)
	require.Len(t, remote.submitted, 1)

	words := strings.Split(remote.submitted[0].Command, " && ")
	fields := strings.Split(strings.ReplaceAll(remote.submitted[0].Command, " && ", "; "), "; ")

	assert.Contains(t, fields, "gppaths='Makefile scripts/'")
	assert.Contains(t, fields, "gpsha="+tipSHA)
	assert.Contains(t, words, "{ { gpgit rm -r -q -f --ignore-unmatch -- Makefile")
	assert.Contains(t, words, "rm -rf -- Makefile; }\n}")
	assert.Contains(t, words, "{ { gpgit rm -r -q -f --ignore-unmatch -- scripts/")
	assert.Contains(t, words, "rm -rf -- scripts/; }\n}")
	assert.Contains(t, remote.submitted[0].Command, "gpcompare; chk=$?; echo; echo beehest-gate-outputs", "the final check runs after the last step and before the closing block")
}

func TestRun_AHostGateWithNoGateProgramHasNoProgramWords(t *testing.T) {
	t.Parallel()

	remote := &fakeRemote{state: model.JobSucceeded}
	g := build(&fakeShell{}, &fakeTree{states: []gate.State{clean(headA)}}, remote)

	_, err := g.Run(context.Background(), hostRequest(hostProject()))
	require.NoError(t, err)
	require.Len(t, remote.submitted, 1)
	words := strings.Split(remote.submitted[0].Command, " && ")

	assert.NotContains(t, words, "gprefuse")
	assert.NotContains(t, words, "gpcompare")

	for _, word := range words {
		assert.False(t, strings.HasPrefix(word, "gpsnap=") || strings.HasPrefix(word, "gpabs"), word)
	}
}

func TestRun_AHostGateWithAGateProgramAndNoBaseCommitStartsNoJob(t *testing.T) {
	t.Parallel()

	remote := &fakeRemote{state: model.JobSucceeded}
	g := build(&fakeShell{}, &fakeTree{states: []gate.State{clean(headA)}}, remote)
	request := hostRequest(programProject())
	request.BaseSHA = ""

	_, err := g.Run(context.Background(), request)

	require.ErrorIs(t, err, gate.ErrNoBase)
	assert.Empty(t, remote.submitted)
}

func TestVerdict_ARefusedHeadReadsAsAFailedGateProgramStepWithTheChangedPaths(t *testing.T) {
	t.Parallel()

	log := "beehest-gate-program the head changed the gate program, paths Makefile scripts/check.sh. The gate runs the program of the base commit.\nbeehest-gate-done\n"
	remote := logRemote{fakeRemote: &fakeRemote{state: model.JobFailed}, log: log}

	result := runFailedHostJob(t, remote)

	assert.Equal(t, []gate.Step{step(gate.StepCommand, gate.StatusUnknown), step(model.StepGateProgram, gate.StatusFail)}, brief(result.Steps))
	assert.Contains(t, result.Report, "Makefile scripts/check.sh")
}

func TestKey_TheGateProgramListIsPartOfTheKey(t *testing.T) {
	t.Parallel()

	g := build(&fakeShell{}, &fakeTree{states: []gate.State{clean(headA), clean(headA)}}, &fakeRemote{})
	plain, err := g.Key(context.Background(), hostRequest(hostProject()))
	require.NoError(t, err)

	listed, err := g.Key(context.Background(), hostRequest(programProject()))
	require.NoError(t, err)

	assert.NotEqual(t, plain.ID, listed.ID)
}
