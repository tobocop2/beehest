package claude_test

import (
	"cmp"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/bubblewrap"
	"github.com/tobocop2/beehest/internal/sandbox/seatbelt"
)

// recordingOuter is an enforcer that records each start and runs the command as it is. It has the name given, or "recording".
type recordingOuter struct {
	name               string
	checkErr, startErr error
	plans              []sandbox.Plan
	cmds               []sandbox.Command
}

func (r *recordingOuter) Name() string { return cmp.Or(r.name, "recording") }

func (r *recordingOuter) Check() error { return r.checkErr }

func (*recordingOuter) Run(context.Context, sandbox.Plan, int, sandbox.Command) (int, error) {
	return 0, errors.ErrUnsupported
}

func (r *recordingOuter) Start(ctx context.Context, plan sandbox.Plan, _ int, cmd sandbox.Command) (*exec.Cmd, error) {
	r.plans, r.cmds = append(r.plans, plan), append(r.cmds, cmd)

	if r.startErr != nil {
		return nil, r.startErr
	}

	return passThrough{}.Start(ctx, plan, 0, cmd)
}

func TestUsageReader_AReadWithAnOuterLayerStartsTheCLIUnderItWithTheLoginFolderAsTheOnlyWritePathBesideTheDevices(t *testing.T) {
	t.Parallel()

	cli := fake(t, answer)
	outer := &recordingOuter{}
	runner := login(t)

	usage := usageOf(t, claude.UsageReader{Base: cli.base, Outer: outer}.Read(t.Context(), runner))

	assert.InDelta(t, 12.5, fiveHourOf(usage).Percent, 0)
	require.Len(t, outer.cmds, 1, "the enforcer started the CLI")
	assert.Equal(t, []string{filepath.Join(cli.dir, "claude"), "--output-format", "stream-json", "--verbose", "--input-format", "stream-json"}, outer.cmds[0].Argv)
	assert.Equal(t, "/", outer.cmds[0].Dir)

	plan := outer.plans[0]
	wantWrites(t, plan, runner, "the devices, the login folder of the runner and the temporary folder of the read, no other path")
	assert.Contains(t, plan.Read, cli.dir, "the folder of the program is readable")
	assert.False(t, plan.CloseNetwork, "the read keeps the network that the CLI needs to ask for the usage")
	assert.Empty(t, plan.DenyRead)
}

func TestUsageReader_AnOuterLayerThatCannotRunHereEndsTheReadAndTheCLINeverStarts(t *testing.T) {
	t.Parallel()

	cli := fake(t, answer)
	outer := &recordingOuter{checkErr: errors.New("bwrap has no user namespace")}

	reading := claude.UsageReader{Base: cli.base, Outer: outer}.Read(t.Context(), login(t))

	wantUnknown(t, reading, "cannot run here: bwrap has no user namespace")
	wantUnknown(t, reading, "Install bubblewrap and allow unprivileged user namespaces")
	wantUnknown(t, reading, `sandbox = "off" does not skip this check`)
	assert.Empty(t, outer.cmds)
	assert.NoFileExists(t, filepath.Join(cli.dir, "log"), "the CLI never ran, also not outside the enforcer")
}

func TestUsageReader_AnOuterLayerThatCannotStartTheCLIEndsTheReadWithItsReason(t *testing.T) {
	t.Parallel()

	cli := fake(t, answer)
	outer := &recordingOuter{startErr: errors.New("the sandbox helper cannot start")}

	reading := claude.UsageReader{Base: cli.base, Outer: outer}.Read(t.Context(), login(t))

	wantUnknown(t, reading, "cannot start claude: the sandbox helper cannot start")
	assert.NoFileExists(t, filepath.Join(cli.dir, "log"), "the CLI never ran, also not outside the enforcer")
}

func TestAdapter_TheUsageReadOfAnAdapterUnderAnOuterLayerStartsTheCLIUnderIt(t *testing.T) {
	t.Parallel()

	cli := fake(t, answer)
	outer := &recordingOuter{}

	usageOf(t, claude.New(cli.base).Under(outer).ReadUsage(t.Context(), login(t)))

	assert.Len(t, outer.cmds, 1)
}

func TestAdapter_TheUsageReadOfAnAdapterWithNoOuterLayerIsUnknownAndTheCLINeverStarts(t *testing.T) {
	t.Parallel()

	cli := fake(t, answer)

	reading := claude.New(cli.base).Under(nil).ReadUsage(t.Context(), login(t))

	wantUnknown(t, reading, "usage is not read on "+runtime.GOOS+": no sandbox layer confines the CLI")
	assert.NoFileExists(t, filepath.Join(cli.dir, "log"), "the CLI never ran")
}

func TestUsageReader_AReadWithNoOuterLayerIsAPermanentRefusalSoThePoolDoesNotTellToWait(t *testing.T) {
	t.Parallel()

	cli := fake(t, answer)

	reading := cli.read(t, login(t))

	wantUnknown(t, reading, "usage is not read on "+runtime.GOOS)
	assert.True(t, reading.NeedsLogin(), "waiting does not give the system a layer")
	assert.NoFileExists(t, filepath.Join(cli.dir, "log"), "the CLI never ran")
}

func TestUsageReader_ARunnerThatCannotBeReadIsReportedBeforeTheMissingLayer(t *testing.T) {
	t.Parallel()

	reading := claude.UsageReader{Base: map[string]string{"PATH": t.TempDir()}}.Read(t.Context(), login(t))

	wantUnknown(t, reading, "claude is not installed")
	assert.False(t, reading.NeedsLogin())
}

func TestUsageReader_ASeatbeltReadGetsTheProxyWithTheHostsOfTheUsageAndTheKeychainService(t *testing.T) {
	t.Parallel()

	cli := fake(t, answer)
	outer := &recordingOuter{name: seatbelt.Name}
	runner := login(t)

	usageOf(t, claude.UsageReader{Base: cli.base, Outer: outer}.Read(t.Context(), runner))

	require.Len(t, outer.plans, 1)

	plan := outer.plans[0]
	assert.True(t, plan.Keychain)
	assert.True(t, plan.Network)
	assert.Equal(t, []string{"api.anthropic.com", "platform.claude.com"}, plan.Domains)
	wantWrites(t, plan, runner, "no Keychain folder is writable")
	assert.False(t, plan.CloseNetwork)
	assert.Empty(t, plan.DenyRead)
}

func TestUsageReader_ABubblewrapReadKeepsThePlanOfTheOuterLayerAsItWas(t *testing.T) {
	t.Parallel()

	cli := fake(t, answer)
	outer := &recordingOuter{name: bubblewrap.Name}
	runner := login(t)

	usageOf(t, claude.UsageReader{Base: cli.base, Outer: outer}.Read(t.Context(), runner))

	require.Len(t, outer.plans, 1)
	wantWrites(t, outer.plans[0], runner, "the writable paths")
	assert.Equal(t, sandbox.Plan{Read: outer.plans[0].Read, Write: outer.plans[0].Write}, outer.plans[0], "no network, no host, no Keychain")
}

// planned returns the path that a plan holds for the write path path: the real folder, with the last name as it is.
func planned(t *testing.T, path string) string {
	t.Helper()

	exact, err := sandbox.ExactPath(path)
	require.NoError(t, err)

	return exact
}

// wantWrites asserts that the plan may write the devices, the login folder of the runner and one temporary folder in the folder of the usage reads, in that order.
func wantWrites(t *testing.T, plan sandbox.Plan, runner model.Runner, why string) {
	t.Helper()

	want := append(sandbox.SystemWrite(), planned(t, runner.ConfigDir))
	require.Len(t, plan.Write, len(want)+1, why)
	assert.Equal(t, want, plan.Write[:len(want)], why)
	assert.Equal(t, planned(t, agent.UsageTempRoot("")), filepath.Dir(plan.Write[len(want)]), "the temporary folder is one level under the folder of the usage reads of the user")
}

func TestAdapter_TheUsageReadOfAnAdapterUnderSeatbeltAsksForTheKeychainService(t *testing.T) {
	t.Parallel()

	cli := fake(t, answer)
	outer := &recordingOuter{name: seatbelt.Name}

	usageOf(t, claude.New(cli.base).Under(outer).ReadUsage(t.Context(), login(t)))

	require.Len(t, outer.plans, 1)
	assert.True(t, outer.plans[0].Keychain)
}

func TestUsageReader_ASeatbeltLayerThatCannotRunNamesSandboxExecAndNotBubblewrap(t *testing.T) {
	t.Parallel()

	cli := fake(t, answer)
	outer := &recordingOuter{name: seatbelt.Name, checkErr: errors.New("sandbox-exec is missing")}

	reading := claude.UsageReader{Base: cli.base, Outer: outer}.Read(t.Context(), login(t))

	wantUnknown(t, reading, "cannot run here: sandbox-exec is missing")
	wantUnknown(t, reading, "/usr/bin/sandbox-exec")
	assert.NotContains(t, reading.Reason(), "bubblewrap")
	assert.False(t, reading.NeedsLogin())
	assert.Empty(t, outer.cmds)
}

// TestUsageReader_UnderBubblewrapTheCLICannotWriteOutsideItsLoginFolder runs a real sh under the real bubblewrap. On Linux it never skips: a host with no working bubblewrap fails the test.
func TestUsageReader_UnderBubblewrapTheCLICannotWriteOutsideItsLoginFolder(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("bubblewrap runs on Linux only")
	}

	enforcer := bubblewrap.New("/usr/bin")
	require.NoError(t, enforcer.Check())

	outside, err := os.MkdirTemp("/var/tmp", "usage-outside-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(outside) })

	runner := login(t)
	cli := fake(t, "echo wrote > '"+filepath.Join(outside, "wrote")+"' 2>/dev/null\necho wrote > '"+filepath.Join(runner.ConfigDir, "inside")+"' 2>/dev/null\n"+answer)

	// The positive control: under a layer that confines nothing the CLI writes the folder that the plan does not name.
	usageOf(t, claude.UsageReader{Base: cli.base, Outer: passThrough{}}.Read(t.Context(), runner))
	require.FileExists(t, filepath.Join(outside, "wrote"))
	require.NoError(t, os.Remove(filepath.Join(outside, "wrote")))
	require.NoError(t, os.Remove(filepath.Join(runner.ConfigDir, "inside")))

	usage := usageOf(t, claude.UsageReader{Base: cli.base, Outer: enforcer}.Read(t.Context(), runner))

	assert.InDelta(t, 12.5, fiveHourOf(usage).Percent, 0, "the CLI ran under the enforcer and answered")
	assert.NoFileExists(t, filepath.Join(outside, "wrote"), "the CLI cannot write outside its login folder")
	assert.FileExists(t, filepath.Join(runner.ConfigDir, "inside"), "the CLI writes its login folder")
}
