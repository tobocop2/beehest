package ssh_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/jobwait"
	"github.com/tobocop2/beehest/internal/host/link"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// cleanupTools are the fake systemd-run and systemctl of the cleanup tests. The folder tools holds the state: running is there while a unit runs, starts has one line for each unit that started,
// and leader has the process group of the last one. systemd-run refuses a second unit of one name, as systemd does. The folder runtime is the runtime folder of the user.
type cleanupTools struct{ root, folder, runtime string }

// newCleanupTools makes a work root with a state folder, and the tools.
func newCleanupTools(t *testing.T) cleanupTools {
	t.Helper()

	tools := cleanupTools{root: t.TempDir(), folder: t.TempDir(), runtime: t.TempDir()}
	require.NoError(t, os.MkdirAll(filepath.Join(tools.root, ".beehest"), 0o750))
	writeFake(t, tools.folder, "systemctl", `for unit; do :; done
if test -d "`+tools.folder+`/running-$unit"; then echo active; else echo inactive; fi`)
	writeFake(t, tools.folder, "systemd-run", `F="`+tools.folder+`"
while test "$1" != --; do case $1 in --unit=*) unit=${1#--unit=} ;; esac; shift; done
shift
mkdir "$F/running-$unit" 2>/dev/null || { echo "Unit $unit.service was already loaded" >&2; exit 1; }
echo "$unit" >> "$F/starts"
( setsid "$@" & echo $! > "$F/leader"; wait; rmdir "$F/running-$unit" ) </dev/null >/dev/null 2>&1 &`)

	return tools
}

// host is the ssh host of the tools with the cleanup command. Its runner is a real shell.
func (c cleanupTools) host(t *testing.T, command string, options ...ssh.Option) *ssh.Host {
	t.Helper()

	return cleanupHost(t, c.root, command, c.runner(), options...)
}

// runner runs the words of a call in a real shell that finds the tools and the runtime folder.
func (c cleanupTools) runner() localRunner { return localRunner{first: c.folder, runtime: c.runtime} }

// record writes the record of the last run.
func (c cleanupTools) record(t *testing.T, text string) {
	t.Helper()

	require.NoError(t, os.WriteFile(filepath.Join(c.runtime, "beehest-cleanup"), []byte(text), 0o600))
}

// cleanupHost is an ssh host with the work root and the cleanup command, over the runner. It polls every 50 milliseconds.
func cleanupHost(t *testing.T, root, command string, runner proc.Runner, options ...ssh.Option) *ssh.Host {
	t.Helper()

	cfg := configRoot(root)
	cfg.CleanupCommand = command

	clock := jobwait.Clock{Poll: 50 * time.Millisecond, Now: time.Now, Sleep: proc.Sleep}
	h, err := ssh.New("gates", cfg, runner, append([]ssh.Option{ssh.WithClock(clock)}, options...)...)
	require.NoError(t, err)

	return h
}

// starts is the count of units that started.
func (c cleanupTools) starts(t *testing.T) int {
	t.Helper()

	text, err := os.ReadFile(filepath.Join(c.folder, "starts"))
	if os.IsNotExist(err) {
		return 0
	}

	require.NoError(t, err)

	return strings.Count(string(text), "\n")
}

// state writes a file of the state folder.
func (c cleanupTools) state(t *testing.T, name, text string) {
	t.Helper()

	require.NoError(t, os.WriteFile(filepath.Join(c.root, ".beehest", name), []byte(text), 0o600))
}

// answeringRunner answers a call of the cleanup with the result, and every other call with the text root.
type answeringRunner struct {
	root    string
	rootRC  int
	cleanup model.CommandResult
}

func (r answeringRunner) Run(_ context.Context, args []string) model.CommandResult {
	if strings.Contains(strings.Join(args, " "), "beehest-cleanup") {
		return r.cleanup
	}

	return model.CommandResult{Stdout: r.root + "\n", ExitCode: r.rootRC}
}

func TestCleanup_ItRunsAgainOnlyAfterTenMinutes(t *testing.T) {
	t.Parallel()

	const end = 1_800_000_000

	for name, tc := range map[string]struct {
		record string
		now    int
		want   model.Cleanup
		starts int
	}{
		"9 minutes after the end":              {strconv.Itoa(end-60) + " " + strconv.Itoa(end) + " 3", end + 9*60, model.Cleanup{State: model.CleanupEnded, Recent: true, Started: time.Unix(end-60, 0).UTC(), Ended: time.Unix(end, 0).UTC(), Exit: 3}, 0},
		"10 minutes after the end":             {strconv.Itoa(end-60) + " " + strconv.Itoa(end) + " 3", end + 10*60, model.Cleanup{State: model.CleanupRunning}, 1},
		"a run with no end, 9 minutes after":   {strconv.Itoa(end - 600), end + 9*60, model.Cleanup{State: model.CleanupStopped, Recent: true, Started: time.Unix(end-600, 0).UTC()}, 0},
		"a run with no end, 10 minutes after":  {strconv.Itoa(end - 600), end + 10*60, model.Cleanup{State: model.CleanupRunning}, 1},
		"a record from the future":             {strconv.Itoa(end) + " " + strconv.Itoa(end) + " 0", end - 60, model.Cleanup{State: model.CleanupRunning}, 1},
		"an end in the future":                 {strconv.Itoa(end-7200) + " " + strconv.Itoa(end+86400) + " 0", end, model.Cleanup{State: model.CleanupRunning}, 1},
		"a record that is no number":           {"$(touch x) 5 0", end, model.Cleanup{State: model.CleanupRunning}, 1},
		"a record with an end and no status":   {strconv.Itoa(end) + " " + strconv.Itoa(end), end, model.Cleanup{State: model.CleanupRunning}, 1},
		"an empty record":                      {"", end, model.Cleanup{State: model.CleanupRunning}, 1},
		"a number that is too long for a time": {strings.Repeat("9", 30), end, model.Cleanup{State: model.CleanupRunning}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tools := newCleanupTools(t)
			tools.record(t, tc.record+"\n")
			writeFake(t, tools.folder, "date", "echo "+strconv.Itoa(tc.now))
			// The unit starts and stays, so the test reads only the decision to start.
			writeFake(t, tools.folder, "systemd-run", `echo start >> "`+tools.folder+`/starts"`)

			h := tools.host(t, "true")
			require.NoError(t, h.StartCleanup(t.Context()))
			assert.Equal(t, tc.starts, tools.starts(t))

			if tc.starts == 0 {
				got, err := h.Cleanup(t.Context())
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
				assert.Zero(t, tools.starts(t), "the last result is the answer, and no command runs")
			}
		})
	}
}

func TestCleanup_AHostWithNoCommandIsNotCalled(t *testing.T) {
	t.Parallel()

	h := cleanupHost(t, "/work", "", answeringRunner{rootRC: 1})

	got, err := h.Cleanup(t.Context())
	require.NoError(t, err)
	assert.Zero(t, got)
	require.NoError(t, h.StartCleanup(t.Context()))
}

func TestCleanup_ADrainedHostStartsNoCommand(t *testing.T) {
	t.Parallel()

	tools := newCleanupTools(t)
	tools.state(t, "drain", "")

	got, err := tools.host(t, "true").Cleanup(t.Context())
	require.NoError(t, err)
	assert.Equal(t, model.Cleanup{State: model.CleanupDrained}, got)
	assert.Zero(t, tools.starts(t))
}

func TestCleanup_AUnitThatNeverEndsIsLeftAfterItsLimit(t *testing.T) {
	t.Parallel()

	tools, clock := newCleanupTools(t), newClock()
	begin := clock.now

	require.NoError(t, os.Mkdir(filepath.Join(tools.folder, "running-beehest-cleanup"), 0o750))

	got, err := tools.host(t, "true", ssh.WithClock(clock.clock())).Cleanup(t.Context())
	require.NoError(t, err)
	assert.Equal(t, model.Cleanup{State: model.CleanupStopped}, got)
	assert.Equal(t, 11*time.Minute+30*time.Second, clock.now.Sub(begin), "the limit, the stop of systemd and one minute")
	assert.Zero(t, tools.starts(t))
}

func TestCleanup_ACancelEndsTheWait(t *testing.T) {
	t.Parallel()

	tools := newCleanupTools(t)
	require.NoError(t, os.Mkdir(filepath.Join(tools.folder, "running-beehest-cleanup"), 0o750))

	ctx, cancel := context.WithCancel(t.Context())
	clock := jobwait.Clock{Poll: time.Second, Now: time.Now, Sleep: func(ctx context.Context, _ time.Duration) error { cancel(); return ctx.Err() }}

	_, err := tools.host(t, "true", ssh.WithClock(clock)).Cleanup(ctx)
	require.ErrorIs(t, err, context.Canceled)
}

func TestCleanup_ASystemdThatRefusesTheUnitIsAnError(t *testing.T) {
	t.Parallel()

	for name, fake := range map[string][2]string{
		"no user manager": {"systemctl", "echo 'Failed to connect to bus' >&2; exit 1"},
		"no new unit":     {"systemd-run", "echo 'Failed to start' >&2; exit 4"},
	} {
		tools := newCleanupTools(t)
		writeFake(t, tools.folder, fake[0], fake[1])

		h := tools.host(t, "true")
		_, err := h.Cleanup(t.Context())
		require.ErrorIs(t, err, link.ErrCommand, name)
		require.ErrorIs(t, h.StartCleanup(t.Context()), link.ErrCommand, name)
	}
}

func TestCleanup_AUnitThatAnotherEngineStartedFirstIsWaitedFor(t *testing.T) {
	t.Parallel()

	tools := newCleanupTools(t)
	// The other engine starts its unit between the first look and the start of this one, and the unit ends with its record.
	writeFake(t, tools.folder, "systemd-run", `mkdir "`+tools.folder+`/running-beehest-cleanup"; echo 'Unit was already loaded' >&2; exit 1`)

	clock := jobwait.Clock{Poll: time.Second, Now: time.Now, Sleep: func(context.Context, time.Duration) error {
		tools.record(t, strconv.FormatInt(time.Now().Unix(), 10)+" "+strconv.FormatInt(time.Now().Unix(), 10)+" 0\n")

		return os.Remove(filepath.Join(tools.folder, "running-beehest-cleanup"))
	}}

	got, err := tools.host(t, "true", ssh.WithClock(clock)).Cleanup(t.Context())
	require.NoError(t, err)
	assert.Equal(t, model.CleanupEnded, got.State)
}

func TestCleanup_AnAnswerThatBeehestDoesNotReadIsAnError(t *testing.T) {
	t.Parallel()

	for name, answer := range map[string]string{
		"empty": "", "another word": "hello\n", "a record with no figure": "record\n", "a record with two figures": "record 1 2\n", "a record that is no number": "record 1 2 x\n",
	} {
		_, err := cleanupHost(t, "/work", "true", answeringRunner{root: "/work", cleanup: model.CommandResult{Stdout: answer}}).Cleanup(t.Context())
		require.ErrorIs(t, err, ssh.ErrCleanupText, name)
	}
}

func TestCleanup_AWorkRootThatCannotBeReadAndADroppedLinkAreErrors(t *testing.T) {
	t.Parallel()

	_, err := cleanupHost(t, "/work", "true", answeringRunner{rootRC: 1}).Cleanup(t.Context())
	require.Error(t, err)

	_, err = cleanupHost(t, "/work", "true", answeringRunner{root: "/work", cleanup: model.CommandResult{ExitCode: 255}}).Cleanup(t.Context())
	require.ErrorIs(t, err, link.ErrDropped)
}

func TestReadLoad_TheRecordOfTheCleanupNeverClosesTheHost(t *testing.T) {
	t.Parallel()

	started, ended := time.Unix(100, 0).UTC(), time.Unix(200, 0).UTC()

	for name, tc := range map[string]struct {
		lines string
		want  model.Cleanup
	}{
		"no record":            {"", model.Cleanup{}},
		"ended":                {"beehest-cleanup-record recent 100 200 3\n", model.Cleanup{State: model.CleanupEnded, Recent: true, Started: started, Ended: ended, Exit: 3}},
		"ended long ago":       {"beehest-cleanup-record old 100 200 3\n", model.Cleanup{State: model.CleanupEnded, Started: started, Ended: ended, Exit: 3}},
		"no end":               {"beehest-cleanup-record recent 100\n", model.Cleanup{State: model.CleanupStopped, Recent: true, Started: started}},
		"runs":                 {"beehest-whole held beehest-cleanup\nbeehest-cleanup-record recent 100\n", model.Cleanup{State: model.CleanupRunning, Started: started}},
		"runs, a full disk":    {"beehest-whole held\nbeehest-cleanup-record recent 100\n", model.Cleanup{State: model.CleanupRunning, Started: started}},
		"runs, no start yet":   {"beehest-whole held beehest-cleanup\nbeehest-cleanup-record recent 100 200 3\n", model.Cleanup{State: model.CleanupRunning}},
		"runs, an old start":   {"beehest-whole held beehest-cleanup\nbeehest-cleanup-record old 100\n", model.Cleanup{State: model.CleanupRunning}},
		"dated after now":      {"beehest-cleanup-record ahead 100 200 3\n", model.Cleanup{State: model.CleanupEnded, Ahead: true, Started: started, Ended: ended, Exit: 3}},
		"a lock with no name":  {"beehest-whole held\nbeehest-cleanup-record old 100\n", model.Cleanup{State: model.CleanupStopped, Started: started}},
		"another job has it":   {"beehest-whole held beehest-a\nbeehest-cleanup-record old 100 200 0\n", model.Cleanup{State: model.CleanupEnded, Started: started, Ended: ended}},
		"empty record":         {"beehest-cleanup-record \n", model.Cleanup{}},
		"two figures":          {"beehest-cleanup-record old 100 200\n", model.Cleanup{}},
		"a figure out of size": {"beehest-cleanup-record old " + strings.Repeat("9", 40) + "\n", model.Cleanup{}},
	} {
		got, err := readAnswer(t, loadHead+tc.lines+"beehest-df\n"+hosttest.DFBoth)
		require.NoError(t, err, name)
		assert.Equal(t, tc.want, got.Cleanup, name)
	}
}
