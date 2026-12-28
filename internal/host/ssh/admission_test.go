package ssh_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/sshtest"
	"github.com/tobocop2/beehest/internal/model"
)

// jobScript starts one job on a new machine and returns the job script that the unit runs.
func jobScript(t *testing.T, cfg model.HostConfig, slot model.Slot) string {
	t.Helper()

	m := sshtest.New(hosttest.Working)
	h, _, _ := newHost(t, m, cfg)

	_, err := h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: "true", Slot: slot})
	require.NoError(t, err)
	require.NotNil(t, m.Units["beehest-n1"])

	return m.Units["beehest-n1"].Command
}

func TestSubmit_ASlottedJobWaitsOnTheKernelFiguresOfTheKeysThatAreSet(t *testing.T) {
	t.Parallel()

	slot := model.Slot{Class: "mutation", Count: 1}

	for _, tc := range []struct {
		name             string
		cfg              model.HostConfig
		pressure, loadav bool
	}{
		{"no key", limitConfig(0, 0, nil), false, false},
		{"memory pressure", limitConfig(20, 0, nil), true, false},
		{"target load", limitConfig(0, 1.5, nil), false, true},
		{"both keys", limitConfig(20, 1.5, nil), true, true},
		{"slot memory only", limitConfig(0, 0, map[string]string{"mutation": "4G"}), false, false},
	} {
		script := jobScript(t, tc.cfg, slot)

		assert.Equal(t, tc.pressure, strings.Contains(script, "/proc/pressure/memory"), tc.name+": pressure file")
		assert.Equal(t, tc.loadav, strings.Contains(script, "/proc/loadavg"), tc.name+": load file")
	}
}

func TestSubmit_AJobWithNoSlotNeverWaitsOnTheKernelFigures(t *testing.T) {
	t.Parallel()

	script := jobScript(t, limitConfig(20, 1.5, nil), model.Slot{})

	assert.NotContains(t, script, "/proc/")
}
