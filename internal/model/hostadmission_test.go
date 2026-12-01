package model_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestHostConfig_AdmissionTextListsEachKeyThatIsOnAndNoKeyThatIsOff(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		host model.HostConfig
		want string
	}{
		"no key":        {model.HostConfig{}, ""},
		"pressure only": {model.HostConfig{MaxMemoryPressure: 20}, "max_memory_pressure = 20"},
		"load only":     {model.HostConfig{TargetLoad: 1.5}, "target_load = 1.5"},
		"memory only":   {model.HostConfig{SlotMemory: map[string]string{"mutation": "4G", "default": "2G"}}, `slot_memory = {"default": "2G", "mutation": "4G"}`},
		"all three": {
			model.HostConfig{MaxMemoryPressure: 20, TargetLoad: 2, SlotMemory: map[string]string{"gate": "3G"}},
			`max_memory_pressure = 20, target_load = 2, slot_memory = {"gate": "3G"}`,
		},
	}

	for name, tc := range tests {
		require.Equal(t, tc.want, tc.host.AdmissionText(), name)
	}
}
