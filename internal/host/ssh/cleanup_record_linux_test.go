package ssh_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
)

// between replaces systemd-run with one that first does the step, so the step falls between the check of an engine and the lock of the unit.
func between(t *testing.T, tools cleanupTools, step string) {
	t.Helper()

	inner := t.TempDir()
	require.NoError(t, os.Rename(filepath.Join(tools.folder, "systemd-run"), filepath.Join(inner, "systemd-run")))
	writeFake(t, tools.folder, "systemd-run", step+"\nexec "+inner+`/systemd-run "$@"`)
}

func TestCleanup_ADrainBetweenTheCheckAndTheLockStopsTheCommand(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	tools := newCleanupTools(t)
	between(t, tools, "touch "+tools.root+"/.beehest/drain")

	run, err := tools.host(t, "touch "+tools.root+"/ran").Cleanup(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 1, tools.starts(t))
	assert.Equal(t, model.CleanupDrained, run.State)
	assert.False(t, exists(filepath.Join(tools.root, "ran")))
}

// During the probe of the whole host, a run of the cleanup can take the lock, write its start, or end.
func TestReadLoad_ARunThatStartsOrEndsDuringTheProbeLeavesNoFalseRecord(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	flock, err := exec.LookPath("flock")
	require.NoError(t, err)

	started := time.Now().Unix() - 5

	for name, tc := range map[string]struct {
		before, during string
		want           model.CleanupState
	}{
		"a run starts": {"", fmt.Sprintf("printf %%s %d > ", started), ""},
		"a run ends":   {strconv.FormatInt(started, 10), fmt.Sprintf("echo ' %d 3' >> ", started+1), model.CleanupEnded},
	} {
		tools := newCleanupTools(t)
		record := filepath.Join(tools.runtime, "beehest-cleanup")

		if tc.before != "" {
			tools.record(t, tc.before)
		}

		require.NoError(t, os.Mkdir(filepath.Join(tools.root, ".beehest", "slots"), 0o700))
		tools.state(t, filepath.Join("slots", ".host.lock"), "")
		// The step runs once, after the probe, as the run of another engine does.
		writeFake(t, tools.folder, "flock", flock+` "$@"; rc=$?; test -e "`+tools.folder+`/done" || { `+tc.during+record+`; : > "`+tools.folder+`/done"; }; exit $rc`)

		load, err := tools.host(t, "true").ReadLoad(t.Context())
		require.NoError(t, err, name)
		assert.Equal(t, tc.want, load.Cleanup.State, name)
	}
}

func TestCleanup_AMarkThatCannotBeChangedIsNoRunningJobInEachShell(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	if os.Geteuid() == 0 {
		t.Skip("root writes every file")
	}

	for _, shell := range hostShells {
		for name, tc := range map[string]struct {
			folder os.FileMode
			want   model.CleanupState
		}{
			"the folder takes no write":    {0o500, model.CleanupUnrecorded},
			"only the mark takes no write": {0o700, model.CleanupEnded},
		} {
			t.Run(shell+" "+name, func(t *testing.T) {
				t.Parallel()

				tools := newCleanupTools(t)
				sh, err := exec.LookPath(shell)
				if err != nil {
					t.Skip(shell + " is not on PATH")
				}

				require.NoError(t, os.Symlink(sh, filepath.Join(tools.folder, "sh")))
				require.NoError(t, os.WriteFile(filepath.Join(tools.runtime, "beehest-cleanup.held"), []byte("held\n"), 0o400))
				require.NoError(t, exectest.ChmodFolder(tools.runtime, tc.folder))
				t.Cleanup(func() { assert.NoError(t, exectest.ChmodFolder(tools.runtime, 0o700)) })

				run, err := tools.host(t, "true").Cleanup(t.Context())
				require.NoError(t, err)
				assert.Equal(t, tc.want, run.State)
			})
		}
	}
}

func TestReadLoad_ARunDatedAfterTheClockOfTheHostSaysSo(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	later := time.Now().Unix() + 3600

	for name, tc := range map[string]struct {
		record string
		ahead  bool
	}{
		"an end after now":  {fmt.Sprintf("%d %d 0", later-60, later), true},
		"a start after now": {strconv.FormatInt(later, 10), true},
		"an end before now": {"1000000100 1000000200 0", false},
	} {
		tools := newCleanupTools(t)
		tools.record(t, tc.record+"\n")

		load, err := tools.host(t, "true").ReadLoad(t.Context())
		require.NoError(t, err, name)
		assert.Equal(t, tc.ahead, load.Cleanup.Ahead, name)
		assert.False(t, load.Cleanup.Recent, name)
	}
}

func TestCleanup_ARunOfAnotherEngineBetweenTheCheckAndTheLockIsTheAnswer(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	tools := newCleanupTools(t)
	between(t, tools, `echo "$(date +%s) $(date +%s) 5" > `+tools.runtime+"/beehest-cleanup")

	run, err := tools.host(t, "touch "+tools.root+"/ran").Cleanup(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 1, tools.starts(t))
	assert.Equal(t, model.CleanupEnded, run.State)
	assert.Equal(t, 5, run.Exit)
	assert.False(t, exists(filepath.Join(tools.root, "ran")))
}

func TestCleanup_ARecordThatCannotBeKeptRunsNoCommand(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	missing, blocked := newCleanupTools(t), newCleanupTools(t)
	missing.runtime = filepath.Join(missing.runtime, "missing")

	// A folder in the place of the record takes no write. The mark of an earlier try that found a job is there too.
	require.NoError(t, os.Mkdir(filepath.Join(blocked.runtime, "beehest-cleanup"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(blocked.runtime, "beehest-cleanup.held"), []byte("held\n"), 0o600))

	for name, tools := range map[string]cleanupTools{"no runtime folder": missing, "a record that takes no write": blocked} {
		h := tools.host(t, "touch "+tools.root+"/ran")

		for range 3 {
			run, err := h.Cleanup(t.Context())
			require.NoError(t, err, name)
			assert.Equal(t, model.Cleanup{State: model.CleanupUnrecorded}, run, name)
		}

		assert.False(t, exists(filepath.Join(tools.root, "ran")), "nothing would hold back the next run: %s", name)
	}
}

func TestCleanup_AUnitWithNoRuntimeVariableKeepsItsRecordInTheFolderOfTheAsk(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	tools := newCleanupTools(t)
	between(t, tools, "unset XDG_RUNTIME_DIR")

	run, err := tools.host(t, "exit 3").Cleanup(t.Context())
	require.NoError(t, err)
	assert.Equal(t, model.CleanupEnded, run.State)
	assert.Equal(t, 3, run.Exit)
}

func TestCleanup_AClockThatGoesBackDuringTheRunKeepsTheResult(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	tools := newCleanupTools(t)
	clock, now := filepath.Join(tools.folder, "clock"), time.Now().Unix()
	require.NoError(t, os.WriteFile(clock, []byte(strconv.FormatInt(now, 10)), 0o600))
	writeFake(t, tools.folder, "date", "cat "+clock)

	h := tools.host(t, fmt.Sprintf("echo %d > %s; exit 2", now-3600, clock))

	for range 2 {
		run, err := h.Cleanup(t.Context())
		require.NoError(t, err)
		assert.Equal(t, model.CleanupEnded, run.State)
		assert.Equal(t, 2, run.Exit)
	}

	assert.Equal(t, 1, tools.starts(t))
}

func TestCleanup_ACommandThatStartsWithADashReachesTheShell(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	tools := newCleanupTools(t)

	run, err := tools.host(t, "-x 2>/dev/null; echo after").Cleanup(t.Context())
	require.NoError(t, err)
	assert.Equal(t, model.CleanupEnded, run.State)
	assert.Zero(t, run.Exit)

	log, err := os.ReadFile(filepath.Join(tools.root, ".beehest", "cleanup.log"))
	require.NoError(t, err)
	assert.Equal(t, "after\n", string(log))
}

func TestReadLoad_TheAgeOfTheCleanupIsThatOfTheClockOfTheHost(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	now := time.Now().Unix()

	for name, tc := range map[string]struct {
		record string
		want   model.Cleanup
	}{
		"a minute ago":     {fmt.Sprintf("%d %d 3", now-90, now-60), model.Cleanup{State: model.CleanupEnded, Recent: true, Started: time.Unix(now-90, 0).UTC(), Ended: time.Unix(now-60, 0).UTC(), Exit: 3}},
		"three days ago":   {fmt.Sprintf("%d %d 0", now-259260, now-259200), model.Cleanup{State: model.CleanupEnded, Started: time.Unix(now-259260, 0).UTC(), Ended: time.Unix(now-259200, 0).UTC()}},
		"no plain numbers": {fmt.Sprintf(`%d \nbeehest-load 0`, now-259260), model.Cleanup{State: model.CleanupUnreadable}},
	} {
		tools := newCleanupTools(t)
		tools.record(t, tc.record+"\n")

		load, err := tools.host(t, "true").ReadLoad(t.Context())
		require.NoError(t, err, name)
		assert.Equal(t, tc.want, load.Cleanup, name)
	}
}

func TestReadLoad_WithNoRuntimeVariableTheFolderIsThatOfTheUserID(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	if !exists("/run/user") {
		t.Skip("this machine has no /run/user")
	}

	tools := newCleanupTools(t)
	tools.record(t, "1000000100 1000000200 0\n")
	writeFake(t, tools.folder, "id", "echo ../.."+tools.runtime)

	runner := tools.runner()
	runner.runtime = "''"

	load, err := cleanupHost(t, tools.root, "true", runner).ReadLoad(t.Context())
	require.NoError(t, err)
	assert.Equal(t, model.CleanupEnded, load.Cleanup.State)
}

func TestCleanup_AMarkerThatIsALinkToNothingStartsNoCommand(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	tools := newCleanupTools(t)
	between(t, tools, "ln -s "+tools.root+"/nowhere "+tools.root+"/.beehest/drain")

	run, err := tools.host(t, "touch "+tools.root+"/ran").Cleanup(t.Context())
	require.NoError(t, err)
	assert.Equal(t, model.CleanupDrained, run.State)
	assert.False(t, exists(filepath.Join(tools.root, "ran")))
}
