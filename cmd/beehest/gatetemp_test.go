package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// tempDisk is a disk whose work folders and temporary folder have the given free space. oneDisk says that they are all on one file system.
func tempDisk(t *testing.T, workGB, tempGB uint64, oneDisk bool) localDisk {
	t.Helper()

	d := diskWith(t, workGB, workGB)
	d.temp = t.TempDir()
	d.sameDisk = func(string, string) bool { return oneDisk }

	folders, temp := d.free, d.temp
	d.free = func(ctx context.Context, folder string) (uint64, error) {
		if folder == temp {
			return tempGB * diskGB, nil
		}

		return folders(ctx, folder)
	}

	return d
}

func TestLocalDisk_ALowTemporaryFolderStopsAStartAndSaysSo(t *testing.T) {
	t.Parallel()

	err := tempDisk(t, 60, 1, false).check(t.Context(), "p")

	require.ErrorIs(t, err, host.ErrTempLow)
	require.ErrorIs(t, err, host.ErrDiskLow)
	require.ErrorContains(t, err, "1 GB free")

	require.NoError(t, tempDisk(t, 60, 60, false).check(t.Context(), "p"))
	require.NoError(t, tempDisk(t, 60, 1, false).check(t.Context(), "bare"), "a project with no floor")

	err = tempDisk(t, 1, 1, false).check(t.Context(), "p")
	require.ErrorIs(t, err, host.ErrDiskLow)
	require.NotErrorIs(t, err, host.ErrTempLow, "a low work folder is reported first, as before")
}

func TestLocalDisk_ALowTemporaryFolderAfterAGateCountsOnlyOnAFileSystemOfItsOwn(t *testing.T) {
	t.Parallel()

	require.ErrorIs(t, tempDisk(t, 60, 1, false).tempFull(t.Context(), "p"), host.ErrTempLow)
	require.ErrorIs(t, tempDisk(t, 1, 1, false).tempFull(t.Context(), "p"), host.ErrTempLow)
	require.NoError(t, tempDisk(t, 60, 1, true).tempFull(t.Context(), "p"), "one file system")
	require.NoError(t, tempDisk(t, 60, 60, false).tempFull(t.Context(), "p"))
	require.NoError(t, tempDisk(t, 60, 1, false).tempFull(t.Context(), "bare"))
	require.NoError(t, lowDisk(t).tempFull(t.Context(), "p"), "no temporary folder to check")
}

func TestLocalDisk_AReadThatFailsAfterAGateLeavesTheGateFailed(t *testing.T) {
	t.Parallel()

	d := tempDisk(t, 60, 1, false)
	d.free = func(context.Context, string) (uint64, error) { return 0, errors.New("df: no answer") }

	require.NoError(t, d.tempFull(t.Context(), "p"))
	require.ErrorIs(t, d.check(t.Context(), "p"), host.ErrDiskRead, "a start is refused as before")
}

func TestLocalDisk_AProjectThatWaitsForDiskSpaceDoesNotWaitAfterAGate(t *testing.T) {
	t.Parallel()

	d := tempDisk(t, 60, 1, false)
	d.projects["p"].Host.DiskWaitMinutes = 60

	start := time.Now()

	require.ErrorIs(t, d.tempFull(t.Context(), "p"), host.ErrTempLow)
	assert.Less(t, time.Since(start), time.Minute)
}

func TestSameDisk_TwoFoldersOfOneFileSystemAndAFolderThatCannotBeReadCountAsOne(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	assert.True(t, sameDisk(dir, t.TempDir()))
	assert.True(t, sameDisk(dir+"/missing", dir))
	assert.True(t, sameDisk(dir, dir+"/missing"))
	// /dev is a file system of its own on Linux and on macOS.
	assert.False(t, sameDisk("/dev", dir))
}

func TestProjectGate_AFailedGateOnAFullTemporaryFolderHasNoResult(t *testing.T) {
	t.Parallel()

	box, fake, from := programBox(t, "/srv/source")
	full := tempDisk(t, 60, 1, false)

	for name, sandboxed := range map[string]bool{"sandbox": true, "no sandbox": false} {
		for run, gateOf := range map[string]func(g projectGate, code string) (string, int){
			"command": func(g projectGate, code string) (string, int) { return g.shellFor("p")(t.Context(), from, code) },
			"program": func(g projectGate, code string) (string, int) {
				return g.programShellFor("p")(t.Context(), from, t.TempDir(), code)
			},
		} {
			gate := projectGate{projects: box.Projects, programs: program.Programs{Local: gateRunner(&gateCalls{}, model.CommandResult{ExitCode: 2}, model.CommandResult{ExitCode: 2})}, tempFull: full.tempFull}
			if sandboxed {
				gate.sandbox = box
				fake.code = 2
			}

			out, code := gateOf(gate, "false")

			assert.Equal(t, model.ExitDiskFull, code, "%s %s: %s", name, run, out)
			assert.Contains(t, out, "problem of the machine", "%s %s", name, run)
		}
	}
}

func TestProjectGate_AGateKeepsItsCodeWhenItPassesOrTheTemporaryFolderHasRoom(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		code int
		temp uint64
	}{"passed on a full folder": {0, 1}, "failed with room": {2, 60}} {
		g := projectGate{tempFull: tempDisk(t, 60, tc.temp, false).tempFull}

		out, code := g.judge(t.Context(), "p", "ran\n", tc.code)

		assert.Equal(t, tc.code, code, name)
		assert.Equal(t, "ran\n", out, name)
	}
}

func TestProjectGate_ASandboxedGateThatDoesNotStartForALowTemporaryFolderHasNoResult(t *testing.T) {
	t.Parallel()

	box, _, from := programBox(t, "/srv/source")
	low := tempDisk(t, 60, 1, false)
	gate := projectGate{projects: box.Projects, programs: program.Programs{Disk: low.check}, sandbox: box}

	_, code := gate.shellFor("p")(t.Context(), from, "true")
	assert.Equal(t, model.ExitDiskFull, code)

	_, code = gate.programShellFor("p")(t.Context(), from, t.TempDir(), "true")
	assert.Equal(t, model.ExitDiskFull, code)

	gate.programs.Disk = lowDisk(t).check
	_, code = gate.shellFor("p")(t.Context(), from, "true")
	assert.Equal(t, 1, code, "a low work folder refuses as before")
}

func TestProjectGate_AGreenCommandWithARedReportOnAFullTemporaryFolderHasNoResult(t *testing.T) {
	t.Parallel()

	red := `<testsuite tests="1" failures="1"><testcase name="a"><failure message="x"/></testcase></testsuite>`

	for name, full := range map[string]bool{"full": true, "room": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			projects := localProject()
			found := projects["p"]
			found.TestReport = "r.xml"
			projects["p"] = found

			answer := gateRunner(&gateCalls{}, model.CommandResult{Stdout: "abc123\n"}, model.CommandResult{Stdout: "ok"})
			local := func(project, binary, where string, limit time.Duration) proc.Runner {
				if binary != "git" {
					writeReport(t, dir, "r.xml", red)
				}

				return answer(project, binary, where, limit)
			}
			g := projectGate{projects: projects, programs: program.Programs{Trees: treeAt(dir), Local: local}}

			if full {
				g.tempFull = tempDisk(t, 60, 1, false).tempFull
			}

			got, err := g.Run(t.Context(), "p", "1", "", flow.GateJob{})

			require.NoError(t, err)
			assert.False(t, got.Passed)
			require.Len(t, got.Steps, 1)

			if full {
				assert.Equal(t, "unknown", got.Steps[0].Status, got.Report)
				assert.Contains(t, got.Report, "problem of the machine")

				return
			}

			assert.Equal(t, "fail", got.Steps[0].Status, got.Report)
		})
	}
}

func TestProjectGate_AGateWithNoSandboxThatDoesNotStartForALowTemporaryFolderHasNoResult(t *testing.T) {
	t.Parallel()

	g := projectGate{programs: program.Programs{Disk: tempDisk(t, 60, 1, false).check}}

	for name, run := range map[string]func() (string, int){
		"command": func() (string, int) { return g.shellFor("p")(t.Context(), t.TempDir(), "true") },
		"program": func() (string, int) { return g.programShellFor("p")(t.Context(), t.TempDir(), t.TempDir(), "true") },
	} {
		out, code := run()

		assert.Equal(t, model.ExitDiskFull, code, "%s: %s", name, out)
		assert.Contains(t, out, "set TMPDIR", name)
	}
}
