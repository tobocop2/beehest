package ssh_test

import (
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/link"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/host/sshtest"
	"github.com/tobocop2/beehest/internal/model"
)

// limitConfig returns the config of the tests with the three admission keys that the arguments set.
func limitConfig(pressure int, load float64, memory map[string]string) model.HostConfig {
	cfg := config()
	cfg.MaxMemoryPressure, cfg.TargetLoad, cfg.SlotMemory = pressure, load, memory

	return cfg
}

// submitted starts one job on a new machine and returns the -p properties of its unit, in order.
func submitted(t *testing.T, cfg model.HostConfig, slot model.Slot) []string {
	t.Helper()

	m := sshtest.New(hosttest.Working)
	h, _, _ := newHost(t, m, cfg)

	_, err := h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: "true", Slot: slot})
	require.NoError(t, err)
	require.NotNil(t, m.Units["beehest-n1"])

	var props []string

	args := m.Units["beehest-n1"].Args
	for i, word := range args[:len(args)-4] {
		if word == "-p" {
			props = append(props, args[i+1])
		}
	}

	return props
}

func count(props []string, name string) int {
	n := 0

	for _, p := range props {
		if len(p) > len(name) && p[:len(name)+1] == name+"=" {
			n++
		}
	}

	return n
}

// baseProps returns the five properties that every unit carries, in order.
func baseProps() []string {
	return []string{
		"RuntimeMaxSec=7200", "TimeoutStopSec=30", "WorkingDirectory=" + sshtest.Root + "/work",
		"StandardOutput=append:" + sshtest.Root + "/work/.beehest/beehest-n1.log", "StandardError=inherit",
	}
}

func TestSubmit_CarriesCPUWeightOnlyWhenAKeyIsSet(t *testing.T) {
	t.Parallel()

	slot := model.Slot{Class: "mutation", Count: 1}

	for _, tc := range []struct {
		name string
		cfg  model.HostConfig
		want int
	}{
		{"no key", limitConfig(0, 0, nil), 0},
		{"keys set to zero", limitConfig(0, 0, map[string]string{}), 0},
		{"memory pressure", limitConfig(20, 0, nil), 1},
		{"target load", limitConfig(0, 1.5, nil), 1},
		{"slot memory", limitConfig(0, 0, map[string]string{"gate": "3G"}), 1},
		{"every key", limitConfig(20, 1.5, map[string]string{"gate": "3G"}), 1},
	} {
		assert.Equal(t, tc.want, count(submitted(t, tc.cfg, slot), "CPUWeight"), tc.name)
		assert.Equal(t, tc.want, count(submitted(t, tc.cfg, model.Slot{}), "CPUWeight"), tc.name+", no slot")
	}

	assert.Contains(t, submitted(t, limitConfig(20, 0, nil), slot), "CPUWeight=100")
}

func TestSubmit_CarriesMemoryHighOfTheSlotClass(t *testing.T) {
	t.Parallel()

	cfg := limitConfig(0, 0, map[string]string{"mutation": "4G", "default": "2G", "gate": "3G"})

	for _, tc := range []struct {
		name string
		slot model.Slot
		want string
	}{
		{"a slot class", model.Slot{Class: "mutation", Count: 1}, "MemoryHigh=4G"},
		{"the gate class", model.Slot{Class: "gate", Count: 1}, "MemoryHigh=3G"},
		{"no slot", model.Slot{}, "MemoryHigh=2G"},
		{"a class with no entry", model.Slot{Class: "bench", Count: 1}, ""},
	} {
		props := submitted(t, cfg, tc.slot)

		if tc.want == "" {
			assert.Zero(t, count(props, "MemoryHigh"), tc.name)

			continue
		}

		assert.Equal(t, 1, count(props, "MemoryHigh"), tc.name)
		assert.Contains(t, props, tc.want, tc.name)
		assert.Equal(t, baseProps(), props[:len(baseProps())], tc.name+": the base words keep their place")
	}

	noDefault := limitConfig(0, 0, map[string]string{"mutation": "4G"})

	assert.Zero(t, count(submitted(t, noDefault, model.Slot{}), "MemoryHigh"), "a job with no slot and no default entry")
}

func TestSubmit_NoKeyUnitWordsEqualTheOldWords(t *testing.T) {
	t.Parallel()

	for name, slot := range map[string]model.Slot{"no slot": {}, "a slot": {Class: "mutation", Count: 1}} {
		m := sshtest.New(hosttest.Working)
		h, _, _ := newHost(t, m, limitConfig(0, 0, nil))

		_, err := h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: "echo hi", Slot: slot})
		require.NoError(t, err, name)

		root := sshtest.Root + "/work"
		u := m.Units["beehest-n1"]
		assert.Equal(t, []string{
			"systemd-run", "--user", "--quiet", "--unit=beehest-n1", "--remain-after-exit",
			"-p", "RuntimeMaxSec=7200", "-p", "TimeoutStopSec=30", "-p", "WorkingDirectory=" + root,
			"-p", "StandardOutput=append:" + root + "/.beehest/beehest-n1.log", "-p", "StandardError=inherit",
			"--", "sh", "-c", `eval "$(printf %s ` + base64.StdEncoding.EncodeToString([]byte(u.Command)) + ` | base64 -d)"`,
		}, u.Args, name)
	}
}

func TestUp_RefusesNamingTheKeyWhenTheUserManagerLacksTheControllers(t *testing.T) {
	t.Parallel()

	m := sshtest.New(hosttest.Working)
	m.Controllers = "pids"
	h, _, _ := newHost(t, m, limitConfig(0, 1.5, nil))

	err := h.Up(t.Context())

	require.ErrorIs(t, err, ssh.ErrLimits)
	assert.Contains(t, err.Error(), "host.target_load")
	assert.NotContains(t, err.Error(), "host.slot_memory", "it names the keys that are set")
	assert.False(t, m.Files[sshtest.Root+"/work/.beehest/"], "a refused Up changes nothing")

	control := sshtest.New(hosttest.Working)
	control.Controllers = "pids"
	hostWithNoKey, _, _ := newHost(t, control, config())

	require.NoError(t, hostWithNoKey.Up(t.Context()), "a host with no key needs no controller")
	assert.Zero(t, calledWith(control, "cat"), "a host with no key reads no kernel file")
}

func TestUp_ARefusalNamesEveryKeyThatIsSet(t *testing.T) {
	t.Parallel()

	m := sshtest.New(hosttest.Working)
	m.Controllers = "pids"
	h, _, _ := newHost(t, m, limitConfig(20, 1.5, map[string]string{"gate": "3G"}))

	err := h.Up(t.Context())

	require.ErrorIs(t, err, ssh.ErrLimits)
	assert.Contains(t, err.Error(), "host.max_memory_pressure, host.target_load, host.slot_memory")
}

func TestUp_ARefusalNamesTheControllerThatTheUserManagerLacks(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		controllers string
		noFile      bool
		want        string
		notWant     string
	}{
		{"cpu alone", "cpu", false, "lacks memory", "lacks cpu"},
		{"memory alone", "memory", false, "lacks cpu", "lacks memory"},
		{"cpuset and memory, no cpu", "cpuset memory", false, "lacks cpu", "lacks memory"},
		{"neither", "io pids", false, "lacks cpu and memory", ""},
		{"no controllers file", "", true, sshtest.ControllersFile, "it has"},
	} {
		m := sshtest.New(hosttest.Working)
		m.Controllers, m.NoControllersFile = tc.controllers, tc.noFile
		h, _, _ := newHost(t, m, limitConfig(0, 1.5, nil))

		err := h.Up(t.Context())

		require.ErrorIs(t, err, ssh.ErrLimits, tc.name)
		assert.Contains(t, err.Error(), tc.want, tc.name)
		assert.Contains(t, err.Error(), "host.target_load", tc.name)

		if tc.notWant != "" {
			assert.NotContains(t, err.Error(), tc.notWant, tc.name)
		}
	}

	both := sshtest.New(hosttest.Working)
	both.Controllers = "cpu memory"
	hostWithBoth, _, _ := newHost(t, both, limitConfig(0, 1.5, nil))

	require.NoError(t, hostWithBoth.Up(t.Context()), "a user manager with cpu and memory passes")
}

func TestUp_AHostWithKeysAndTheControllersPasses(t *testing.T) {
	t.Parallel()

	m := sshtest.New(hosttest.Working)
	h, _, _ := newHost(t, m, limitConfig(20, 1.5, map[string]string{"gate": "3G"}))

	require.NoError(t, h.Up(t.Context()))
	assert.Equal(t, 1, calledWith(m, "cat /proc/pressure/memory"))
}

func TestUp_ARefusalOfTheMissingPressureFileNamesMaxMemoryPressure(t *testing.T) {
	t.Parallel()

	m := sshtest.New(hosttest.Working)
	m.NoPressure = true

	withKey, _, _ := newHost(t, m, limitConfig(20, 0, nil))
	err := withKey.Up(t.Context())

	require.ErrorIs(t, err, ssh.ErrLimits)
	assert.Contains(t, err.Error(), "host.max_memory_pressure")

	other := sshtest.New(hosttest.Working)
	other.NoPressure = true
	withLoad, _, _ := newHost(t, other, limitConfig(0, 1.5, map[string]string{"gate": "3G"}))

	require.NoError(t, withLoad.Up(t.Context()), "the pressure file matters only for host.max_memory_pressure")
	assert.Zero(t, calledWith(other, "cat /proc/pressure/memory"))
}

func TestUp_AFailedUserIdReadIsReturned(t *testing.T) {
	t.Parallel()

	m := sshtest.New(hosttest.Working)
	m.Fail = map[string]int{"id -ru": 1}
	h, _, _ := newHost(t, m, limitConfig(0, 1.5, nil))

	err := h.Up(t.Context())

	require.ErrorIs(t, err, link.ErrCommand)
	assert.NotErrorIs(t, err, ssh.ErrLimits)
}

func TestUp_ALinkThatDropsDuringTheControllerReadIsADroppedLinkAndNotARefusal(t *testing.T) {
	t.Parallel()

	m := sshtest.New(hosttest.Working)
	m.DropOn = "cat"
	h, _, _ := newHost(t, m, limitConfig(0, 1.5, nil))

	err := h.Up(t.Context())

	require.ErrorIs(t, err, link.ErrDropped)
	assert.NotErrorIs(t, err, ssh.ErrLimits)
}
