package flow

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// The rows of vars.ci_once in the remediation example. Each top-level test sets the vars and the answers of the forge, runs the example unchanged, and reads the steps.

// cioStepsWith lists the recorded steps whose name starts with the prefix.
func cioStepsWith(names []string, prefix string) []string {
	var found []string

	for _, name := range names {
		if strings.HasPrefix(name, prefix) && !strings.Contains(name, "/") {
			found = append(found, name)
		}
	}

	return found
}

func TestCIOnceVar_RefusesAnythingButABool(t *testing.T) {
	t.Parallel()

	for name, value := range map[string]any{"text": "true", "number": json.Number("1"), "list": []any{true}, "dict": map[string]any{"on": true}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, file := ciwRig(t, nil)
			rig.project.Vars[model.CIOnceVar] = value

			_, _, err := ciwRun(t, rig, file)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "vars.ci_once")
			assert.Contains(t, err.Error(), "Write true to run Actions once on the integration pull request")
			assert.Empty(t, rig.models(), "no agent started")
			assert.Empty(t, rig.h.forge.runsAsked, "no read of the runs")
		})
	}
}

func TestCIOnceAccept_ANoSettingMeansNoSweepStep(t *testing.T) {
	t.Parallel()

	rig, file := ciwRig(t, nil)

	_, names, err := ciwRun(t, rig, file)

	require.NoError(t, err)
	assert.Empty(t, cioStepsWith(names, "ci_sweep:"), "no ci_sweep step")
	assert.Empty(t, rig.h.forge.runsAsked)
}

func TestCIOnceAccept_ASettingCancelsTheRunsOfTheLaneAfterThePushAndSkipsTheCIWait(t *testing.T) {
	t.Parallel()

	rig, file := ciwRig(t, ciwWait([]any{}, "1s", 3))
	rig.project.Vars[model.CIOnceVar] = true
	rig.h.forge.workflows = 1
	rig.h.forge.runsOf = map[string][]model.WorkflowRun{testItem: {{ID: 41, Workflow: "ci", HeadSHA: "x", Status: "queued"}}}

	_, names, err := ciwRun(t, rig, file)

	require.NoError(t, err)
	assert.True(t, ciwBefore(names, "push:push-implement#", "ci_sweep:ci-sweep-implement#"), "the sweep follows the push of the lane: %v", names)
	assert.NotEmpty(t, cioStepsWith(names, "ci_sweep:ci-sweep-candidate#"), "each candidate sweeps the lane")
	assert.True(t, slices.Contains(rig.h.forge.runsCancelled, 41), "the active run of the lane branch is cancelled")
	assert.Empty(t, rig.h.forge.checksAsked, "a lane reads no CI when Actions runs once on the integration pull request")
	assert.Zero(t, ciwReads(names)+ciwSleeps(names), "no CI wait")
}

func TestCIOnceAccept_AGreenBatchSweepsTheIntegrationBranchOnceAfterTheMerge(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1")
	rig.project.Vars[model.CIOnceVar] = true
	rig.project.BaseBranch = "trunk"
	rig.h.forge.workflows = 1

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []string{"1"}, rig.merger.landed())

	names := stepNames(t, rig.last)

	assert.NotEmpty(t, cioStepsWith(names, "ci_sweep:ci-sweep-land-"), "the batch that landed is followed by the sweep of the integration branch: %v", names)
	assert.Contains(t, rig.h.forge.runsRead, "main", "the sweep reads the runs of the integration branch of the round")
}

func TestCIOnceAccept_ABatchThatLandsOnTheTrunkSweepsNoIntegrationBranch(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1")
	rig.project.Vars[model.CIOnceVar] = true
	rig.h.forge.workflows = 1

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []string{"1"}, rig.merger.landed())
	assert.Empty(t, cioStepsWith(stepNames(t, rig.last), "ci_sweep:ci-sweep-land-"), "the trunk is never swept")
	assert.NotContains(t, rig.h.forge.runsRead, "main", "no read of the runs of the trunk")
}
