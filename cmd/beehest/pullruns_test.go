package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	forgegithub "github.com/tobocop2/beehest/internal/forge/github"
	"github.com/tobocop2/beehest/internal/model"
)

// runForge is a forge with the workflow runs ability. It counts the workflows as one.
type runForge struct{ reviewForge }

func (runForge) WorkflowRuns(context.Context, string, string) ([]model.WorkflowRun, error) {
	return nil, nil
}
func (runForge) BranchTip(context.Context, string) (string, error) { return "", nil }
func (runForge) CancelRun(context.Context, int64) error            { return nil }
func (runForge) RerunRun(context.Context, int64) error             { return nil }
func (runForge) ActiveWorkflows(context.Context) (int, error)      { return 1, nil }

func TestPullsRuns_ServesTheRunsOfAForgeThatHasTheAbilityAndRefusesOneThatLacksIt(t *testing.T) {
	t.Parallel()

	got, err := reviewsOver(&runForge{}).Runs(t.Context(), "p")

	require.NoError(t, err)
	count, err := got.ActiveWorkflows(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 1, count)

	_, err = reviewsOver(&reviewForge{}).Runs(t.Context(), "p")
	require.ErrorIs(t, err, forge.ErrNoCapability)
	require.ErrorContains(t, err, string(forge.AbilityRuns))

	_, err = reviewsOver(&runForge{}).Runs(t.Context(), "unknown")
	require.ErrorIs(t, err, errUnknownProject)
}

func TestStart_RefusesCIOnceOnAForgeWithoutWorkflowRuns(t *testing.T) {
	t.Parallel()

	roles, cfg, opts := withForge(t, true, ciForge{answer: model.CIWriteNo}, nil)
	project := cfg.Projects["p"]
	project.Vars = map[string]any{model.CIOnceVar: true}
	cfg.Projects["p"] = project

	err := roles.start(t.Context(), cfg, opts)

	require.ErrorIs(t, err, forge.ErrNoCapability)
	require.ErrorContains(t, err, "workflow runs")

	project.Vars = map[string]any{model.CIOnceVar: false}
	cfg.Projects["p"] = project
	require.NoError(t, roles.start(t.Context(), cfg, opts), "a project that sets ci_once to false needs no ability")

	roles, cfg, opts = withForge(t, true, runsCIForge{ciForge{answer: model.CIWriteNo}}, nil)
	project = cfg.Projects["p"]
	project.Vars = map[string]any{model.CIOnceVar: true}
	cfg.Projects["p"] = project

	require.NoError(t, roles.start(t.Context(), cfg, opts), "a forge with the runs ability starts")
}

// runsCIForge is a ciForge that also lists, cancels and reruns workflow runs.
type runsCIForge struct{ ciForge }

func (runsCIForge) WorkflowRuns(context.Context, string, string) ([]model.WorkflowRun, error) {
	return nil, nil
}
func (runsCIForge) BranchTip(context.Context, string) (string, error) { return "", nil }
func (runsCIForge) CancelRun(context.Context, int64) error            { return nil }
func (runsCIForge) RerunRun(context.Context, int64) error             { return nil }
func (runsCIForge) ActiveWorkflows(context.Context) (int, error)      { return 1, nil }

func TestNewLife_ALaneMergeOfAProjectWithCIOnceSkipsTheActionsChecks(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		once any
		base string
		want bool
	}{
		{"a_lane_with_the_setting_on", true, "integration/r1", true},
		{"the_trunk_with_the_setting_on", true, "main", false},
		{"a_lane_with_the_setting_off", false, "integration/r1", false},
		{"a_lane_with_the_setting_not_a_bool", "yes", "integration/r1", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			project := config.Project{Project: model.Project{Name: "p", Forge: forgegithub.Name, BaseBranch: "main", Vars: map[string]any{model.CIOnceVar: tc.once}}}
			life := newLife(config.Config{Projects: map[string]config.Project{"p": project}}, newAdapters(nil, nil, nil), worktrees{})

			assert.Equal(t, tc.want, life.request(project, 7, gated, flow.MergeSettings{Base: tc.base}, nil).LaneOfCIOnce)
		})
	}
}
