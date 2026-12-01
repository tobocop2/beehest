package main

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
)

func TestHostAdmission_TheRegistryLetsAnSSHHostTakeTheThreeKeysAndRefusesThemOnSlurmAndSkyPilot(t *testing.T) {
	t.Parallel()

	keys := []string{"max_memory_pressure = 20", "target_load = 1.5", `slot_memory = {"default": "2G"}`}

	for _, key := range keys {
		project, problems := loadHostProject(t, hostProjectTail+`, host = host(provider = "ssh", disk_floor_gb = 50, `+key+`)`)

		require.Empty(t, problems, "ssh "+key)
		require.NotEmpty(t, project.Host.AdmissionText(), "ssh "+key)
	}

	for _, provider := range []string{"slurm", "skypilot"} {
		for _, key := range keys {
			_, problems := loadHostProject(t, hostProjectTail+`, host = host(provider = "`+provider+`", disk_floor_gb = 50, `+key+`)`)

			require.Len(t, problems, 1, provider+" "+key)
			require.ErrorIs(t, problems[0], config.ErrRefused, provider+" "+key)
			require.ErrorContains(t, problems[0], "only the providers ssh take it", provider+" "+key)
		}
	}
}
