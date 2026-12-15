package landlock_test

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/landlock"
)

// socketMarker is the argument that makes TestHelperProcess_MakesTheSocketsItIsGiven act as the confined command.
const socketMarker = "beehest-socket-child"

// rowPrefix starts each line that the confined command prints for one socket.
const rowPrefix = "socket-row "

// opened is the result of a row whose socket was made and whose bind or connect succeeded.
const opened = "ok"

// socketKind is one socket(2) family, type and protocol that the confined command asks for.
type socketKind struct {
	name     string
	family   int
	sotype   int
	protocol int
}

func (k socketKind) arg() string {
	return fmt.Sprintf("%s:%d:%d:%d", k.name, k.family, k.sotype, k.protocol)
}

// plainTCP is the TCP socket that Landlock's TCP rules cover on every ABI.
func plainTCP() socketKind {
	return socketKind{name: "tcp", family: unix.AF_INET, sotype: unix.SOCK_STREAM, protocol: 0}
}

// mptcp is the multipath TCP socket, a stream socket of the internet family with protocol IPPROTO_MPTCP.
func mptcp() socketKind {
	return socketKind{name: "mptcp", family: unix.AF_INET, sotype: unix.SOCK_STREAM, protocol: unix.IPPROTO_MPTCP}
}

// otherKinds are the stream and packet kinds of the internet families that Landlock's TCP rules do not cover on a kernel with Linux commit 854277e2cc8c.
func otherKinds() []socketKind {
	return []socketKind{
		{"sctp-stream", unix.AF_INET, unix.SOCK_STREAM, unix.IPPROTO_SCTP},
		{"sctp-seqpacket", unix.AF_INET, unix.SOCK_SEQPACKET, unix.IPPROTO_SCTP},
		{"smc-inet", unix.AF_INET, unix.SOCK_STREAM, unix.IPPROTO_SMC},
		{"smc-family", unix.AF_SMC, unix.SOCK_STREAM, 0},
	}
}

// host names the kernel, the Landlock ABI and the MPTCP switch of this machine, for the messages of the tests.
func host(t *testing.T) string {
	t.Helper()

	var name unix.Utsname
	require.NoError(t, unix.Uname(&name))

	abi, err := landlock.ABI()
	enabled, readErr := os.ReadFile("/proc/sys/net/mptcp/enabled")

	where := fmt.Sprintf("kernel %s, Landlock ABI %d (error: %v), net.mptcp.enabled=%q (error: %v)",
		unix.ByteSliceToString(name.Release[:]), abi, err, strings.TrimSpace(string(enabled)), readErr)
	t.Log(where)

	return where
}

// listener opens a TCP listener on a free port of 127.0.0.1 that the test process holds outside the sandbox, and returns its port.
func listener(t *testing.T) int {
	t.Helper()

	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() }) // the test is over and the port goes back to the kernel either way

	addr, ok := l.Addr().(*net.TCPAddr) // a tcp4 listener has a TCP address
	require.True(t, ok)

	return addr.Port
}

// confinedSockets runs the test binary under the enforcer as the command of plan, with the proxy port proxyPort. The command makes each kind of socket and
// binds it to, or connects it to, 127.0.0.1:port. It returns the result of each kind by name.
func confinedSockets(t *testing.T, plan sandbox.Plan, proxyPort int, action string, port int, kinds ...socketKind) map[string]string {
	t.Helper()

	e := landlock.New()
	if err := e.Check(); err != nil {
		t.Skipf("Landlock cannot run on this machine: %v", err)
	}

	self, err := os.Executable()
	require.NoError(t, err)

	// A test binary built for coverage makes a temporary folder when it exits, so the command gets one inside the plan.
	scratch := t.TempDir()
	plan.Read = append(plan.Read, filepath.Dir(self))
	plan.Write = append(plan.Write, scratch)
	argv := []string{self, "-test.v", "-test.run=^TestHelperProcess_MakesTheSocketsItIsGiven$", socketMarker, action, strconv.Itoa(port)}

	for _, k := range kinds {
		argv = append(argv, k.arg())
	}

	var out bytes.Buffer

	code, err := e.Run(t.Context(), plan, proxyPort, sandbox.Command{Argv: argv, Dir: scratch, Env: []string{"PATH=/usr/bin:/bin", "TMPDIR=" + scratch}, Stdout: &out, Stderr: &out})
	require.NoError(t, err)
	require.Zero(t, code, out.String())

	results := rows(out.String())
	for _, k := range kinds {
		t.Logf("socket-result proxy=%d %s port=%d kind=%s result=%s", proxyPort, action, port, k.name, results[k.name])
	}

	return results
}

// rows reads the result of each kind from what the confined command printed.
func rows(out string) map[string]string {
	results := map[string]string{}

	for line := range strings.Lines(out) {
		_, row, found := strings.Cut(line, rowPrefix)
		if name, result, ok := strings.Cut(strings.TrimSpace(row), " "); found && ok {
			results[name] = result
		}
	}

	return results
}

// noNetwork is a plan with no network: no proxy port, so the Landlock rules grant no TCP bind and no TCP connect.
func noNetwork() sandbox.Plan {
	return sandbox.Plan{Read: sandbox.SystemRead(), Write: sandbox.SystemWrite()}
}

// direct is a plan with network: the Landlock rules grant TCP connect to the proxy port and to no other.
func direct() sandbox.Plan {
	plan := noNetwork()
	plan.Network = true

	return plan
}

// closed reports whether result is a refusal: socket(2) failed, or Landlock refused the bind or connect with EACCES. Any other result, such as
// connect:ECONNREFUSED, means the packet left the sandbox.
func closed(result, action string) bool {
	return strings.HasPrefix(result, "socket:") || result == action+":EACCES"
}

func expectClosed(t *testing.T, results map[string]string, action, where string, kinds ...socketKind) {
	t.Helper()

	for _, k := range kinds {
		result, ok := results[k.name]
		if assert.True(t, ok, "the command printed no row for %s: %v (%s)", k.name, results, where) {
			assert.True(t, closed(result, action), "a %s socket got past the Landlock rules of the plan: %s (%s)", k.name, result, where)
		}
	}
}

func TestEnforcer_AnMPTCPSocketCannotBindAPortOnAPlanWithNoNetwork(t *testing.T) {
	t.Parallel()

	where := host(t)
	results := confinedSockets(t, noNetwork(), 0, "bind", 0, mptcp())
	expectClosed(t, results, "bind", where, mptcp())
}

func TestEnforcer_AnMPTCPSocketCannotConnectPastTheProxyOnADirectPlan(t *testing.T) {
	t.Parallel()

	where := host(t)
	results := confinedSockets(t, direct(), listener(t), "connect", listener(t), mptcp())
	expectClosed(t, results, "connect", where, mptcp())
}

func TestEnforcer_AnSCTPOrSMCSocketCannotBindOrConnectPastThePlan(t *testing.T) {
	t.Parallel()

	where := host(t)
	expectClosed(t, confinedSockets(t, noNetwork(), 0, "bind", 0, otherKinds()...), "bind", where, otherKinds()...)
	expectClosed(t, confinedSockets(t, direct(), listener(t), "connect", listener(t), otherKinds()...), "connect", where, otherKinds()...)
}

func TestEnforcer_APlainTCPSocketConnectsToTheProxyPortOnlyAndBindsNothing(t *testing.T) {
	t.Parallel()

	where := host(t)
	proxy := listener(t)

	bound := confinedSockets(t, noNetwork(), 0, "bind", 0, plainTCP())
	assert.Equal(t, "bind:EACCES", bound[plainTCP().name], "a plain TCP bind on a plan with no network (%s)", where)

	other := confinedSockets(t, direct(), proxy, "connect", listener(t), plainTCP())
	assert.Equal(t, "connect:EACCES", other[plainTCP().name], "a plain TCP connect to a port that is not the proxy (%s)", where)

	reached := confinedSockets(t, direct(), proxy, "connect", proxy, plainTCP())
	assert.Equal(t, opened, reached[plainTCP().name], "a plain TCP connect to the proxy port (%s)", where)
}

// TestHelperProcess_MakesTheSocketsItIsGiven is the confined command of the tests above. Its arguments after the marker are the action (bind or connect),
// the port on 127.0.0.1, and one name:family:type:protocol per socket. It prints one row per socket and always passes.
func TestHelperProcess_MakesTheSocketsItIsGiven(t *testing.T) {
	t.Parallel()

	at := slices.Index(os.Args, socketMarker)
	if at < 0 || len(os.Args) < at+3 {
		t.Skip("runs only as the confined command of the tests above")
	}

	action := os.Args[at+1]
	port, err := strconv.Atoi(os.Args[at+2])
	require.NoError(t, err)

	for _, arg := range os.Args[at+3:] {
		k := parseKind(t, arg)
		t.Logf("%s%s %s", rowPrefix, k.name, attemptSocket(k, action, port))
	}
}

func parseKind(t *testing.T, arg string) socketKind {
	t.Helper()

	parts := strings.Split(arg, ":")
	require.Len(t, parts, 4, arg)

	numbers := make([]int, 0, len(parts)-1)

	for _, part := range parts[1:] {
		n, err := strconv.Atoi(part)
		require.NoError(t, err, arg)

		numbers = append(numbers, n)
	}

	return socketKind{name: parts[0], family: numbers[0], sotype: numbers[1], protocol: numbers[2]}
}

// attemptSocket makes the socket and binds or connects it to 127.0.0.1:port. It returns ok, or the step that failed and its error number.
func attemptSocket(k socketKind, action string, port int) string {
	fd, err := unix.Socket(k.family, k.sotype, k.protocol)
	if err != nil {
		return "socket:" + errnoName(err)
	}
	defer func() { _ = unix.Close(fd) }() // a probe socket; the process exits next

	addr := &unix.SockaddrInet4{Port: port, Addr: [4]byte{127, 0, 0, 1}}

	step := unix.Bind
	if action == "connect" {
		step = unix.Connect
	}

	if err := step(fd, addr); err != nil {
		return action + ":" + errnoName(err)
	}

	return opened
}

func errnoName(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return unix.ErrnoName(errno)
	}

	return err.Error()
}
