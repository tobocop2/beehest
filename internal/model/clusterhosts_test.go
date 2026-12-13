package model_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/model"
)

// ownAndBox is a project whose default builds here, beside a credentialed cluster and a credential-free one, each with its own block.
func ownAndBox() model.Project {
	own, box := &model.HostConfig{DiskFloorGB: 1}, &model.HostConfig{DiskFloorGB: 2, Credentials: model.HostCredentialsNone}

	return model.Project{BuildHost: "local", BuildHosts: []string{"local", "own", "box"}, ClusterHosts: map[string]*model.HostConfig{"own": own, "box": box}}
}

func TestProject_EachClusterReadsItsOwnBlock(t *testing.T) {
	t.Parallel()

	project := ownAndBox()

	assert.Nil(t, project.HostOf("local"), "this machine has no block")
	assert.Equal(t, 1, project.HostOf("own").DiskFloorGB)
	assert.Equal(t, 2, project.HostOf("box").DiskFloorGB)
	assert.Equal(t, []string{"own", "box"}, project.HostedClusters(), "local has no block")
	assert.Equal(t, "box", project.FreeHost(), "the first credential-free cluster")
	assert.True(t, project.IsFree("box"))
	assert.False(t, project.IsFree("own"), "a credentialed block is not free")
	assert.False(t, project.IsFree("local"), "a cluster with no block is not free")
	assert.Nil(t, project.PlacedHosts(), "a gate is not placed across clusters with their own blocks")

	on := project.On("box")
	assert.Equal(t, "box", on.BuildHost)
	assert.Same(t, project.HostOf("box"), on.Host, "a run on the box sees the block of the box")
}

func TestProject_ClustersOfOneSharedBlockReadThatBlock(t *testing.T) {
	t.Parallel()

	shared := &model.HostConfig{Credentials: model.HostCredentialsNone}
	project := model.Project{BuildHost: "gpu", BuildHosts: []string{"gpu", "gpu-b"}, Host: shared}

	assert.Same(t, shared, project.HostOf("gpu-b"))
	assert.Equal(t, []string{"gpu", "gpu-b"}, project.HostedClusters())
	assert.Equal(t, "gpu", project.FreeHost())
	assert.Equal(t, []string{"gpu", "gpu-b"}, project.PlacedHosts(), "a gate may go to any cluster of the shared block")
	assert.Same(t, shared, project.On("gpu-b").Host)
}

func TestProject_AProjectWithNoCredentialFreeBlockHasNoFreeHost(t *testing.T) {
	t.Parallel()

	assert.Empty(t, model.Project{BuildHost: "local"}.FreeHost(), "a local project")
	assert.Empty(t, model.Project{BuildHost: "own", Host: &model.HostConfig{}}.FreeHost(), "a credentialed host")
}
