package main

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	forgegithub "github.com/tobocop2/beehest/internal/forge/github"
	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
)

func TestNewLife_TheMergeRequestCarriesTheAlertKeyAndTheCIFilesOfTheForge(t *testing.T) {
	t.Parallel()

	project := config.Project{Project: model.Project{Name: "p", Forge: forgegithub.Name, SecurityAlerts: true}}
	life := newLife(config.Config{Projects: map[string]config.Project{"p": project}}, newAdapters(nil, nil, nil), worktrees{})

	request := life.request(project, 7, gated, flow.MergeSettings{}, nil)

	assert.True(t, request.Alerts, "the key security_alerts of the project turns the check on")
	assert.Equal(t, []string{forgegithub.WorkflowDir}, request.CIPaths)
	assert.Equal(t, forgegithub.WorkflowFix, request.CIFix)
	assert.Equal(t, forgegithub.WebCommitter, request.WebCommitter)
}

func TestNewLife_TheMergeRequestOfAProjectWithoutTheAlertKeyChecksNoAlerts(t *testing.T) {
	t.Parallel()

	project := config.Project{Project: model.Project{Name: "p", Forge: forgegithub.Name}}
	life := newLife(config.Config{Projects: map[string]config.Project{"p": project}}, newAdapters(nil, nil, nil), worktrees{})

	request := life.request(project, 7, gated, flow.MergeSettings{}, nil)

	assert.False(t, request.Alerts)
}

// alertShip is the forge of the merge scripts with the alert read: it reports one open alert at each head.
type alertShip struct{ *shipForge }

func (alertShip) OpenAlerts(_ context.Context, pr int, sha string) ([]model.Alert, error) {
	return []model.Alert{{Number: pr, Rule: "go/sql-injection", Severity: "high", URL: sha}}, nil
}

func TestMerge_AProjectWithSecurityAlertsIsRefusedByTheMergeStepOnAnOpenAlertBeforeAnyWrite(t *testing.T) {
	t.Parallel()

	p, f, settings := shipping(t, nil)
	p.projects = map[string]config.Project{"p": {Project: model.Project{Repo: "o/r", SecurityAlerts: true}}}
	p.forge = func(model.Project) (forge.Forge, error) { return alertShip{f}, nil }

	result, err := p.Merge(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Equal(t, merge.Refused, result.Stop, strings.Join(result.Lines, "\n"))
	assert.Contains(t, strings.Join(result.Lines, "\n"), "open security alerts")
	assert.Empty(t, f.writes, "the refusal comes before any write")
}

func TestMerge_AProjectWithoutSecurityAlertsReadsNoAlertAndMergesOnAForgeWithOneOpenAlert(t *testing.T) {
	t.Parallel()

	p, f, settings := shipping(t, nil)
	p.forge = func(model.Project) (forge.Forge, error) { return alertShip{f}, nil }

	result, err := p.Merge(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Equal(t, merge.Done, result.Stop, strings.Join(result.Lines, "\n"))
}

func TestMerge_ACIFileChangeIsRefusedByTheMergeStepWithTheCIPathsAndTheFixOfTheForge(t *testing.T) {
	t.Parallel()

	p, f, settings := shipping(t, map[string]any{"files": []any{map[string]any{"path": ".github/workflows/ci.yml"}}})
	p.ci = func(model.ForgeName) ciPolicy {
		return ciPolicy{paths: []string{".github/workflows/"}, fix: "grant the workflow scope"}
	}

	result, err := p.Merge(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Equal(t, merge.NoWorkflowScope, result.Stop, strings.Join(result.Lines, "\n"))
	assert.Contains(t, strings.Join(result.Lines, "\n"), "Run: grant the workflow scope")
	assert.Empty(t, f.writes, "the refusal comes before any write")
}

func TestMerge_ACIFileChangeMergesWhenTheForgeNamesNoCIFiles(t *testing.T) {
	t.Parallel()

	p, _, settings := shipping(t, map[string]any{"files": []any{map[string]any{"path": ".github/workflows/ci.yml"}}})

	result, err := p.Merge(t.Context(), "p", "item", gated, settings)

	require.NoError(t, err)
	assert.Equal(t, merge.Done, result.Stop, strings.Join(result.Lines, "\n"))
}
