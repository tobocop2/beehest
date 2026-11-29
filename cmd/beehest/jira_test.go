package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store/beads"
	"github.com/tobocop2/beehest/internal/store/beads/beadstest"
	"github.com/tobocop2/beehest/internal/store/jira"
)

// jiraProject returns a Jira project whose keys a test changes. A key set to "-" is left out.
func jiraProject(change map[string]string) model.Project {
	keys := map[string]string{
		jira.BlockSite: "https://acme.atlassian.net", jira.BlockProject: "PROJ", jira.BlockEmail: "ci@acme.example", jira.BlockClosed: "Done",
	}

	for key, value := range change {
		keys[key] = value
	}

	var entries []model.BlockEntry

	for key, value := range keys {
		if value != "-" {
			entries = append(entries, model.TextEntry(key, value))
		}
	}

	return model.Project{
		Name: "p", Tracker: jira.Tracker, Blocks: map[string]*model.Block{jira.BlockName: model.NewBlock("p.star:1", entries)},
		Credentials: map[model.Role]model.Credential{model.RoleTracker: {File: "~/.config/beehest/credentials/jira.token"}},
	}
}

func checkJiraProject(t *testing.T, project model.Project) error {
	t.Helper()

	return newAdapters(beadstest.NewBd(t), nil, nil).checkTrackerAndForge(t.Context(), project)
}

func TestJiraProject_CheckAcceptsAFullProject(t *testing.T) {
	t.Parallel()

	require.NoError(t, checkJiraProject(t, jiraProject(nil)))
}

func TestJiraProject_CheckRefusesAProjectWithoutTheJiraBlock(t *testing.T) {
	t.Parallel()

	project := jiraProject(nil)
	project.Blocks = nil

	require.ErrorContains(t, checkJiraProject(t, project), "project p: jira:")
}

func TestJiraProject_CheckRefusesABlockWithoutClosedTransition(t *testing.T) {
	t.Parallel()

	require.ErrorContains(t, checkJiraProject(t, jiraProject(map[string]string{jira.BlockClosed: "-"})), "`closed_transition` is blank")
}

func TestJiraProject_CheckRefusesABlankClosedTransition(t *testing.T) {
	t.Parallel()

	require.ErrorContains(t, checkJiraProject(t, jiraProject(map[string]string{jira.BlockClosed: "  "})), "`closed_transition` is blank")
}

func TestJiraProject_CheckRefusesASiteThatIsNotHTTPS(t *testing.T) {
	t.Parallel()

	require.ErrorContains(t, checkJiraProject(t, jiraProject(map[string]string{jira.BlockSite: "http://acme.atlassian.net"})), "Write an https address")
}

func TestJiraProject_CheckRefusesAFilterThatOrdersTheRows(t *testing.T) {
	t.Parallel()

	require.ErrorContains(t, checkJiraProject(t, jiraProject(map[string]string{jira.BlockJQL: "component = api ORDER BY rank"})), "ORDER BY")
}

func TestJiraProject_CheckRefusesAProjectWithoutATrackerCredential(t *testing.T) {
	t.Parallel()

	project := jiraProject(nil)
	project.Credentials = nil

	err := checkJiraProject(t, project)

	require.ErrorContains(t, err, "the Jira tracker needs the token of its account")
	require.ErrorContains(t, err, "tracker")
}

func TestJiraProject_CheckRefusesAProjectKeyThatIsTheBeadsPrefix(t *testing.T) {
	t.Parallel()

	project := jiraProject(nil)
	project.Blocks[beads.BlockName] = beadstest.Block("proj")

	require.ErrorContains(t, checkJiraProject(t, project), "is also the beads prefix")

	project.Blocks[beads.BlockName] = beadstest.Block("other")
	require.NoError(t, checkJiraProject(t, project))
}

func TestJiraProject_AJiraItemHasNoIssueNumberForTheGithubReads(t *testing.T) {
	t.Parallel()

	number, err := issueNumber(jira.Tracker, "PROJ-5")
	require.NoError(t, err)
	assert.Zero(t, number)

	reads := pulls{projects: map[string]config.Project{"p": {Project: jiraProject(nil)}}}

	same, err := reads.SameItem("p", "PROJ-5", "PROJ-05")
	require.NoError(t, err)
	assert.False(t, same)

	state, found, err := (queueReads{pulls: reads}).IssueState(t.Context(), "p", 5)
	require.NoError(t, err)
	assert.False(t, found)
	assert.Empty(t, state)
}

func TestJiraProject_BuildNeedsTheLoadedTokenAndBuildsTheStore(t *testing.T) {
	t.Parallel()

	project := jiraProject(nil)

	_, err := newJira(nil, project)
	require.ErrorContains(t, err, "project p:")

	built, err := newJira(&writers{trackers: map[string]string{"p": "tok"}}, project)
	require.NoError(t, err)
	assert.NotNil(t, built)

	_, err = newJira(&writers{trackers: map[string]string{"p": "tok"}}, jiraProject(map[string]string{jira.BlockClosed: "-"}))
	require.Error(t, err)

	_, err = newJira(&writers{trackers: map[string]string{"p": " "}}, project)
	require.Error(t, err)
}
