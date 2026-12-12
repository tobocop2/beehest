package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/flow"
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

	number, err := issueNumber(claimsOf(jira.Tracker), jira.Tracker, "PROJ-5")
	require.NoError(t, err)
	assert.Zero(t, number)

	reads := pulls{projects: map[string]config.Project{"p": {Project: jiraProject(nil)}}, claims: claimsOf(jira.Tracker)}

	same, err := reads.SameItem("p", "PROJ-5", "PROJ-05")
	require.NoError(t, err)
	assert.False(t, same)

	state, found, err := (queueReads{pulls: reads}).IssueState(t.Context(), "p", 5)
	require.NoError(t, err)
	assert.False(t, found)
	assert.Empty(t, state)
}

// trackerHome makes a home folder with the tracker token file and returns the config of a Jira project that names it and the options of the engine.
func trackerHome(t *testing.T) (config.Config, flow.Options) {
	t.Helper()

	home := evaluated(t, t.TempDir())
	folder := filepath.Join(home, ".config", "beehest", "credentials")
	require.NoError(t, os.MkdirAll(folder, 0o700))
	require.NoError(t, exectest.ChmodFolder(folder, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(folder, "jira.token"), []byte("jira-token-value\n"), 0o600))

	opts := flow.Options{StateDir: evaluated(t, t.TempDir()), Env: map[string]string{"HOME": home, "PATH": testPath}}

	return config.Config{Projects: map[string]config.Project{"p": {Project: jiraProject(nil)}, "q": {}}}, opts
}

func TestJiraProject_StartLoadsTheTrackerTokenOfAProjectThatDeclaresOne(t *testing.T) {
	t.Parallel()

	cfg, opts := trackerHome(t)
	roles := &writers{}

	require.NoError(t, roles.start(t.Context(), cfg, opts))

	token, found := roles.trackerToken("p")
	assert.True(t, found)
	assert.Equal(t, "jira-token-value", token)

	_, found = roles.trackerToken("q")
	assert.False(t, found)

	var none *writers

	_, found = none.trackerToken("p")
	assert.False(t, found)
}

func TestJiraProject_StartRefusesTheTrackerTokenInAnEnvironmentThatAnAgentStepGets(t *testing.T) {
	t.Parallel()

	cfg, opts := trackerHome(t)
	opts.Env["PATH"] += ":jira-token-value"

	require.ErrorContains(t, (&writers{}).start(t.Context(), cfg, opts), "holds a credential in PATH")
}

func TestJiraProject_StartRefusesAMissingTrackerCredential(t *testing.T) {
	t.Parallel()

	cfg, opts := trackerHome(t)
	missing := cfg.Projects["p"]
	missing.Credentials = map[model.Role]model.Credential{model.RoleTracker: {File: "~/.config/beehest/credentials/none.token"}}
	cfg.Projects["p"] = missing

	require.ErrorContains(t, (&writers{}).start(t.Context(), cfg, opts), "project p: the tracker credential")
}

func TestJiraProject_TheEntryBuildsTheStoreAndRefusesAProjectWithoutAToken(t *testing.T) {
	t.Parallel()

	_, err := jiraTracker(nil).build(t.Context(), jiraProject(nil))
	require.Error(t, err)

	built, err := jiraTracker(&writers{trackers: map[string]string{"p": "tok"}}).build(t.Context(), jiraProject(nil))
	require.NoError(t, err)
	assert.NotNil(t, built)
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
