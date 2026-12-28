package config_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// threeHosts is a project with a list of three build hosts and no host block.
const threeHosts = hostProject + `, build_host = ["big-1", "big-2", "small"]`

func TestConfig_AHostOfTheListHasItsOwnLimits(t *testing.T) {
	t.Parallel()

	project, problems := loadProjectText(t, call(threeHosts+", host = "+sshCall(
		`, gate_slots = 3, slots = {"mutation": 2, "bench": 1}, target_load = 1.5, max_memory_pressure = 40, slot_memory = {"mutation": "4G"}`+
			`, limits = {"small": {"gate_slots": 1, "slots": {"mutation": 0}, "target_load": 0.5}}`)))
	require.Empty(t, problems)

	for _, name := range []string{"big-1", "big-2"} {
		big := project.HostOf(name)
		require.NotNil(t, big, name)
		assert.Equal(t, 3, big.GateSlots, name)
		assert.Equal(t, map[string]int{"mutation": 2, "bench": 1}, big.Slots, name)
		assert.InDelta(t, 1.5, big.TargetLoad, 0, name)
	}

	small := project.HostOf("small")
	require.NotNil(t, small)
	assert.Equal(t, 1, small.GateSlots)
	assert.Equal(t, map[string]int{"mutation": 0}, small.Slots, "a key replaces the whole value of the shared block")
	assert.InDelta(t, 0.5, small.TargetLoad, 0)
	assert.Equal(t, 40, small.MaxMemoryPressure, "a key that limits does not name keeps the shared value")
	assert.Equal(t, map[string]string{"mutation": "4G"}, small.SlotMemory)
	assert.Equal(t, model.HostProvider("ssh"), small.Provider)

	assert.Equal(t, []string{"big-1", "big-2", "small"}, project.PlacedHosts(), "a list with limits still places its gates")
}

func TestConfig_LimitsRefusals(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		text string
		want []string
	}{
		"a name that build_host does not list": {
			text: threeHosts + ", host = " + sshCall(`, limits = {"tiny": {"gate_slots": 1}}`), want: []string{"limits", `"tiny"`, "build_host"},
		},
		"this machine": {
			text: threeHosts + ", host = " + sshCall(`, limits = {"local": {"gate_slots": 1}}`), want: []string{"limits", `"local"`},
		},
		"a key that is no limit": {
			text: threeHosts + ", host = " + sshCall(`, limits = {"small": {"provider": "slurm"}}`), want: []string{"limits", `"small"`, `"provider"`, "gate_slots"},
		},
		"a count that is no count": {
			text: threeHosts + ", host = " + sshCall(`, limits = {"small": {"gate_slots": -1}}`), want: []string{"small", "gate_slots", "-1"},
		},
		"a count that is no number": {
			text: threeHosts + ", host = " + sshCall(`, limits = {"small": {"gate_slots": "many"}}`), want: []string{`the host "small"`, "gate_slots"},
		},
		"limits that are no dict": {
			text: threeHosts + ", host = " + sshCall(`, limits = {"small": 3}`), want: []string{"limits", `"small"`, "want a host name and a dict of limits"},
		},
		"beside one host": {
			text: clusterProject + ", host = " + sshCall(`, limits = {"gpu": {"gate_slots": 1}}`), want: []string{"limits", "build_host"},
		},
		"inside a dict of host blocks": {
			text: hostProject + `, build_host = ["a", "b"], host = {"a": ` + sshCall(`, limits = {"b": {"gate_slots": 1}}`) + `, "b": ` + sshCall("") + "}", want: []string{"limits"},
		},
		"no host takes gates": {
			text: threeHosts + ", host = " + sshCall(`, gate_slots = 0`), want: []string{"each host of build_host has gate_slots = 0, so no gate can run. Raise it on one host"},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, problems := loadProjectText(t, call(tt.text))
			require.NotEmpty(t, problems)

			for _, want := range tt.want {
				assert.Contains(t, fmt.Sprint(problems), want)
			}
		})
	}
}

func TestConfig_TheBlockOfTheProjectHasTheLimitsOfItsFirstHost(t *testing.T) {
	t.Parallel()

	project, problems := loadProjectText(t, call(threeHosts+", host = "+sshCall(`, gate_slots = 3, limits = {"big-1": {"gate_slots": 1}}`)))
	require.Empty(t, problems)

	assert.Equal(t, 1, project.Host.GateSlots)
	assert.Equal(t, 3, project.HostOf("big-2").GateSlots)
}

func TestConfig_AListLoadsWhenOnlyALaterHostTakesGates(t *testing.T) {
	t.Parallel()

	project, problems := loadProjectText(t, call(threeHosts+", host = "+sshCall(`, gate_slots = 0, limits = {"small": {"gate_slots": 2}}`)))
	require.Empty(t, problems)

	assert.Equal(t, "small", project.GateHost())
}
