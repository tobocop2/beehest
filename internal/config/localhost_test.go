package config_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
)

const localBlock = `host(disk_floor_gb = 10, disk_wait_minutes = 5, max_run = "2h", slots = {"mutation": 1}, gate_slots = 2)`

func TestLoadFolder_ALocalProjectTakesAHostBlockWithTheKeysOfThisMachine(t *testing.T) {
	t.Parallel()

	project, problems := loadProjectText(t, call(goodProject+", host = "+localBlock))

	require.Empty(t, problems)
	require.NotNil(t, project.Host)
	assert.True(t, project.Host.Local)
	assert.Empty(t, project.Host.Provider, "no adapter serves this machine")
	assert.Equal(t, 10, project.Host.DiskFloorGB)
	assert.Equal(t, 5, project.Host.DiskWaitMinutes)
	assert.Equal(t, map[string]int{"mutation": 1}, project.Host.Slots)
	assert.Equal(t, 2, project.Host.GateSlots)
	assert.Equal(t, 2*time.Hour, project.LocalMaxRun())
	assert.Same(t, project.Host, project.LocalBlock())
	assert.Empty(t, project.HostedClusters(), "this machine is no cluster of a provider")
	assert.Empty(t, project.FreeHost(), "this machine holds the credentials of the owner")
}

func TestLoadFolder_ALocalBlockWithNoMaxRunGetsOneHour(t *testing.T) {
	t.Parallel()

	project, problems := loadProjectText(t, call(goodProject+", host = host(disk_floor_gb = 10)"))

	require.Empty(t, problems)
	assert.Equal(t, time.Hour, project.Host.MaxRun)
	assert.Equal(t, 1, project.Host.GateSlots)

	bare, problems := loadProjectText(t, call(goodProject))

	require.Empty(t, problems)
	assert.Equal(t, time.Hour, bare.LocalMaxRun(), "a project with no block has the same limit")
	assert.Nil(t, bare.LocalBlock())
}

func TestLoadFolder_AKeyThatThisMachineCannotApplyIsRefusedByName(t *testing.T) {
	t.Parallel()

	keys := map[string]string{
		"provider": `"ssh"`, "idle_minutes": "30", "stale_minutes": "5", "bank_budget": `"20s"`, "lost_job_wait": `"1h"`, "private_remote": `"git@h:r"`,
		"lost_after": `"3m"`, "stop_limit": `"4m"`, "credentials": `"none"`, "setup_command": `"make"`, "cleanup_command": `"make clean"`, "max_memory_pressure": "20", "target_load": "0.8",
		"slot_memory": `{"mutation": "1g"}`, "ssh": "ssh()",
	}

	for key, value := range keys {
		t.Run(key, func(t *testing.T) {
			t.Parallel()

			_, problems := loadProjectText(t, call(goodProject+", host = host(disk_floor_gb = 10, "+key+" = "+value+")"))

			require.Len(t, problems, 1)
			require.ErrorContains(t, problems[0], "`host."+key+"` is not allowed for the build host \"local\"")
			require.ErrorContains(t, problems[0], "takes disk_floor_gb, disk_wait_minutes, max_run, slots, gate_slots")
		})
	}
}

func TestLoadFolder_ALocalBlockChecksItsValues(t *testing.T) {
	t.Parallel()

	_, problems := loadProjectText(t, call(goodProject+", host = host(disk_floor_gb = 0)"))

	require.Len(t, problems, 1)
	require.ErrorContains(t, problems[0], "`host.disk_floor_gb` must be above zero")
}

func TestLoadFolder_AHostDictHoldsABlockForThisMachineBesideACluster(t *testing.T) {
	t.Parallel()

	project, problems := loadProjectText(t, call(goodProject+`, build_host = ["local", "box"], host = {"local": `+localBlock+`, "box": `+boxCall+`}`))

	require.Empty(t, problems)
	assert.Equal(t, []string{"box"}, project.HostedClusters())
	assert.Equal(t, "box", project.FreeHost(), "foreign code still builds on the cluster with no credentials")
	require.NotNil(t, project.LocalBlock())
	assert.Equal(t, 2*time.Hour, project.LocalMaxRun())

	count, found := config.SlotCount(map[string]config.Project{"p": project}, config.LocalHost, model.GateClass)
	assert.True(t, found)
	assert.Equal(t, 2, count)
}

func TestConfigValidate_TwoLocalProjectsWithDifferentCountsForAClassAreRefused(t *testing.T) {
	t.Parallel()

	one, problems := loadProjectText(t, call(goodProject+", host = "+localBlock))
	require.Empty(t, problems)

	two, problems := loadProjectText(t, call(goodProject+", host = "+strings.Replace(localBlock, `"mutation": 1`, `"mutation": 3`, 1)))
	require.Empty(t, problems)

	cfg := config.DefaultConfig()
	cfg.Projects = map[string]config.Project{"one": one, "two": two}

	found := cfg.Validate()

	require.Len(t, found, 1)
	require.ErrorContains(t, found[0], `projects one and two both use host local and give a different count for the slot class "mutation": 1 and 3`)
}
