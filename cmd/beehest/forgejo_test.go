package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/credential"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/forge/forgejo"
	forgegithub "github.com/tobocop2/beehest/internal/forge/github"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store/beads/beadstest"
	storegithub "github.com/tobocop2/beehest/internal/store/github"
	"github.com/tobocop2/beehest/internal/store/local"
)

func forgejoProject(name model.ForgeName, address string) model.Project {
	return model.Project{
		Name: "p", Repo: "o/n", Tracker: local.Tracker, Forge: name,
		Credentials: map[model.Role]model.Credential{model.RoleWriter: {File: "writer"}},
		Blocks:      map[string]*model.Block{forgejo.BlockName: model.NewBlock("p.toml:1", []model.BlockEntry{model.TextEntry(forgejo.BlockURL, address)})},
	}
}

func TestEntries_ForgejoAndGiteaShareOneAdapter(t *testing.T) {
	t.Parallel()

	table := newAdapters(beadstest.NewBd(t), nil, nil)
	table.writers.byProject = map[string]writerRole{"p": {token: "secret"}}

	for _, name := range []model.ForgeName{forgejo.Name, forgejo.GiteaName} {
		built, err := table.forge(forgejoProject(name, "https://git.example"))
		require.NoError(t, err, name)
		cloner, ok := built.(interface{ CloneURL() string })
		require.True(t, ok, name)
		assert.Equal(t, "https://git.example/o/n.git", cloner.CloneURL(), name)
	}
}

func TestForgejoForge_NeedsAWriterCredential(t *testing.T) {
	t.Parallel()

	table := newAdapters(beadstest.NewBd(t), nil, nil)
	table.writers.byProject = map[string]writerRole{"p": {token: "secret"}}

	noWriter := forgejoProject(forgejo.Name, "https://git.example")
	noWriter.Credentials = nil

	_, err := table.forge(noWriter)
	require.ErrorContains(t, err, "needs a writer credential")

	table.writers.byProject = nil

	_, err = table.forge(forgejoProject(forgejo.Name, "https://git.example"))
	require.Error(t, err, "a writer that the start did not load")
}

func TestStart_ForgejoWithSecurityAlertsRefuses(t *testing.T) {
	t.Parallel()

	cfg, opts := writerHome(t)
	project := cfg.Projects["p"]
	project.Forge = forgejo.Name
	project.Credentials = nil
	project.SecurityAlerts = true
	cfg.Projects["p"] = project

	built, err := forgejo.New("https://git.example", "o/r", "tok", nil)
	require.NoError(t, err)

	roles := &writers{forges: func(model.Project) (forge.Forge, error) { return built, nil }}

	err = roles.start(t.Context(), cfg, opts)

	require.ErrorIs(t, err, forge.ErrNoCapability)
	require.ErrorContains(t, err, "security alerts")
}

func TestStart_ForgejoActionsOnRefusesWhateverCILockedSaysAndActionsOffStarts(t *testing.T) {
	t.Parallel()

	for _, actions := range []bool{true, false} {
		instance := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/repos/o/r" {
				http.NotFound(w, r)

				return
			}

			w.Header().Set("Content-Type", "application/json")
			_, err := fmt.Fprintf(w, `{"default_branch": "main", "has_actions": %t}`, actions)
			assert.NoError(t, err)
		}))
		t.Cleanup(instance.Close)

		built, err := forgejo.New(instance.URL, "o/r", "tok", instance.Client())
		require.NoError(t, err)

		for _, locked := range []bool{false, true} {
			roles, cfg, opts := withForge(t, locked, built, nil)
			project := cfg.Projects["p"]
			project.Forge = forgejo.Name
			cfg.Projects["p"] = project

			err := roles.start(t.Context(), cfg, opts)

			if actions {
				require.ErrorIs(t, err, credential.ErrCIWritable, "actions on, ci_locked %t", locked)

				continue
			}

			require.NoError(t, err, "actions off, ci_locked %t", locked)
		}
	}
}

func TestForgejoForge_RefusesABadAddressAndAMissingBlock(t *testing.T) {
	t.Parallel()

	table := newAdapters(beadstest.NewBd(t), nil, nil)
	table.writers.byProject = map[string]writerRole{"p": {token: "secret"}}

	_, err := table.forge(forgejoProject(forgejo.Name, "http://git.example"))
	require.ErrorContains(t, err, "https address")

	noBlock := forgejoProject(forgejo.Name, "")
	noBlock.Blocks = nil

	_, err = table.forge(noBlock)
	require.ErrorContains(t, err, "must name the instance")
}

func TestForgejoForge_TheRegistryHoldsTheBlockTheKeysAndNoProgram(t *testing.T) {
	t.Parallel()

	registered := newAdapters(beadstest.NewBd(t), nil, nil).registry()

	for _, name := range []model.ForgeName{forgejo.Name, forgejo.GiteaName} {
		assert.Equal(t, forgejo.Block(), *registered.Forges[name].Block, name)
		assert.Equal(t, []string{"repo"}, registered.Forges[name].Keys, name)
		assert.Empty(t, registered.Forges[name].Tools, "doctor asks for no program for %s", name)
	}
}

func TestForgejoForge_TheCIFilesAreTheFoldersOfTheInstanceAndHaveNoFixCommand(t *testing.T) {
	t.Parallel()

	table := newAdapters(beadstest.NewBd(t), nil, nil)

	for _, name := range []model.ForgeName{forgejo.Name, forgejo.GiteaName} {
		policy := table.ciOf(name)
		assert.Equal(t, forgejo.WorkflowDirs(), policy.paths, name)
		assert.Empty(t, policy.fix, name)
	}
}

func TestCheck_RefusesAGitHubTrackerBesideAForgeOfAnotherKind(t *testing.T) {
	t.Parallel()

	table := newAdapters(beadstest.NewBd(t), nil, nil)

	err := table.check(t.Context(), model.Project{Name: "p", Repo: "o/n", Tracker: storegithub.Tracker, Forge: forgejo.Name})
	require.ErrorContains(t, err, "the github tracker reads issues through the github forge")

	good := model.Project{Name: "p", Repo: "o/n", Tracker: storegithub.Tracker, Forge: forgegithub.Name, Claims: "beads", Blocks: beadstest.Blocks("p")}
	require.NoError(t, tracksThroughForge(good))
	require.NoError(t, tracksThroughForge(model.Project{Name: "p", Tracker: storegithub.Tracker}), "no forge, nothing to pair")
	require.NoError(t, tracksThroughForge(forgejoProject(forgejo.Name, "https://git.example")), "another tracker may go with it")
}
