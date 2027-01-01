//go:build unix

package cli_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/stubgen"
)

// The serve tests send a real signal to the test process, and every running serve command receives it. So they do not run in parallel.

const serveWait = 10 * time.Second

type serveResult struct {
	code           int
	stdout, stderr string
}

// startServe runs beehest serve in the background and returns the channel of its result.
func startServe(t *testing.T, rig *flowRig) <-chan serveResult {
	t.Helper()

	done := make(chan serveResult, 1)

	go func() {
		code, stdout, stderr := rig.execute(t.Context(), "serve")
		done <- serveResult{code, stdout, stderr}
	}()

	return done
}

func signalSelf(t *testing.T, sig syscall.Signal) {
	t.Helper()

	require.NoError(t, syscall.Kill(os.Getpid(), sig))
}

func waitFor(t *testing.T, channel <-chan struct{}, what string) {
	t.Helper()

	select {
	case <-channel:
	case <-time.After(serveWait):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// servePostgres is the Postgres server that the gate names in BEEHEST_TEST_POSTGRES. Each test gives its connections one application name, and reads the server's own count of them.
type servePostgres struct {
	address *url.URL
	name    string
}

// newServePostgres skips the test when no server is set. The application name holds the process id, so two runs on one server do not count each other's connections.
func newServePostgres(t *testing.T, suffix string) servePostgres {
	t.Helper()

	raw := config.ProcessEnv()["BEEHEST_TEST_POSTGRES"]
	if raw == "" {
		t.Skip("BEEHEST_TEST_POSTGRES is not set, so the Postgres run of " + t.Name() + " is skipped")
	}

	address, err := url.Parse(raw)
	require.NoError(t, err)

	return servePostgres{address: address, name: fmt.Sprintf("beehest-serve-%s-%d", suffix, os.Getpid())}
}

// use points the beehest command of the rig at the server, with the application name of the test.
func (s servePostgres) use(rig *flowRig) {
	address := *s.address
	query := address.Query()
	query.Set("application_name", s.name)
	address.RawQuery = query.Encode()
	rig.env["BEEHEST_DATABASE_URL"] = address.String()
}

// holdAConnection returns the engine step of a rig that does what the real engine does with the database: it takes the pool and holds one connection of it.
func (s servePostgres) holdAConnection(t *testing.T) func(context.Context, flow.Options) error {
	t.Helper()

	return func(ctx context.Context, opts flow.Options) error {
		pool, err := opts.Database.Pool(ctx)
		if err != nil {
			return err
		}

		return pool.Ping(ctx)
	}
}

// held counts the connections that carry the application name of the test. It reads them on a separate connection, with another application name.
func (s servePostgres) held(ctx context.Context, t *testing.T) int {
	t.Helper()

	settings, err := pgx.ParseConfig(s.address.String())
	require.NoError(t, err)

	settings.RuntimeParams["application_name"] = s.name + "-observer"

	conn, err := pgx.ConnectConfig(ctx, settings)
	require.NoError(t, err)

	defer func() { require.NoError(t, conn.Close(context.WithoutCancel(ctx))) }()

	var count int

	require.NoError(t, conn.QueryRow(ctx, "SELECT count(*) FROM pg_stat_activity WHERE application_name = $1", s.name).Scan(&count))

	return count
}

// requireNoneHeld waits for the server to drop every connection of the test. The server notices a closed connection a moment after the client closes it.
func (s servePostgres) requireNoneHeld(t *testing.T, why string) {
	t.Helper()

	require.Eventually(t, func() bool { return s.held(t.Context(), t) == 0 }, serveWait, 100*time.Millisecond, why)
}

func TestServe_LaunchesBlocksAndShutsDownOnceOnSigterm(t *testing.T) { //nolint:paralleltest // a signal reaches every running serve command
	rig := newRig(t)
	rig.runner.launched = make(chan struct{})

	done := startServe(t, rig)
	waitFor(t, rig.runner.launched, "Launch")

	select {
	case got := <-done:
		t.Fatalf("serve returned before a signal: %+v", got)
	case <-time.After(200 * time.Millisecond):
	}

	assert.Zero(t, rig.runner.count(), "the engine runs until a signal")
	signalSelf(t, syscall.SIGTERM)

	select {
	case got := <-done:
		assert.Equal(t, 0, got.code, got.stderr)
	case <-time.After(serveWait):
		t.Fatal("serve did not end after SIGTERM")
	}

	assert.Equal(t, 1, rig.runner.count(), "Shutdown runs once")
	assert.Equal(t, flow.ModeServe, rig.options.Mode, "the engine records that it serves")
	assert.Empty(t, rig.runner.items, "serve takes no item")
}

func TestServe_OnPostgresClosesThePoolOfTheDatabaseWhenTheEngineStops(t *testing.T) { //nolint:paralleltest // a signal reaches every running serve command
	server := newServePostgres(t, "stop")
	rig := newRig(t)
	server.use(rig)

	rig.onEngine = server.holdAConnection(t)
	rig.runner.launched = make(chan struct{})

	done := startServe(t, rig)
	waitFor(t, rig.runner.launched, "Launch")

	require.Positive(t, server.held(t.Context(), t), "the server sees the connection of the engine while serve runs")

	signalSelf(t, syscall.SIGTERM)

	select {
	case got := <-done:
		require.Equal(t, 0, got.code, got.stderr)
	case <-time.After(serveWait):
		t.Fatal("serve did not end after SIGTERM")
	}

	server.requireNoneHeld(t, "serve closes the pool when the engine stops")
}

func TestServe_ShutsTheEngineDownUnderTheContextOfTheCommand(t *testing.T) { //nolint:paralleltest // a signal reaches every running serve command
	rig := newRig(t)
	rig.runner.launched = make(chan struct{})

	done := make(chan serveResult, 1)

	go func() {
		code, stdout, stderr := rig.execute(context.WithValue(t.Context(), shutdownMark{}, "command"), "serve")
		done <- serveResult{code, stdout, stderr}
	}()

	waitFor(t, rig.runner.launched, "Launch")
	signalSelf(t, syscall.SIGTERM)

	got := <-done
	require.Equal(t, 0, got.code, got.stderr)
	assert.Equal(t, "command", rig.runner.shutdownContext().Value(shutdownMark{}), "the shutdown runs under the context of the command")
}

func TestServe_SigintShutsDownOnceAndExitsZero(t *testing.T) { //nolint:paralleltest // a signal reaches every running serve command
	rig := newRig(t)
	rig.runner.launched = make(chan struct{})

	done := startServe(t, rig)
	waitFor(t, rig.runner.launched, "Launch")
	signalSelf(t, syscall.SIGINT)

	got := <-done
	assert.Equal(t, 0, got.code, got.stderr)
	assert.Equal(t, 1, rig.runner.count())
}

func TestServe_ASecondSignalDuringASlowShutdownExits130(t *testing.T) { //nolint:paralleltest // a signal reaches every running serve command
	rig := newRig(t)
	rig.runner.launched = make(chan struct{})
	rig.runner.started = make(chan struct{})
	rig.runner.slow = make(chan struct{})

	t.Cleanup(func() { close(rig.runner.slow) })

	done := startServe(t, rig)
	waitFor(t, rig.runner.launched, "Launch")
	signalSelf(t, syscall.SIGTERM)
	waitFor(t, rig.runner.started, "Shutdown")

	select {
	case got := <-done:
		t.Fatalf("serve ended while Shutdown was still running: %+v", got)
	case <-time.After(200 * time.Millisecond):
	}

	signalSelf(t, syscall.SIGTERM)

	select {
	case got := <-done:
		assert.Equal(t, 130, got.code, got.stderr)
	case <-time.After(serveWait):
		t.Fatal("a second signal did not end serve")
	}

	assert.Equal(t, 1, rig.runner.count(), "the second signal does not call Shutdown again")
}

func TestRun_ASecondInterruptDuringASlowShutdownExits130AndSaysTheRunStaysOpen(t *testing.T) { //nolint:paralleltest // a signal reaches every running command
	rig := newRig(t)
	rig.runner.block = make(chan struct{})
	rig.runner.started = make(chan struct{})
	rig.runner.slow = make(chan struct{})

	t.Cleanup(func() { close(rig.runner.slow) })

	// main gives the command the context that the first signal cancels.
	ctx, stop := signal.NotifyContext(t.Context(), os.Interrupt)
	defer stop()

	done := make(chan serveResult, 1)

	go func() {
		code, stdout, stderr := rig.execute(ctx, "run", "12")
		done <- serveResult{code, stdout, stderr}
	}()

	signalSelf(t, syscall.SIGINT)
	waitFor(t, rig.runner.started, "Shutdown")

	select {
	case got := <-done:
		t.Fatalf("run ended while Shutdown was still waiting for the store: %+v", got)
	case <-time.After(200 * time.Millisecond):
	}

	signalSelf(t, syscall.SIGINT)

	select {
	case got := <-done:
		assert.Equal(t, 130, got.code, got.stderr)
		assert.Contains(t, got.stderr, "the run stays open")
	case <-time.After(serveWait):
		t.Fatal("a second interrupt did not end beehest run")
	}

	assert.Equal(t, 1, rig.runner.count(), "the second interrupt does not call Shutdown again")
}

// takeInterrupt makes an interrupt that the test sends to itself end nothing, as main does for one that was ignored at the start.
func takeInterrupt(t *testing.T) {
	t.Helper()

	dropped := make(chan os.Signal, 1)
	signal.Notify(dropped, os.Interrupt)
	t.Cleanup(func() { signal.Stop(dropped) })
}

// requireRunning fails when the command ends within the time that a stop takes.
func requireRunning(t *testing.T, done <-chan serveResult) {
	t.Helper()

	select {
	case got := <-done:
		t.Fatalf("the command ended: %+v", got)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestServe_AnInterruptThatWasIgnoredAtTheStartStopsNothing(t *testing.T) { //nolint:paralleltest // a signal reaches every running serve command
	takeInterrupt(t)

	rig := newRig(t)
	rig.interruptIgnored = true
	rig.runner.launched = make(chan struct{})

	done := startServe(t, rig)
	waitFor(t, rig.runner.launched, "Launch")
	signalSelf(t, syscall.SIGINT)
	requireRunning(t, done)
	signalSelf(t, syscall.SIGTERM)

	got := <-done
	assert.Equal(t, 0, got.code, got.stderr)
	assert.Contains(t, got.stderr, "stop it with SIGTERM\n", "the line does not name Ctrl-C, which stops nothing here")
}

func TestRun_AnInterruptThatWasIgnoredAtTheStartDoesNotEndASlowShutdown(t *testing.T) { //nolint:paralleltest // a signal reaches every running command
	takeInterrupt(t)

	rig := newRig(t)
	rig.interruptIgnored = true
	rig.runner.started = make(chan struct{})
	rig.runner.slow = make(chan struct{})

	t.Cleanup(func() { close(rig.runner.slow) })

	done := make(chan serveResult, 1)

	go func() {
		code, stdout, stderr := rig.execute(t.Context(), "run", "12")
		done <- serveResult{code, stdout, stderr}
	}()

	waitFor(t, rig.runner.started, "Shutdown")
	signalSelf(t, syscall.SIGINT)
	requireRunning(t, done)
	signalSelf(t, syscall.SIGTERM)

	select {
	case got := <-done:
		assert.Equal(t, 0, got.code, got.stderr)
		assert.Contains(t, got.stderr, "the run had ended before the stop")
	case <-time.After(serveWait):
		t.Fatal("SIGTERM did not end beehest run")
	}
}

// takeHangup makes a hangup that the test sends to itself end nothing, also while no command takes it.
func takeHangup(t *testing.T) {
	t.Helper()

	dropped := make(chan os.Signal, 1)
	signal.Notify(dropped, syscall.SIGHUP)
	t.Cleanup(func() { signal.Stop(dropped) })
}

func TestServe_AHangupStopsTheEngine(t *testing.T) { //nolint:paralleltest // a signal reaches every running serve command
	takeHangup(t)

	rig := newRig(t)
	rig.hangupStops = true
	rig.runner.launched = make(chan struct{})

	done := startServe(t, rig)
	waitFor(t, rig.runner.launched, "Launch")
	signalSelf(t, syscall.SIGHUP)

	select {
	case got := <-done:
		assert.Equal(t, 0, got.code, got.stderr)
		assert.Equal(t, 1, rig.runner.count())
	case <-time.After(serveWait):
		t.Fatal("the hangup did not end beehest serve")
	}
}

func TestServe_AHangupThatWasIgnoredAtTheStartStopsNothing(t *testing.T) { //nolint:paralleltest // a signal reaches every running serve command
	takeHangup(t)

	rig := newRig(t)
	rig.runner.launched = make(chan struct{})

	done := startServe(t, rig)
	waitFor(t, rig.runner.launched, "Launch")
	signalSelf(t, syscall.SIGHUP)
	requireRunning(t, done)
	signalSelf(t, syscall.SIGTERM)

	got := <-done
	assert.Equal(t, 0, got.code, got.stderr)
}

// A terminal that closes can send two hangups, so the second one does not cut the stop. A SIGTERM still does.
func TestServe_ASecondHangupDoesNotCutTheStop(t *testing.T) { //nolint:paralleltest // a signal reaches every running serve command
	takeHangup(t)

	rig := newRig(t)
	rig.hangupStops = true
	rig.runner.launched = make(chan struct{})
	rig.runner.started = make(chan struct{})
	rig.runner.slow = make(chan struct{})

	t.Cleanup(func() { close(rig.runner.slow) })

	done := startServe(t, rig)
	waitFor(t, rig.runner.launched, "Launch")
	signalSelf(t, syscall.SIGHUP)
	waitFor(t, rig.runner.started, "Shutdown")
	signalSelf(t, syscall.SIGHUP)
	requireRunning(t, done)
	signalSelf(t, syscall.SIGTERM)

	select {
	case got := <-done:
		assert.Equal(t, 130, got.code, got.stderr)
	case <-time.After(serveWait):
		t.Fatal("a SIGTERM during the stop did not end beehest serve")
	}
}

// runThenSlowStop runs beehest run on a fake engine whose run ends at once and whose Shutdown is held, then sends one interrupt.
func runThenSlowStop(t *testing.T, rig *flowRig) serveResult {
	t.Helper()

	rig.runner.started = make(chan struct{})
	rig.runner.slow = make(chan struct{})

	t.Cleanup(func() { close(rig.runner.slow) })

	done := make(chan serveResult, 1)

	go func() {
		code, stdout, stderr := rig.execute(t.Context(), "run", "12")
		done <- serveResult{code, stdout, stderr}
	}()

	waitFor(t, rig.runner.started, "Shutdown")
	signalSelf(t, syscall.SIGINT)

	select {
	case got := <-done:
		return got
	case <-time.After(serveWait):
		t.Fatal("an interrupt did not end beehest run")
	}

	return serveResult{}
}

func TestRun_AnInterruptDuringASlowStopAfterAStoppedResultKeepsExitOneAndDoesNotSayTheRunIsOpen(t *testing.T) { //nolint:paralleltest // a signal reaches every running command
	rig := newRig(t)
	rig.runner.stopped = &flow.Stopped{Step: "check", RC: 2, Output: "boom"}

	got := runThenSlowStop(t, rig)

	assert.Equal(t, 1, got.code, got.stderr)
	assert.Contains(t, got.stderr, "stopped at once")
	assert.NotContains(t, got.stderr, "stays open")
	assert.Equal(t, 1, rig.runner.count())
}

func TestRun_AnInterruptDuringASlowStopAfterAFinishedRunKeepsTheRunError(t *testing.T) { //nolint:paralleltest // a signal reaches every running command
	rig := newRig(t)
	rig.runner.runErr = errFake

	got := runThenSlowStop(t, rig)

	assert.Equal(t, 1, got.code, got.stderr)
	assert.Contains(t, got.stderr, errFake.Error())
	assert.Contains(t, got.stderr, "stopped at once")
	assert.NotContains(t, got.stderr, "stays open")
}

func TestRun_AnInterruptDuringASlowStopAfterADoneRunExitsZeroAndDoesNotSayTheRunIsOpen(t *testing.T) { //nolint:paralleltest // a signal reaches every running command
	rig := newRig(t)

	got := runThenSlowStop(t, rig)

	assert.Equal(t, 0, got.code, got.stderr)
	assert.Contains(t, got.stderr, "the run had ended before the stop")
	assert.NotContains(t, got.stderr, "stays open")
	assert.Equal(t, 1, rig.runner.count())
}

func TestServe_AFolderThatAnotherEngineOwnsIsRefusedWithTheLockText(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.engineOf = func() error { return flow.ErrStateBusy }

	code, stdout, stderr := rig.execute(t.Context(), "serve")

	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, "another beehest engine owns this state folder")
	assert.NotContains(t, stderr, "another beehest run")
}

func TestServe_AnEngineThatCannotOpenFailsWithExitOne(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.engineOf = func() error { return errFake }

	code, _, stderr := rig.execute(t.Context(), "serve")

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, errFake.Error())
}

func TestServe_AStartThatWasStoppedExitsZeroAndPrintsNothing(t *testing.T) {
	t.Parallel()

	ctx, stop := context.WithCancel(t.Context())
	defer stop()

	rig := newRig(t)
	rig.onEngine = func(starting context.Context, _ flow.Options) error {
		stop()

		return flow.StartFailure(starting, errFake)
	}

	code, stdout, stderr := rig.execute(ctx, "serve")

	assert.Equal(t, 0, code)
	assert.Empty(t, stdout)
	assert.Empty(t, stderr)
}

func TestServe_AStartThatWasStoppedWithAFailedCleanupExitsOneAndNamesIt(t *testing.T) {
	t.Parallel()

	ctx, stop := context.WithCancel(t.Context())
	defer stop()

	rig := newRig(t)
	rig.onEngine = func(starting context.Context, _ flow.Options) error {
		stop()

		return errors.Join(flow.StartFailure(starting, errFake), errors.New("remove engine.info: permission denied"))
	}

	code, _, stderr := rig.execute(ctx, "serve")

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "remove engine.info: permission denied")
}

func TestServe_AStartThatFailedBeforeTheStopExitsOne(t *testing.T) {
	t.Parallel()

	ctx, stop := context.WithCancel(t.Context())
	defer stop()

	rig := newRig(t)
	rig.onEngine = func(starting context.Context, _ flow.Options) error {
		failure := flow.StartFailure(starting, errFake)

		stop()

		return failure
	}

	code, _, stderr := rig.execute(ctx, "serve")

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, errFake.Error())
}

func TestServe_ALaunchThatFailsShutsTheEngineDownAndExitsOne(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.runner.launchErr = errFake

	code, _, stderr := rig.execute(t.Context(), "serve")

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, errFake.Error())
	assert.Equal(t, 1, rig.runner.count())
}

func TestServe_OnPostgresALaunchThatFailsClosesThePoolOfTheDatabase(t *testing.T) {
	t.Parallel()

	server := newServePostgres(t, "launch")
	rig := newRig(t)
	server.use(rig)

	hold := server.holdAConnection(t)
	rig.onEngine = func(ctx context.Context, opts flow.Options) error {
		err := hold(ctx, opts)
		require.Positive(t, server.held(ctx, t), "the server sees the connection of the engine before the launch fails")

		return err
	}
	rig.runner.launchErr = errFake

	code, _, stderr := rig.execute(t.Context(), "serve")

	require.Equal(t, 1, code, stderr)
	server.requireNoneHeld(t, "a failed launch releases the pool before serve returns")
}

func TestServe_AShutdownThatFailsExitsOne(t *testing.T) { //nolint:paralleltest // a signal reaches every running serve command
	rig := newRig(t)
	rig.runner.launched = make(chan struct{})
	rig.runner.shutdownErr = errFake

	done := startServe(t, rig)
	waitFor(t, rig.runner.launched, "Launch")
	signalSelf(t, syscall.SIGTERM)

	got := <-done
	assert.Equal(t, 1, got.code)
	assert.Contains(t, got.stderr, errFake.Error())
}

func TestServe_TakesNoItem(t *testing.T) {
	t.Parallel()

	rig := newRig(t)

	code, _, stderr := rig.execute(t.Context(), "serve", "12")

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "unknown command")
	assert.Zero(t, rig.engines)
}

func TestServe_AConfigWithProblemsExitsTwoAndOpensNoEngine(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	writeConfig(t, rig.dir, "runners.star", "agents(max_concurrent = 0)\n"+validRunners)

	code, stdout, stderr := rig.execute(t.Context(), "serve")

	assert.Equal(t, 2, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, "agents.max_concurrent must be 1 or more")
	assert.Zero(t, rig.engines, "a config with problems opens no engine")
}

func TestServe_TheHelpSaysTheEngineAppliesTheReviewPollAndStartsEachSentenceWithASpace(t *testing.T) {
	t.Parallel()

	rig := newRig(t)

	code, stdout, _ := rig.execute(t.Context(), "serve", "--help")

	assert.Equal(t, 0, code)
	assert.Contains(t, stdout, "applies the review poll and waits. A beehest run on the same state folder")
	assert.NotContains(t, stdout, "project schedules")
}

// stopServe sends SIGTERM to the process and returns the result of the serve command.
func stopServe(t *testing.T, done <-chan serveResult) serveResult {
	t.Helper()

	signalSelf(t, syscall.SIGTERM)

	select {
	case got := <-done:
		return got
	case <-time.After(serveWait):
		t.Fatal("serve did not end after SIGTERM")
	}

	return serveResult{}
}

func TestServe_ReplacesStaleStubsBeforeTheEngineStarts(t *testing.T) { //nolint:paralleltest // a signal reaches every running serve command
	rig := newRig(t)
	rig.runner.launched = make(chan struct{})
	stub := staleStub(t, rig)

	var atLaunch string

	rig.runner.onLaunch = func() { atLaunch = readText(t, stub) }

	done := startServe(t, rig)
	waitFor(t, rig.runner.launched, "Launch")
	got := stopServe(t, done)

	assert.Equal(t, 0, got.code, got.stderr)
	assert.Equal(t, binaryStub(t), atLaunch, "the stub is replaced before the engine launches")
	assert.FileExists(t, filepath.Join(rig.dir, stubgen.FolderName, filepath.FromSlash(stubgen.JSONFile)))
	assert.NotContains(t, got.stderr, "not refreshed")
}

func TestServe_AFolderThatAnotherEngineOwnsWritesNoStubs(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.engineOf = func() error { return flow.ErrStateBusy }
	stub := staleStub(t, rig)

	code, _, stderr := rig.execute(t.Context(), "serve")

	require.Equal(t, 1, code)
	assert.Contains(t, stderr, "another beehest engine owns this state folder")
	assert.Equal(t, "old\n", readText(t, stub), "a refused serve leaves the stub as it is")
	assert.NoFileExists(t, filepath.Join(rig.dir, stubgen.FolderName, filepath.FromSlash(stubgen.JSONFile)))
}

func TestServe_AStubsFolderThatCannotBeWrittenWarnsAndTheEngineStarts(t *testing.T) { //nolint:paralleltest // a signal reaches every running serve command
	rig := newRig(t)
	rig.runner.launched = make(chan struct{})
	folder := blockedStubsFolder(t, rig)

	done := startServe(t, rig)
	waitFor(t, rig.runner.launched, "Launch")
	got := stopServe(t, done)

	assert.Equal(t, 0, got.code, got.stderr)
	assert.Contains(t, got.stderr, "the editor stubs in "+folder+" are not refreshed")
	assert.Equal(t, 1, rig.engines, "the engine opens after the warning")
}
