package main

import (
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
)

func TestSkyRunners_ALaunchKeepsTheEndOfALongLogAndFailsNoCallForIt(t *testing.T) {
	t.Parallel()

	sky, launch := skyRunners(model.HostConfig{SetupCommand: "make deps", MaxRun: time.Hour}, time.Minute)

	assert.Equal(t, model.OutputLimit, launch.KeepEnd)
	assert.Equal(t, time.Hour+time.Minute, launch.Timeout)
	assert.Zero(t, sky.KeepEnd, "a sky call that beehest reads is whole, or it fails")
	assert.Equal(t, time.Minute, sky.Timeout)
}

func TestProjectGate_AGateAndAGateJobOverTheLimitWithNoSandboxKeepTheirExitCode(t *testing.T) {
	t.Parallel()

	gate := projectGate{projects: localProject(), programs: program.Programs{Local: program.LocalRunner(nil, gitexec.Repositories{}, nil)}, timeout: time.Minute}

	for _, code := range []int{0, 3} {
		command := "head -c 17000000 /dev/zero; exit " + strconv.Itoa(code)

		_, got := gate.shellFor("p")(t.Context(), t.TempDir(), command)
		assert.Equal(t, code, got, "the project gate")

		_, got = gate.programShellFor("p")(t.Context(), t.TempDir(), t.TempDir(), command)
		assert.Equal(t, code, got, "the job of a gate_program")
	}
}
