package config_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
)

// boxCall is a host block of a credential-free machine.
const boxCall = `host(provider = "ssh", disk_floor_gb = 20, credentials = "none")`

func TestLoadFolder_AHostDictGivesEachClusterItsOwnBlock(t *testing.T) {
	t.Parallel()

	project, problems := loadProjectText(t, call(goodProject+`, build_host = ["own", "box"], host = {"own": `+sshCall("")+`, "box": `+boxCall+`}`))

	require.Empty(t, problems)
	assert.Equal(t, "own", project.BuildHost)
	assert.Equal(t, []string{"own", "box"}, project.BuildHosts)
	require.NotNil(t, project.Host, "the block of the default is the host block of the project")
	assert.Equal(t, 50, project.Host.DiskFloorGB, "the default gets its own block")
	assert.Equal(t, 20, project.HostOf("box").DiskFloorGB, "the box gets its own block")
	assert.Equal(t, model.HostCredentialsNone, project.HostOf("box").Credentials)
	assert.Empty(t, project.HostOf("own").Credentials, "the block of one cluster does not leak to another")
	assert.Equal(t, "box", project.FreeHost())
	assert.Empty(t, project.PlacedHosts(), "a gate is never placed across clusters with their own blocks")
}

func TestLoadFolder_AHostDictLetsLocalSitBesideACluster(t *testing.T) {
	t.Parallel()

	project, problems := loadProjectText(t, call(goodProject+`, build_host = ["local", "box"], host = {"box": `+boxCall+`}`))

	require.Empty(t, problems)
	assert.Equal(t, config.LocalHost, project.BuildHost, "an own run builds on this machine")
	assert.Nil(t, project.Host, "this machine has no host block")
	assert.Equal(t, []string{"box"}, project.HostedClusters())
	assert.Equal(t, "box", project.FreeHost())
}

func TestLoadFolder_HostDictRefusals(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, text, words string
	}{
		{"a_key_build_host_does_not_list", call(goodProject + `, build_host = ["local", "box"], host = {"other": ` + boxCall + `}`), "the `host` dict has a block for `other`, which `build_host` does not list"},
		{"a_key_for_local", call(goodProject + `, build_host = ["local", "box"], host = {"local": ` + boxCall + `, "box": ` + boxCall + `}`), "`host.provider` is not allowed for the build host \"local\""},
		{"a_key_for_local_that_build_host_does_not_list", call(goodProject + `, build_host = ["box"], host = {"local": host(disk_floor_gb = 1), "box": ` + boxCall + `}`), "the `host` dict has a block for `local`, which `build_host` does not list"},
		{"a_cluster_with_no_key", call(goodProject + `, build_host = ["own", "box"], host = {"box": ` + boxCall + `}`), "`build_host` lists `own`, and the `host` dict has no block for it"},
		{"a_key_that_is_no_text", call(goodProject + `, build_host = ["box"], host = {1: ` + boxCall + `}`), "got a key of type int, want the name of a cluster"},
		{"a_value_that_is_no_block", call(goodProject + `, build_host = ["box"], host = {"box": 3}`), `cluster "box": got int, want host(...)`},
		{"a_bad_block", call(goodProject + `, build_host = ["box"], host = {"box": host(provider = "nope", disk_floor_gb = 20)}`), "host.provider"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			_, problems := loadProjectText(t, test.text)

			require.NotEmpty(t, problems)
			require.ErrorContains(t, problems[0], test.words)
		})
	}
}

func TestLoadFolder_SlotCountsReadTheBlockOfEachCluster(t *testing.T) {
	t.Parallel()

	project, problems := loadProjectText(t, call(goodProject+`, build_host = ["local", "box"], host = {"box": host(provider = "ssh", disk_floor_gb = 20, slots = {"mutation": 2})}`))
	require.Empty(t, problems)

	projects := map[string]config.Project{"p": project}

	count, found := config.SlotCount(projects, "box", "mutation")
	assert.True(t, found, "the class of the block of the box is found")
	assert.Equal(t, 2, count)

	_, found = config.SlotCount(projects, "", "mutation")
	assert.False(t, found, "the default, local, has no block and no slot")
}
