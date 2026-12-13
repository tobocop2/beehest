package program

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

// localAndBox is a project that builds here by default, beside the cluster box that has its own credential-free block.
func localAndBox() config.Project {
	box := &model.HostConfig{Provider: "fake", Credentials: model.HostCredentialsNone}

	return config.Project{Project: model.Project{
		Name: "h", BuildHost: config.LocalHost, BuildHosts: []string{config.LocalHost, "box"}, ClusterHosts: map[string]*model.HostConfig{"box": box},
	}}
}

func TestBuildHostOf_GivesTheAdapterTheBlockOfTheChosenCluster(t *testing.T) {
	t.Parallel()

	cfg := config.Config{Projects: map[string]config.Project{"h": localAndBox()}}

	var got model.Project

	build := func(project model.Project) (host.Host, error) {
		got = project

		return &fakeHost{}, nil
	}

	_, err := BuildHostOf(cfg, build, "h", "box")
	require.NoError(t, err)
	assert.Equal(t, "box", got.BuildHost)
	require.NotNil(t, got.Host, "the adapter gets the block of the box")
	assert.Equal(t, model.HostCredentialsNone, got.Host.Credentials)

	_, err = BuildHostOf(cfg, build, "h", "")
	require.ErrorIs(t, err, ErrNoHost, "the default, local, has no host")
}

func TestNoneHostsOf_PassesAProjectWithOneCredentialFreeClusterBesideOthers(t *testing.T) {
	t.Parallel()

	cfg := config.Config{Projects: map[string]config.Project{"h": localAndBox()}}

	checked := 0
	err := NoneHostsOf(cfg, func(context.Context, model.Project) error { checked++; return nil })(t.Context(), "h")

	require.NoError(t, err, "the box is credential-free, so a foreign item may run")
	assert.Equal(t, 1, checked, "the credential check runs")
}
