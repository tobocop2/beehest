package landlock

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	ll "github.com/landlock-lsm/go-landlock/landlock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/sandbox"
)

const (
	scriptMode = 0o700
	runTimeout = time.Minute
)

func withABI(abi int, err error) Enforcer {
	e := New()
	e.abi = func() (int, error) { return abi, err }

	return e
}

// asHelper makes e start program in the place of the helper, as a stand-in for a child that the kernel or the container lets confine, or not.
func asHelper(e Enforcer, program string) Enforcer {
	e.executable = func() (string, error) { return program, nil }

	return e
}

func TestCheck_AChildThatCannotApplyTheConfinementMakesTheEnforcerUnavailableAtAnyABI(t *testing.T) {
	t.Parallel()

	for _, abi := range []int{8, 9, 11} {
		// The shell rejects the helper argument and exits at once, as the helper exits 125 when the kernel rejects the filter or the Landlock configuration.
		err := asHelper(withABI(abi, nil), "/bin/sh").Check()
		require.ErrorIs(t, err, sandbox.ErrUnavailable, "ABI %d", abi)
		require.ErrorContains(t, err, "cannot apply the confinement here")

		require.NoError(t, asHelper(withABI(abi, nil), "/bin/true").Check(), "a child that confines and runs gives no reason to refuse, ABI %d", abi)
	}
}

func TestCheck_TheProbeRunsTheRealHelperUnderTheFilterAndTheRulesOfThisKernel(t *testing.T) {
	t.Parallel()

	abi, err := ABI()
	if err != nil || abi < minABI {
		t.Skip("this kernel cannot run the enforcer")
	}

	require.NoError(t, New().Check())
}

func TestCheck_AnExecutableOrAPlanThatCannotBeMadeIsReportedAsUnavailable(t *testing.T) {
	t.Parallel()

	e := withABI(8, nil)
	e.executable = func() (string, error) { return "", errors.New("no executable") }
	require.ErrorIs(t, e.Check(), sandbox.ErrUnavailable)

	e = withABI(8, nil)
	e.marshal = func(any) ([]byte, error) { return nil, errors.New("no plan") }
	require.ErrorContains(t, e.Check(), "no plan")

	e = withABI(8, nil)
	e.pipe = func() (*os.File, *os.File, error) { return nil, nil, errors.New("no pipe") }
	require.ErrorContains(t, e.Check(), "no pipe")
}

func TestCheck_TheRefusalHoldsWhatTheHelperPrinted(t *testing.T) {
	t.Parallel()

	stub := filepath.Join(t.TempDir(), "stub")
	require.NoError(t, exectest.Write(stub, "#!/bin/sh\necho the kernel refused the rules >&2\nexit 125\n"))

	err := asHelper(withABI(8, nil), stub).Check()
	require.ErrorIs(t, err, sandbox.ErrUnavailable)
	require.ErrorContains(t, err, "the kernel refused the rules")
}

func TestCheck_ABIBelow4IsRefusedBecauseTheKernelCannotLimitTCPConnect(t *testing.T) {
	t.Parallel()

	assert.Equal(t, Name, New().Name())

	err := withABI(3, nil).Check()
	require.ErrorIs(t, err, sandbox.ErrUnavailable)
	require.ErrorContains(t, err, "ABI 3")
	require.ErrorContains(t, err, "limit TCP connect")

	require.NoError(t, asHelper(withABI(4, nil), "/bin/true").Check())
	require.NoError(t, asHelper(withABI(8, nil), "/bin/true").Check())
}

func TestEnforcer_APlanWithLoopbackPortsOnAKernelBelowNetworkABI4IsRefusedWithANote(t *testing.T) {
	t.Parallel()

	err := withABI(3, nil).Check()
	require.ErrorIs(t, err, sandbox.ErrUnavailable, "the runner asks Check before a confined step, so the step does not start")
	require.ErrorContains(t, err, "beehest needs ABI 4 (Linux 6.7)", "the note names the kernel to use")

	tool := script(t, t.TempDir(), "tool")
	old := fakeSystem{abiIs: 3}
	_, err = becomeCommand(planOf(`{"plan":{"loopback":[47311]},"argv":["`+tool+`"],"env":[]}`), old.system())
	require.NoError(t, err)
	assert.Equal(t, ll.V4, old.config, "the helper asks for the TCP rules of ABI 4 with no best effort, which a kernel below ABI 4 refuses, and the command never runs then")
}

func TestCheck_AKernelWithoutLandlockIsRefusedWithTheKernelVersionToUse(t *testing.T) {
	t.Parallel()

	failure := errors.New("function not implemented")

	err := withABI(0, failure).Check()
	require.ErrorIs(t, err, sandbox.ErrUnavailable)
	require.ErrorIs(t, err, failure)
	assert.ErrorContains(t, err, "Linux 6.7 or later")
}

func exitOf(t *testing.T, line string) *exec.ExitError {
	t.Helper()

	err := exec.CommandContext(t.Context(), "sh", "-c", line).Run() //nolint:gosec // a test runs sh on a fixed line
	require.Error(t, err)

	var exited *exec.ExitError
	require.ErrorAs(t, err, &exited)

	return exited
}

func TestCodeOf_AnExitCodePassesThroughAndASignalGives128PlusItsNumber(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 7, codeOf(exitOf(t, "exit 7")))
	assert.Equal(t, 128+9, codeOf(exitOf(t, "kill -9 $$")))
}

func script(t *testing.T, dir, name string) string {
	t.Helper()

	path := filepath.Join(dir, name)
	require.NoError(t, exectest.Write(path, "#!/bin/sh\n"))

	return path
}

func TestFindProgram_FollowsThePathOfTheCommandAndNeverThePathOfBeehest(t *testing.T) {
	t.Parallel()

	first, second := t.TempDir(), t.TempDir()
	onlyFirst := script(t, first, "only-first")
	onlySecond := script(t, second, "only-second")

	found, err := findProgram("only-second", []string{"HOME=/h", "PATH=" + first + ":" + second})
	require.NoError(t, err)
	assert.Equal(t, onlySecond, found, "a later folder of PATH is searched")

	found, err = findProgram("only-first", []string{"PATH=" + first})
	require.NoError(t, err)
	assert.Equal(t, onlyFirst, found)

	found, err = findProgram(onlyFirst, nil)
	require.NoError(t, err)
	assert.Equal(t, onlyFirst, found, "a name with a slash is taken as it is")

	_, err = findProgram(filepath.Join(first, "missing"), nil)
	require.Error(t, err)

	for _, env := range [][]string{{"PATH=" + first}, {"PATH="}, {"HOME=/h"}, nil} {
		_, err = findProgram("sh", env)
		var missing *exec.Error
		require.ErrorAs(t, err, &missing, "env %v finds no sh", env)
		assert.Equal(t, "sh", missing.Name)
		assert.ErrorIs(t, err, exec.ErrNotFound)
	}
}

func TestRestrict_OneRulePerPathAndOneForTheProxyPortAndAKernelFailureIsReported(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	file := script(t, dir, "tool")
	plan := sandbox.Plan{Read: []string{dir, file, filepath.Join(dir, "missing")}, Write: []string{dir}}

	var got []ll.Rule

	capture := func(rules ...ll.Rule) error {
		got = rules

		return nil
	}

	require.NoError(t, restrict(spec{Plan: plan, Port: 8080}, capture))
	assert.Len(t, got, 5, "three reads, one write, and the proxy port")

	require.NoError(t, restrict(spec{Plan: plan}, capture))
	assert.Len(t, got, 4, "no proxy port, no connect rule")

	failure := errors.New("the kernel said no")
	err := restrict(spec{Plan: plan}, func(...ll.Rule) error { return failure })
	require.ErrorIs(t, err, failure)
	assert.ErrorContains(t, err, "apply the Landlock rules")
}

func TestRuleset_APlanWithLoopbackPortsGrantsBindAndConnectOnThosePortsOnly(t *testing.T) {
	t.Parallel()

	var got []ll.Rule

	capture := func(rules ...ll.Rule) error {
		got = rules

		return nil
	}

	require.NoError(t, restrict(spec{Plan: sandbox.Plan{Loopback: []int{4101, 4102}, Listen: 4103}, Port: 8080}, capture))
	assert.Equal(t, []ll.Rule{ll.ConnectTCP(8080), ll.ConnectTCP(4101), ll.ConnectTCP(4102), ll.BindTCP(4103), ll.ConnectTCP(4103)}, got,
		"the proxy port and each loopback port for connect, and the port that the command listens on for bind and connect")

	require.NoError(t, restrict(spec{Plan: sandbox.Plan{}}, capture))
	assert.Empty(t, got, "a plan with no loopback port and no proxy grants no port")
}

func TestRules_AFolderAndAFileGetTheirOwnKindOfRule(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	file := script(t, dir, "tool")

	// kind is the text of a rule with no path in it.
	kind := func(rule ll.FSRule, path string) string {
		require.Contains(t, rule.String(), path)

		return strings.ReplaceAll(rule.String(), path, "")
	}

	files, err := openWrites([]string{dir, filepath.Join(dir, "missing"), file})
	require.NoError(t, err)
	t.Cleanup(func() { closeAll(files) })
	require.Len(t, files, 2, "a path that is missing gets no rule")

	folder, single := kind(writeRule(files[0]), fmt.Sprintf("/proc/self/fd/%d", files[0].Fd())), kind(writeRule(files[1]), fmt.Sprintf("/proc/self/fd/%d", files[1].Fd()))
	assert.NotEqual(t, folder, single)
	assert.NotEqual(t, kind(readRule(dir), dir), kind(readRule(file), file))
	assert.NotEqual(t, kind(readRule(dir), dir), folder)
	assert.True(t, isFolder(filepath.Join(dir, "missing")), "a path that does not exist yet is taken as a folder, and the rule ignores it while it is missing")
}

func TestRestrict_AWritePathThatIsALinkGetsNoRule(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	link := filepath.Join(dir, "link")
	require.NoError(t, os.Symlink(t.TempDir(), link))

	err := restrict(spec{Plan: sandbox.Plan{Write: []string{dir, link}}}, func(...ll.Rule) error {
		assert.Fail(t, "no rule applies")

		return nil
	})
	require.ErrorIs(t, err, sandbox.ErrLinkedPath)
	assert.ErrorContains(t, err, link)
}

// fakeSystem records what the helper asked of the kernel.
type fakeSystem struct {
	abiIs      int
	abiBy      error
	filteredAt []int
	filterBy   error
	config     ll.Config
	restricted bool
	executed   []string
	restrictBy error
	executeBy  error
}

func (f *fakeSystem) system() system {
	return system{
		abi: func() (int, error) { return f.abiIs, f.abiBy },
		filter: func(abi int) error {
			f.filteredAt = append(f.filteredAt, abi)

			return f.filterBy
		},
		restrict: func(cfg ll.Config, _ ...ll.Rule) error {
			f.restricted = true
			f.config = cfg

			return f.restrictBy
		},
		execve: func(program string, argv, _ []string) error {
			f.executed = append([]string{program}, argv...)

			return f.executeBy
		},
	}
}

// planOf is a spec text as the helper reads it from its descriptor.
func planOf(raw string) io.ReadCloser { return io.NopCloser(strings.NewReader(raw)) }

// unclosable is a spec that reads and then fails to close.
type unclosable struct{ io.Reader }

func (unclosable) Close() error { return errors.New("close refused") }

func TestBecomeCommand_ABadPlanOrAMissingProgramOrAFailedRestrictRunsNoCode(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	tool := script(t, dir, "tool")
	plan := `{"argv":["` + tool + `","a"],"env":[]}`

	cases := []struct {
		name     string
		raw      string
		fake     fakeSystem
		wantCode int
		wantText string
	}{
		{"text that is not a plan", "not json", fakeSystem{}, helperFailed, "read the sandbox plan"},
		{"a plan without a command", `{"argv":[]}`, fakeSystem{}, helperFailed, "has no command"},
		{"a program that is not found", `{"argv":["no-such-program"],"env":["PATH=` + dir + `"]}`, fakeSystem{}, notFound, "no-such-program"},
		{"a kernel that refuses the rules", plan, fakeSystem{restrictBy: errors.New("refused")}, helperFailed, "refused"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			code, err := becomeCommand(planOf(c.raw), c.fake.system())
			assert.Equal(t, c.wantCode, code)
			require.ErrorContains(t, err, c.wantText)
			assert.Empty(t, c.fake.executed, "the command did not start")
		})
	}

	open := fakeSystem{}
	code, err := becomeCommand(unclosable{strings.NewReader(plan)}, open.system())
	assert.Equal(t, helperFailed, code)
	require.ErrorContains(t, err, "close refused", "a descriptor of the spec that does not close must not reach the command")
	assert.Empty(t, open.executed)

	refused := fakeSystem{restrictBy: errors.New("refused")}
	_, err = becomeCommand(planOf(plan), refused.system())
	require.Error(t, err)
	assert.True(t, refused.restricted)

	missing := fakeSystem{}
	_, err = becomeCommand(planOf(`{"argv":["no-such-program"],"env":["PATH=`+dir+`"]}`), missing.system())
	require.Error(t, err)
	assert.False(t, missing.restricted, "a program that is not found is reported before any rule is applied")
}

func TestConfigFor_FromABI9TheKernelClosesUnixSockets(t *testing.T) {
	t.Parallel()

	assert.Equal(t, ll.V9, configFor(9))
	assert.Equal(t, ll.V9, configFor(11))
	assert.Equal(t, ll.V4, configFor(8))
	assert.Equal(t, ll.V4, configFor(4))
}

func TestBecomeCommand_AtEveryABITheSocketFilterOfThatABILoadsFirstAndAFailureStopsTheCommand(t *testing.T) {
	t.Parallel()

	tool := script(t, t.TempDir(), "tool")
	plan := `{"argv":["` + tool + `"],"env":[]}`

	old := fakeSystem{abiIs: 8}
	_, err := becomeCommand(planOf(plan), old.system())
	require.NoError(t, err)
	assert.Equal(t, []int{8}, old.filteredAt, "ABI 8 does not govern unix sockets, and its filter refuses them")
	assert.Equal(t, ll.V4, old.config)

	newer := fakeSystem{abiIs: 9}
	_, err = becomeCommand(planOf(plan), newer.system())
	require.NoError(t, err)
	assert.Equal(t, []int{9}, newer.filteredAt, "Landlock's TCP rules see no MPTCP or SCTP socket at ABI 9 either, so the filter loads")
	assert.Equal(t, ll.V9, newer.config)

	for _, abi := range []int{8, 9} {
		broken := fakeSystem{abiIs: abi, filterBy: errors.New("no socket filter for this processor architecture")}
		code, err := becomeCommand(planOf(plan), broken.system())
		require.ErrorContains(t, err, "no socket filter", "ABI %d", abi)
		assert.Equal(t, helperFailed, code, "ABI %d", abi)
		assert.False(t, broken.restricted, "a command never runs without the filter, ABI %d", abi)
		assert.Empty(t, broken.executed, "ABI %d", abi)
	}

	blind := fakeSystem{abiBy: errors.New("no landlock")}
	code, err := becomeCommand(planOf(plan), blind.system())
	require.ErrorContains(t, err, "read the Landlock ABI")
	assert.Equal(t, helperFailed, code)
	assert.Empty(t, blind.executed)
}

func TestBecomeCommand_TheRulesApplyBeforeTheCommandReplacesTheHelper(t *testing.T) {
	t.Parallel()

	tool := script(t, t.TempDir(), "tool")
	failure := errors.New("exec failed")
	fake := fakeSystem{executeBy: failure}

	code, err := becomeCommand(planOf(`{"argv":["`+tool+`","a","b"],"env":["X=1"]}`), fake.system())
	require.ErrorIs(t, err, failure, "the error of exec is the error of the helper, since exec returns only on failure")
	assert.Equal(t, helperFailed, code)
	assert.True(t, fake.restricted)
	assert.Equal(t, []string{tool, tool, "a", "b"}, fake.executed)
}

// specDescriptor returns a copy of the read end of a pipe that holds text, for the helper to own and close.
func specDescriptor(t *testing.T, text string) uintptr {
	t.Helper()

	read, write, err := os.Pipe()
	require.NoError(t, err)

	_, err = write.WriteString(text)
	require.NoError(t, err)
	require.NoError(t, write.Close())

	fd, err := syscall.Dup(int(read.Fd()))
	require.NoError(t, err)
	require.NoError(t, read.Close())

	return uintptr(fd)
}

func TestRunHelper_APlanThatDoesNotReadWritesTheReasonToStderr(t *testing.T) {
	t.Parallel()

	var stderr bytes.Buffer

	code, helper := runIfHelper([]string{"beehest", helperArg}, specDescriptor(t, "not json"), bridgeFD, &stderr)
	assert.True(t, helper)
	assert.Equal(t, helperFailed, code)
	assert.Contains(t, stderr.String(), "beehest sandbox: read the sandbox plan")
	assert.Contains(t, stderr.String(), "The command did not start.")

	for _, args := range [][]string{{"beehest", helperArg, `{"argv":["true"]}`}, {"beehest"}, {"beehest", "version"}} {
		code, helper = RunHelper(args, &stderr)
		assert.False(t, helper, "%v: the helper takes its spec on a descriptor and no other argument", args)
		assert.Zero(t, code)
	}
}

// specStub writes a stand-in helper that prints its arguments on one line, then the spec it reads on its descriptor 3.
func specStub(t *testing.T) string {
	t.Helper()

	stub := filepath.Join(t.TempDir(), "stub")
	require.NoError(t, exectest.Write(stub, "#!/bin/sh\nprintf '%s\\n' \"$*\"\nexec /bin/cat <&3\n"))

	return stub
}

func TestRun_TheSpecReachesTheHelperOnItsDescriptorAndNotOnItsCommandLine(t *testing.T) {
	t.Parallel()

	big := strings.Repeat("x", 100000)
	plan := sandbox.Plan{Read: sandbox.SystemRead()}
	cmd := sandbox.Command{
		Argv: []string{"/bin/echo", "the words of the prompt"},
		Env:  []string{"PATH=/usr/bin:/bin", "CLAUDE_CODE_OAUTH_TOKEN=token-1235", "B1=" + big, "B2=" + big, "B3=" + big},
	}

	var out bytes.Buffer

	cmd.Stdout = &out

	code, err := asHelper(New(), specStub(t)).Run(t.Context(), plan, 8080, cmd)
	require.NoError(t, err)
	require.Zero(t, code)

	args, raw, found := strings.Cut(out.String(), "\n")
	require.True(t, found)
	assert.Equal(t, helperArg, args, "the command line of the helper holds no part of the spec")

	var got spec
	require.NoError(t, json.Unmarshal([]byte(raw), &got), "a spec of 300 KB, more than one argument or one pipe buffer holds, arrives whole")
	assert.Equal(t, spec{Plan: plan, Port: 8080, Argv: cmd.Argv, Env: cmd.Env}, got)
}

func TestRun_AHelperThatExitsWithoutReadingALargeSpecGivesItsExitCode(t *testing.T) {
	t.Parallel()

	stub := filepath.Join(t.TempDir(), "stub")
	require.NoError(t, exectest.Write(stub, "#!/bin/sh\nexit 3\n"))

	cmd := sandbox.Command{Argv: []string{"true"}, Env: []string{"B=" + strings.Repeat("x", 300000)}}

	code, err := asHelper(New(), stub).Run(t.Context(), sandbox.Plan{}, 0, cmd)
	require.NoError(t, err)
	assert.Equal(t, 3, code)
}

// openDescriptors counts the descriptors of this process.
func openDescriptors(t *testing.T) int {
	t.Helper()

	entries, err := os.ReadDir("/proc/self/fd")
	require.NoError(t, err)

	return len(entries)
}

func TestRun_TheEnforcerKeepsNoDescriptorOfThePipeAfterARun(t *testing.T) { //nolint:paralleltest // it counts the descriptors of the whole process
	e := asHelper(New(), "/bin/true")
	cmd := sandbox.Command{Argv: []string{"true"}}

	_, err := e.Run(t.Context(), sandbox.Plan{}, 0, cmd)
	require.NoError(t, err)

	before := openDescriptors(t)

	for range 5 {
		_, err := e.Run(t.Context(), sandbox.Plan{}, 0, cmd)
		require.NoError(t, err)
	}

	assert.Equal(t, before, openDescriptors(t))
}

func TestRun_ACommandWithAnEnvironmentOfThreeHundredKilobytesRuns(t *testing.T) {
	t.Parallel()

	e := runnable(t)
	big := strings.Repeat("x", 100000)

	var out bytes.Buffer

	cmd := sandbox.Command{
		Argv:   []string{"/bin/sh", "-c", "echo ${#B1} ${#B2} ${#B3}; for n in 0 3; do (true <&$n) 2>/dev/null && echo open$n; done; echo end"},
		Dir:    t.TempDir(),
		Env:    []string{"PATH=/usr/bin:/bin", "B1=" + big, "B2=" + big, "B3=" + big},
		Stdout: &out,
	}

	code, err := e.Run(t.Context(), sandbox.Plan{Read: sandbox.SystemRead(), Write: sandbox.SystemWrite()}, 0, cmd)
	require.NoError(t, err)
	assert.Zero(t, code)

	assert.Equal(t, "100000 100000 100000\nopen0\nend\n", out.String(), "standard input is open and the descriptor of the spec does not reach the command")
}

func runnable(t *testing.T) Enforcer {
	t.Helper()

	e := New()
	if err := e.Check(); err != nil {
		t.Skipf("Landlock cannot run on this machine: %v", err)
	}

	return e
}

func run(t *testing.T, e Enforcer, ctx context.Context, line string, cmd sandbox.Command) (int, error) { //nolint:revive // the context follows the enforcer to read like Run
	t.Helper()

	cmd.Argv, cmd.Dir, cmd.Env = []string{"sh", "-c", line}, t.TempDir(), []string{"PATH=/usr/bin:/bin"}

	return e.Run(ctx, sandbox.Plan{Read: sandbox.SystemRead(), Write: sandbox.SystemWrite()}, 0, cmd)
}

func TestStart_ReturnsTheRunningHelperAndWaitGivesTheExitCodeOfTheCommand(t *testing.T) {
	t.Parallel()

	e := runnable(t)

	var out bytes.Buffer

	cmd := sandbox.Command{Argv: []string{"sh", "-c", "echo started; exit 7"}, Dir: t.TempDir(), Env: []string{"PATH=/usr/bin:/bin"}, Stdout: &out}

	child, err := e.Start(t.Context(), sandbox.Plan{Read: sandbox.SystemRead(), Write: sandbox.SystemWrite()}, 0, cmd)
	require.NoError(t, err)
	require.NotNil(t, child.Process, "the helper runs when Start returns")

	var exited *exec.ExitError

	require.ErrorAs(t, child.Wait(), &exited)
	assert.Equal(t, 7, codeOf(exited))
	assert.Equal(t, "started\n", out.String(), "the output of the command goes to the writer of the command")
}

// refusingWriter fails every write.
type refusingWriter struct{ err error }

func (w refusingWriter) Write([]byte) (int, error) { return 0, w.err }

func TestRun_AWriterThatFailsIsAnErrorOfTheWaitAndNotAnExitCode(t *testing.T) {
	t.Parallel()

	e := runnable(t)
	refused := errors.New("the disk is full")

	_, err := run(t, e, t.Context(), "echo output", sandbox.Command{Stdout: refusingWriter{refused}})
	require.ErrorIs(t, err, refused)
	require.ErrorContains(t, err, "wait for the sandbox helper")
}

func TestRun_TheExitCodeOfTheCommandPassesThroughAndItsOutputGoesToTheWriters(t *testing.T) {
	t.Parallel()

	e := runnable(t)

	var out, errOut bytes.Buffer

	code, err := run(t, e, t.Context(), "echo to-out; echo to-err >&2; exit 7", sandbox.Command{Stdout: &out, Stderr: &errOut})
	require.NoError(t, err)
	assert.Equal(t, 7, code)
	assert.Equal(t, "to-out\n", out.String())
	assert.Equal(t, "to-err\n", errOut.String())

	code, err = run(t, e, t.Context(), "echo dropped; exit 0", sandbox.Command{})
	require.NoError(t, err)
	assert.Zero(t, code, "a command with no writers still runs")

	code, err = run(t, e, t.Context(), "no-such-program-here", sandbox.Command{})
	require.NoError(t, err)
	assert.Equal(t, notFound, code)

	code, err = run(t, e, t.Context(), "kill -9 $$", sandbox.Command{})
	require.NoError(t, err)
	assert.Equal(t, 128+9, code, "a signal gives 128 plus its number")
}

func TestRun_ACanceledContextKillsTheWholeGroupOfTheCommand(t *testing.T) {
	t.Parallel()

	e := runnable(t)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var out syncBuffer

	type result struct {
		code int
		err  error
	}

	done := make(chan result, 1)

	go func() {
		code, err := run(t, e, ctx, "sleep 30 & echo $!; wait", sandbox.Command{Stdout: &out})
		done <- result{code, err}
	}()

	// The cancel waits until the command prints the pid of its child, so the group exists before it dies, however long the helper took to start.
	var child int

	require.Eventually(t, func() bool {
		pid, err := strconv.Atoi(strings.TrimSpace(out.String()))
		child = pid

		return err == nil
	}, 20*time.Second, 5*time.Millisecond, "the command did not print the pid of its child")

	cancel()

	select {
	case got := <-done:
		require.NoError(t, got.err)
		assert.Equal(t, 128+9, got.code)
	case <-time.After(runTimeout / 2):
		t.Fatal("the command outlived its canceled context")
	}

	// The background sleep dies with the group. The wait is for the signal to land, and it ends at once when the child is gone.
	assert.Eventually(t, func() bool { return errors.Is(syscall.Kill(child, 0), syscall.ESRCH) }, 20*time.Second, 10*time.Millisecond, "the background sleep is still alive")
}

// syncBuffer is a writer that the test reads while the command still writes to it.
type syncBuffer struct {
	mu   sync.Mutex
	data bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.data.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.data.String()
}

func TestRun_AHelperThatCannotStartIsAnErrorAndRunsNoCommand(t *testing.T) {
	t.Parallel()

	missing := errors.New("no path")
	e := New()
	e.executable = func() (string, error) { return "", missing }

	_, err := run(t, e, t.Context(), "exit 0", sandbox.Command{})
	require.ErrorIs(t, err, missing)
	require.ErrorContains(t, err, "find the beehest program")

	e = New()
	e.executable = func() (string, error) { return filepath.Join(t.TempDir(), "gone"), nil }

	_, err = run(t, e, t.Context(), "exit 0", sandbox.Command{})
	require.ErrorContains(t, err, "start the sandbox helper")
	require.ErrorIs(t, err, fs.ErrNotExist, "the error names why the helper did not start")

	unwritable := errors.New("no encoding")
	e = New()
	e.marshal = func(any) ([]byte, error) { return nil, unwritable }

	_, err = run(t, e, t.Context(), "exit 0", sandbox.Command{})
	require.ErrorIs(t, err, unwritable)
	require.ErrorContains(t, err, "write the sandbox plan")

	noPipe := errors.New("too many open files")
	e = New()
	e.pipe = func() (*os.File, *os.File, error) { return nil, nil, noPipe }

	_, err = run(t, e, t.Context(), "exit 0", sandbox.Command{})
	require.ErrorIs(t, err, noPipe)
	require.ErrorContains(t, err, "open the pipe for the sandbox plan")
}
