package flow

import (
	"bufio"
	"bytes"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/lockfile"
	"github.com/tobocop2/beehest/internal/step"
)

// The acceptance of the notice of a wait for probe.lock. A holder process takes the lock with lockfile.Open, not with the code under test,
// and a waiter process takes it through an entry of a command, with Options.Progress set to a log that stamps each line with the time it came.
// The waiter also stamps the start and the end of each wait in that log.
const (
	probeWaitGuard   = "probe-wait-helper"
	probeWaitNotice  = 3 * time.Second
	probeWaitSlack   = 200 * time.Millisecond
	probeWaitLong    = 5 * time.Second
	probeWaitShort   = time.Second
	probeWaitForever = -time.Millisecond
	probeWaitPoll    = 10 * time.Millisecond
	probeWaitLog     = "helper.log"
	probeWaitOpened  = "helper-opened"
	probeWaitStart   = "start"
	probeWaitTaken   = "taken"
	probeWaitSaid    = "said"
)

type probeWaitEntry struct {
	at   time.Time
	kind string
	text string
}

// stampLog is the Progress of the waiter. Each line goes into the log file with its time.
type stampLog struct {
	mu   sync.Mutex
	path string
}

func (l *stampLog) Write(p []byte) (int, error) {
	for line := range strings.SplitSeq(strings.TrimSuffix(string(p), "\n"), "\n") {
		if err := l.add(probeWaitSaid, line); err != nil {
			return 0, err
		}
	}

	return len(p), nil
}

func (l *stampLog) add(kind, text string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	file, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}

	_, err = fmt.Fprintf(file, "%d %s %s\n", time.Now().UnixNano(), kind, text)

	return errors.Join(err, file.Close())
}

// marked stamps the start of a wait, takes the lock with take, and stamps the end.
func (l *stampLog) marked(take func() error) error {
	if err := l.add(probeWaitStart, ""); err != nil {
		return err
	}

	if err := take(); err != nil {
		return err
	}

	return l.add(probeWaitTaken, "")
}

// TestProbeWaitHelper is the holder or the waiter of a row. It runs only in a child process that a row starts.
func TestProbeWaitHelper(t *testing.T) {
	t.Parallel()

	args := flag.Args()
	if len(args) < 3 || args[0] != probeWaitGuard {
		t.Skip("helper for the probe wait tests")
	}

	require.NoError(t, runProbeWaitHelper(t, args[1], args[2], args[3:]))
}

func runProbeWaitHelper(t *testing.T, mode, dir string, args []string) error {
	t.Helper()

	log := &stampLog{path: filepath.Join(dir, probeWaitLog)}

	switch mode {
	case "hold":
		return holdProbeFor(dir, args[0], args[1])
	case "client":
		return clientWaits(t, dir, log, args)
	case "engine":
		return engineWaits(t, dir, log)
	case "control":
		return controlSays(dir, log)
	}

	return fmt.Errorf("unknown helper mode %q", mode)
}

func readyFile(dir string, wait int) string {
	return filepath.Join(dir, "holder-ready-"+strconv.Itoa(wait))
}

func takenFile(dir string, wait int) string {
	return filepath.Join(dir, "waiter-taken-"+strconv.Itoa(wait))
}

func touch(path string) error { return os.WriteFile(path, nil, 0o600) }

func fileExists(path string) bool {
	_, err := os.Stat(path)

	return err == nil
}

func waitForFile(t *testing.T, path string) {
	t.Helper()

	deadline := time.Now().Add(time.Minute)
	for !fileExists(path) {
		require.True(t, time.Now().Before(deadline), "no file %s after a minute", path)
		time.Sleep(probeWaitPoll)
	}
}

// holdProbeFor takes probe.lock of dir, writes the ready file of the wait and holds the lock for ms milliseconds, or until it is killed when ms is negative.
func holdProbeFor(dir, wait, ms string) error {
	hold, err := strconv.Atoi(ms)
	if err != nil {
		return err
	}

	number, err := strconv.Atoi(wait)
	if err != nil {
		return err
	}

	held := lockfile.Open(filepath.Join(dir, probeLockName))
	if err := held.Lock(); err != nil {
		return err
	}

	if err := touch(readyFile(dir, number)); err != nil {
		return err
	}

	if hold < 0 {
		// The row kills this holder. A bare select would end the process as a deadlock.
		time.Sleep(time.Hour)
	}

	time.Sleep(time.Duration(hold) * time.Millisecond)

	return held.Unlock()
}

func probeWaitOptions(dir string) Options {
	return Options{StateDir: dir, Version: testVersion, MaxConcurrent: 1, MaxReviewConcurrent: 1, Env: map[string]string{}, Modules: []step.Module{StepModule()}}
}

// clientWaits opens a client, then waits args[1] times for probe.lock, each after the holder of that wait is ready: with underProbe, as a fork, a move and a gate command do, or with EngineRuns.
// args[0] is progress, or silent for a client with no Progress.
func clientWaits(t *testing.T, dir string, log *stampLog, args []string) error {
	t.Helper()

	opts := probeWaitOptions(dir)
	if args[0] == "progress" {
		opts.Progress = log
	}

	waits, err := strconv.Atoi(args[1])
	if err != nil {
		return err
	}

	client, err := OpenClient(t.Context(), opts, ReleaseDeps{})
	if err != nil {
		return err
	}

	err = touch(filepath.Join(dir, probeWaitOpened))
	for wait := 1; err == nil && wait <= waits; wait++ {
		waitForFile(t, readyFile(dir, wait))

		err = log.marked(func() error { return clientTake(client, args[2]) })
		if err == nil {
			err = touch(takenFile(dir, wait))
		}
	}

	return errors.Join(err, client.Close())
}

func clientTake(client *Client, how string) error {
	if how == "engine-runs" {
		_, err := client.EngineRuns()

		return err
	}

	return client.underProbe(func() error { return nil })
}

// engineWaits starts an engine after the holder is ready. The start takes probe.lock to claim the state folder.
func engineWaits(t *testing.T, dir string, log *stampLog) error {
	t.Helper()

	opts := probeWaitOptions(dir)
	opts.Progress = log

	if err := touch(filepath.Join(dir, probeWaitOpened)); err != nil {
		return err
	}

	waitForFile(t, readyFile(dir, 1))

	var engine *Engine

	err := log.marked(func() (err error) {
		engine, err = NewEngine(t.Context(), opts, Deps{})

		return err
	})
	if err != nil {
		return err
	}

	return engine.Shutdown(t.Context())
}

// controlSays writes a line that names probe.lock after the delay, during a wait. It is the positive control of the instrument.
func controlSays(dir string, log *stampLog) error {
	if err := touch(filepath.Join(dir, probeWaitOpened)); err != nil {
		return err
	}

	return log.marked(func() error {
		time.Sleep(probeWaitNotice + probeWaitSlack)

		_, err := fmt.Fprintln(log, "control line of", probeLockName)

		return err
	})
}

func probeWaitCommand(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()

	all := append([]string{"-test.run=^TestProbeWaitHelper$", "--", probeWaitGuard}, args...)

	return exec.CommandContext(t.Context(), os.Args[0], all...) //nolint:gosec // G204: the test binary runs itself
}

// startHelper starts a helper and returns the function that waits for its end. An error carries what the helper wrote.
func startHelper(t *testing.T, args ...string) (*exec.Cmd, func() error) {
	t.Helper()

	var out bytes.Buffer

	cmd := probeWaitCommand(t, args...)
	cmd.Stdout, cmd.Stderr = &out, &out
	require.NoError(t, cmd.Start())

	return cmd, func() error {
		if err := cmd.Wait(); err != nil {
			return fmt.Errorf("%w: %s", err, out.String())
		}

		return nil
	}
}

// startHolder starts the holder of a wait and returns when it holds probe.lock. The context of the test stops a holder that still runs at the end.
func startHolder(t *testing.T, dir string, wait int, hold time.Duration) *exec.Cmd {
	t.Helper()

	cmd, done := startHelper(t, "hold", dir, strconv.Itoa(wait), strconv.FormatInt(hold.Milliseconds(), 10))
	t.Cleanup(func() {
		if err := done(); err != nil {
			t.Logf("holder %d: %v", wait, err)
		}
	})
	waitForFile(t, readyFile(dir, wait))

	return cmd
}

// waitRow starts the waiter in a new state folder, then one holder for each hold, each after the waiter took the lock of the one before, and returns the log of the waiter.
func waitRow(t *testing.T, waiter []string, holds ...time.Duration) []probeWaitEntry {
	t.Helper()

	dir := t.TempDir()
	_, done := startHelper(t, append([]string{waiter[0], dir}, waiter[1:]...)...)
	waitForFile(t, filepath.Join(dir, probeWaitOpened))

	for i, hold := range holds {
		startHolder(t, dir, i+1, hold)

		if i+1 < len(holds) {
			waitForFile(t, takenFile(dir, i+1))
		}
	}

	require.NoError(t, done())

	return readProbeWaitLog(t, dir)
}

func readProbeWaitLog(t *testing.T, dir string) []probeWaitEntry {
	t.Helper()

	text, err := os.ReadFile(filepath.Join(dir, probeWaitLog)) //nolint:gosec // G304: the log of the helper in the folder of the test
	require.NoError(t, err)

	var entries []probeWaitEntry

	scanner := bufio.NewScanner(bytes.NewReader(text))
	for scanner.Scan() {
		fields := strings.SplitN(scanner.Text(), " ", 3)
		require.Len(t, fields, 3)
		nanos, err := strconv.ParseInt(fields[0], 10, 64)
		require.NoError(t, err)

		entries = append(entries, probeWaitEntry{at: time.Unix(0, nanos), kind: fields[1], text: fields[2]})
	}

	return entries
}

// requireNotices checks that each wait ended with the lock taken, that want lines were said, and that each names probe.lock and came during a wait, after the delay.
func requireNotices(t *testing.T, entries []probeWaitEntry, want int) {
	t.Helper()

	var (
		start               time.Time
		waiting             bool
		starts, taken, said int
	)

	for _, entry := range entries {
		switch entry.kind {
		case probeWaitStart:
			start, waiting = entry.at, true
			starts++
		case probeWaitTaken:
			waiting = false
			taken++
		case probeWaitSaid:
			said++

			assert.Contains(t, entry.text, probeLockName, "the notice names the lock")
			assert.True(t, waiting, "the notice comes during a wait, before the lock is taken")
			assert.GreaterOrEqual(t, entry.at.Sub(start), probeWaitNotice-probeWaitSlack, "the notice waits for the delay")
		}
	}

	require.Positive(t, starts, "the waiter waited")
	require.Equal(t, starts, taken, "each wait ends with the lock taken: the wait has no limit")
	assert.Equal(t, want, said, "lines on Progress: %v", entries)
}

func TestHoldProbe_TheInstrumentSeesALateLineDuringAWait(t *testing.T) {
	t.Parallel()

	requireNotices(t, waitRow(t, []string{"control"}), 1)
}

func TestHoldProbe_AWaitLongerThanTheDelayPrintsOneLine(t *testing.T) {
	t.Parallel()

	requireNotices(t, waitRow(t, []string{"client", "progress", "1", "under"}, probeWaitLong), 1)
}

func TestHoldProbe_AWaitShorterThanTheDelayPrintsNothing(t *testing.T) {
	t.Parallel()

	requireNotices(t, waitRow(t, []string{"client", "progress", "1", "under"}, probeWaitShort), 0)
}

func TestHoldProbe_AFreeLockPrintsNothing(t *testing.T) {
	t.Parallel()

	requireNotices(t, waitRow(t, []string{"client", "progress", "1", "under"}, 0), 0)
}

func TestHoldProbe_EachOfTwoLongWaitsPrintsItsOwnLine(t *testing.T) {
	t.Parallel()

	requireNotices(t, waitRow(t, []string{"client", "progress", "2", "under"}, probeWaitLong, probeWaitLong), 2)
}

func TestHoldProbe_TheCheckForAnEnginePrintsTheLine(t *testing.T) {
	t.Parallel()

	requireNotices(t, waitRow(t, []string{"client", "progress", "1", "engine-runs"}, probeWaitLong), 1)
}

func TestHoldProbe_TheStartOfAnEnginePrintsTheLine(t *testing.T) {
	t.Parallel()

	requireNotices(t, waitRow(t, []string{"engine"}, probeWaitLong), 1)
}

func TestHoldProbe_AClientWithNoProgressWaitsAndPrintsNothing(t *testing.T) {
	t.Parallel()

	requireNotices(t, waitRow(t, []string{"client", "silent", "1", "under"}, probeWaitLong), 0)
}

func TestHoldProbe_AHolderThatIsKilledEndsTheWait(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	_, done := startHelper(t, "client", dir, "progress", "1", "under")
	waitForFile(t, filepath.Join(dir, probeWaitOpened))

	holder := startHolder(t, dir, 1, probeWaitForever)
	time.Sleep(probeWaitLong)
	require.NoError(t, holder.Process.Kill())
	require.NoError(t, done())
	requireNotices(t, readProbeWaitLog(t, dir), 1)
}

// Every take of probe.lock is in one function, so the rows above reach each command that waits for it.
func TestHoldProbe_OneFunctionTakesTheProbeLock(t *testing.T) {
	t.Parallel()

	files, err := filepath.Glob("*.go")
	require.NoError(t, err)

	takes := map[string]int{}

	for _, name := range files {
		if !strings.HasSuffix(name, "_test.go") {
			countProbeLockTakes(t, name, takes)
		}
	}

	require.Len(t, takes, 1, "functions that call lockFile with probeLockName: %v", takes)

	for _, count := range takes {
		assert.Equal(t, 1, count, "calls of lockFile with probeLockName: %v", takes)
	}
}

func countProbeLockTakes(t *testing.T, name string, takes map[string]int) {
	t.Helper()

	file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
	require.NoError(t, err)

	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}

		ast.Inspect(fn, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok && isProbeLockFile(call) {
				takes[fn.Name.Name]++
			}

			return true
		})
	}
}

func isProbeLockFile(call *ast.CallExpr) bool {
	name, ok := call.Fun.(*ast.Ident)
	if !ok || name.Name != "lockFile" || len(call.Args) != 2 {
		return false
	}

	arg, ok := call.Args[1].(*ast.Ident)

	return ok && arg.Name == "probeLockName"
}
