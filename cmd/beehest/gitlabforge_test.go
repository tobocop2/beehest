package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	forgegitlab "github.com/tobocop2/beehest/internal/forge/gitlab"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec/reach"
)

func gitlabProject(host string) model.Project {
	return model.Project{
		Name: "p", Repo: "g/s/p", Forge: forgegitlab.Name, ForgeHost: host,
		Credentials: map[model.Role]model.Credential{model.RoleWriter: {File: "f"}},
	}
}

func TestAdapters_TheGitlabEntryTakesSubgroupsAHostAndGuardsTheCIFile(t *testing.T) {
	t.Parallel()

	table := newAdapters(nil, nil, nil)
	entry := table.forges[forgegitlab.Name]

	assert.True(t, entry.Subgroups)
	assert.True(t, entry.HostKey)
	assert.Equal(t, []string{forgegitlab.Tool}, entry.Tools)
	assert.Equal(t, []string{repoKey}, entry.Keys)
	assert.Equal(t, ciPolicy{paths: []string{forgegitlab.CIFile}}, table.ciOf(forgegitlab.Name))
}

func TestAdapters_TheGitlabForgeIsBuiltForTheHostOfTheProject(t *testing.T) {
	t.Parallel()

	table := newAdapters(nil, nil, nil)

	built, err := table.forge(model.Project{Name: "p", Repo: "g/s/p", Forge: forgegitlab.Name, ForgeHost: "git.example.com"})
	require.NoError(t, err)

	cloner, ok := built.(interface{ CloneURL() string })
	require.True(t, ok)
	assert.Equal(t, "https://git.example.com/g/s/p.git", cloner.CloneURL())
}

func TestAdapters_AGitlabProjectOfOneWordIsRefusedAndOneWithUnloadedCredentialsFailsClosed(t *testing.T) {
	t.Parallel()

	table := newAdapters(nil, nil, nil)

	_, err := table.forge(model.Project{Name: "p", Repo: "word", Forge: forgegitlab.Name})
	require.Error(t, err)

	_, err = table.forge(gitlabProject(""))
	require.ErrorIs(t, err, reach.ErrNotLoaded)
}

func TestWriters_TheGlabRunnerRunsAsTheOwnerWhenThereAreNoCredentials(t *testing.T) {
	t.Parallel()

	runner, err := (&writers{}).glabRunner(model.Project{Name: "p"})
	require.NoError(t, err)
	assert.Nil(t, runner.Only, "the owner login keeps the environment of the process")
	assert.Equal(t, forgegitlab.Tool, runner.Binary)
}

func TestWriters_TheGlabRunnerOfAProjectWithCredentialsGetsOnlyItsRoleEnvironment(t *testing.T) {
	t.Parallel()

	roles := &writers{
		byProject: map[string]writerRole{"p": {token: writerToken, configDir: "/role/glab"}},
		env:       map[string]string{"PATH": testPath, "HOME": "/owner", "GITLAB_TOKEN": "owner-token"},
	}

	for host, want := range map[string]string{"": "gitlab.com", "git.example.com": "git.example.com"} {
		runner, err := roles.glabRunner(gitlabProject(host))
		require.NoError(t, err)

		runner.Binary = "env"
		done := runner.Run(t.Context(), nil)

		assert.Contains(t, done.Stdout, "GITLAB_TOKEN="+writerToken+"\n")
		assert.Contains(t, done.Stdout, "GITLAB_HOST="+want+"\n")
		assert.Contains(t, done.Stdout, "GLAB_CONFIG_DIR=/role/glab\n")
		assert.Contains(t, done.Stdout, "NO_PROMPT=1\n")
		assert.NotContains(t, done.Stdout, "owner-token")
	}
}
