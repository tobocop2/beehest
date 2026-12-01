package config_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
)

func TestLoadFolder_SSHHostTakesTheThreeAdmissionKeys(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		keys string
		want func(*model.HostConfig)
	}{
		{"pressure_zero_is_off", ", max_memory_pressure = 0", func(*model.HostConfig) {}},
		{"pressure_twenty", ", max_memory_pressure = 20", func(h *model.HostConfig) { h.MaxMemoryPressure = 20 }},
		{"pressure_hundred", ", max_memory_pressure = 100", func(h *model.HostConfig) { h.MaxMemoryPressure = 100 }},
		{"load_zero_is_off", ", target_load = 0", func(*model.HostConfig) {}},
		{"load_float", ", target_load = 1.5", func(h *model.HostConfig) { h.TargetLoad = 1.5 }},
		{"load_int", ", target_load = 2", func(h *model.HostConfig) { h.TargetLoad = 2 }},
		{"load_at_the_bound", ", target_load = 1000", func(h *model.HostConfig) { h.TargetLoad = model.MaxTargetLoad }},
		{"memory_of_a_slot_class", `, slots = {"mutation": 2}, slot_memory = {"mutation": "4G"}`, func(h *model.HostConfig) {
			h.Slots, h.SlotMemory = map[string]int{"mutation": 2}, map[string]string{"mutation": "4G"}
		}},
		{"memory_of_the_default_class", `, slot_memory = {"default": "2G"}`, func(h *model.HostConfig) { h.SlotMemory = map[string]string{"default": "2G"} }},
		{"memory_of_the_gate_class", `, slot_memory = {"gate": "3T"}`, func(h *model.HostConfig) { h.SlotMemory = map[string]string{"gate": "3T"} }},
		{"memory_in_bytes_and_each_unit", `, slot_memory = {"default": "512", "gate": "64K"}`, func(h *model.HostConfig) {
			h.SlotMemory = map[string]string{"default": "512", "gate": "64K"}
		}},
		{"memory_that_fills_sixty_four_bits", `, slot_memory = {"default": "17179869183G"}`, func(h *model.HostConfig) {
			h.SlotMemory = map[string]string{"default": "17179869183G"}
		}},
		{"memory_at_the_bound_in_bytes", `, slot_memory = {"default": "18446744073709551615"}`, func(h *model.HostConfig) {
			h.SlotMemory = map[string]string{"default": "18446744073709551615"}
		}},
		{"memory_at_the_bound_in_kilobytes", `, slot_memory = {"default": "18014398509481983K"}`, func(h *model.HostConfig) {
			h.SlotMemory = map[string]string{"default": "18014398509481983K"}
		}},
		{"memory_at_the_bound_in_megabytes", `, slot_memory = {"default": "17592186044415M"}`, func(h *model.HostConfig) {
			h.SlotMemory = map[string]string{"default": "17592186044415M"}
		}},
		{"memory_at_the_bound_in_terabytes", `, slot_memory = {"default": "16777215T"}`, func(h *model.HostConfig) {
			h.SlotMemory = map[string]string{"default": "16777215T"}
		}},
		{"an_empty_memory_dict_holds_none", ", slot_memory = {}", func(*model.HostConfig) {}},
		{"all_three", `, slots = {"mutation": 2}, max_memory_pressure = 20, target_load = 1.5, slot_memory = {"mutation": "4G", "default": "2G", "gate": "3G"}`, func(h *model.HostConfig) {
			h.Slots, h.MaxMemoryPressure, h.TargetLoad = map[string]int{"mutation": 2}, 20, 1.5
			h.SlotMemory = map[string]string{"mutation": "4G", "default": "2G", "gate": "3G"}
		}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			project, problems := loadProjectText(t, call(clusterProject+", host = "+sshCall(tc.keys)))
			require.Empty(t, problems)

			want := &model.HostConfig{Provider: "ssh", StaleMinutes: 20, MaxRun: 24 * time.Hour, BankBudget: 20 * time.Second, LostJobWait: time.Hour, LostAfter: 5 * time.Minute, StopLimit: 5 * time.Minute, DiskFloorGB: 50, GateSlots: 1}
			tc.want(want)
			require.Equal(t, want, project.Host)
		})
	}
}

func TestLoadFolder_AdmissionKeysRefuseABadValueAndNameTheKey(t *testing.T) {
	t.Parallel()

	const slots = `, slots = {"mutation": 2}`

	tests := []struct {
		name  string
		keys  string
		words string
	}{
		{"pressure_over_a_hundred", ", max_memory_pressure = 101", "`host.max_memory_pressure` must be a whole number from 0 to 100; got 101"},
		{"pressure_negative", ", max_memory_pressure = -1", "`host.max_memory_pressure` must be a whole number from 0 to 100; got -1"},
		{"pressure_huge", ", max_memory_pressure = 99999999999999999999", "`host.max_memory_pressure` must be a whole number from 0 to 100"},
		{"pressure_text", `, max_memory_pressure = "x"`, "`host.max_memory_pressure`: got string, want a whole number"},
		{"pressure_float", ", max_memory_pressure = 20.5", "`host.max_memory_pressure`: got float, want a whole number"},
		{"load_negative", ", target_load = -1", "`host.target_load` must be a number from 0 to 1000; got -1"},
		{"load_over_the_bound", ", target_load = 1001", "`host.target_load` must be a number from 0 to 1000; got 1001"},
		{"load_not_a_number", `, target_load = float("nan")`, "`host.target_load` must be a number from 0 to 1000; got NaN"},
		{"load_text", `, target_load = "x"`, "`host.target_load`: got string, want a number"},
		{"memory_unknown_class", slots + `, slot_memory = {"nope": "4G"}`, "`host.slot_memory` has the class \"nope\", which `host.slots` does not name"},
		{"memory_class_of_no_slots_block", `, slot_memory = {"mutation": "4G"}`, "`host.slot_memory` has the class \"mutation\""},
		{"memory_gb", slots + `, slot_memory = {"mutation": "4GB"}`, "`host.slot_memory` class \"mutation\" must be a whole number above zero with an optional K, M, G or T"},
		{"memory_percent", slots + `, slot_memory = {"mutation": "50%"}`, "`host.slot_memory` class \"mutation\" must be a whole number above zero"},
		{"memory_lower_case_unit", slots + `, slot_memory = {"mutation": "4g"}`, "`host.slot_memory` class \"mutation\" must be a whole number above zero"},
		{"memory_zero", slots + `, slot_memory = {"mutation": "0G"}`, "`host.slot_memory` class \"mutation\" must be a whole number above zero"},
		{"memory_empty", slots + `, slot_memory = {"mutation": ""}`, "`host.slot_memory` class \"mutation\" must be a whole number above zero"},
		{"memory_past_sixty_four_bits", slots + `, slot_memory = {"mutation": "17179869184G"}`, "`host.slot_memory` class \"mutation\" must be a whole number above zero"},
		{"memory_one_past_the_bound_in_bytes", slots + `, slot_memory = {"mutation": "18446744073709551616"}`, "`host.slot_memory` class \"mutation\" must be a whole number above zero"},
		{"memory_one_past_the_bound_in_kilobytes", slots + `, slot_memory = {"mutation": "18014398509481984K"}`, "`host.slot_memory` class \"mutation\" must be a whole number above zero"},
		{"memory_one_past_the_bound_in_megabytes", slots + `, slot_memory = {"mutation": "17592186044416M"}`, "`host.slot_memory` class \"mutation\" must be a whole number above zero"},
		{"memory_one_past_the_bound_in_terabytes", slots + `, slot_memory = {"mutation": "16777216T"}`, "`host.slot_memory` class \"mutation\" must be a whole number above zero"},
		{"memory_digits_past_sixty_four_bits", slots + `, slot_memory = {"mutation": "99999999999999999999"}`, "`host.slot_memory` class \"mutation\" must be a whole number above zero"},
		{"memory_a_string", `, slot_memory = "4G"`, "`host.slot_memory`: got string, want a dict of class names to sizes"},
		{"memory_a_number_as_size", slots + `, slot_memory = {"mutation": 4}`, "`host.slot_memory` holds"},
		{"memory_a_number_as_class", `, slot_memory = {1: "4G"}`, "`host.slot_memory` holds"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, problems := loadProjectText(t, call(clusterProject+", host = "+sshCall(tc.keys)))

			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], config.ErrRefused)
			require.ErrorContains(t, problems[0], tc.words)
		})
	}
}

func TestLoadFolder_SlurmAndSkypilotRefuseTheAdmissionKeys(t *testing.T) {
	t.Parallel()

	keys := []struct{ name, value string }{
		{"max_memory_pressure", "20"},
		{"max_memory_pressure", "0"},
		{"target_load", "1.5"},
		{"slot_memory", `{"default": "2G"}`},
	}

	for _, provider := range []string{"slurm", "skypilot"} {
		for _, key := range keys {
			host := fmt.Sprintf(`host(provider = %q, disk_floor_gb = 50, %s = %s)`, provider, key.name, key.value)
			_, problems := loadProjectText(t, call(clusterProject+", host = "+host))

			require.Len(t, problems, 1, provider+" "+key.name+" "+key.value)
			require.ErrorIs(t, problems[0], config.ErrRefused, provider+" "+key.name)
			require.ErrorContains(t, problems[0], "`host."+key.name+"` is not allowed for provider \""+provider+"\"", provider+" "+key.name)
			require.ErrorContains(t, problems[0], "only the providers ssh take it", provider+" "+key.name)
		}
	}
}

func TestLoadFolder_ANoKeyHostConfigIsUnchanged(t *testing.T) {
	t.Parallel()

	for _, text := range []string{sshCall(""), `host(provider = "slurm", disk_floor_gb = 50)`, hostCall("")} {
		project, problems := loadProjectText(t, call(clusterProject+", host = "+text))
		require.Empty(t, problems, text)

		require.Zero(t, project.Host.MaxMemoryPressure, text)
		require.Zero(t, project.Host.TargetLoad, text)
		require.Nil(t, project.Host.SlotMemory, text)
		require.Empty(t, project.Host.AdmissionText(), text)
	}
}
