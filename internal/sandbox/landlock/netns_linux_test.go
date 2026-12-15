//go:build linux

package landlock_test

import (
	"bytes"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/contract"
	"github.com/tobocop2/beehest/internal/sandbox/landlock"
)

// needNamespace skips the test on a machine where Landlock cannot run or bubblewrap cannot make a network namespace.
func needNamespace(t *testing.T) {
	t.Helper()

	if err := landlock.New().Check(); err != nil {
		t.Skipf("Landlock cannot run on this machine: %v", err)
	}

	if out, err := exec.CommandContext(t.Context(), "bwrap", "--dev-bind", "/", "/", "--unshare-net", "true").CombinedOutput(); err != nil {
		t.Skipf("bubblewrap cannot make a network namespace on this machine: %v: %s", err, out)
	}
}

// greeter listens on address and writes word to each connection. It returns the port.
func greeter(t *testing.T, address, word string) int {
	t.Helper()

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", address)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	go greet(ln, word)

	addr, ok := ln.Addr().(*net.TCPAddr)
	require.True(t, ok, "a tcp listener has a tcp address")

	return addr.Port
}

// lanAddress returns an IPv4 address of this machine that is not a loopback address, or skips the test.
func lanAddress(t *testing.T) string {
	t.Helper()

	addrs, err := net.InterfaceAddrs()
	require.NoError(t, err)

	for _, addr := range addrs {
		if ipnet, ok := addr.(*net.IPNet); ok && ipnet.IP.To4() != nil && !ipnet.IP.IsLoopback() {
			return ipnet.IP.String()
		}
	}

	t.Skip("this machine has no address but loopback, so a LAN connect has nothing to prove")

	return ""
}

// probePlan is the plan of a probe run: the system folders and the folder of the test binary.
func probePlan(t *testing.T) (string, sandbox.Plan) {
	t.Helper()

	self, err := os.Executable()
	require.NoError(t, err)

	return self, sandbox.Plan{Read: append(sandbox.SystemRead(), filepath.Dir(self)), Write: sandbox.SystemWrite()}
}

// holdingEnforcer returns the Landlock enforcer whose bind of the host port of the command gives a socket that the test bound first, and that port, so the
// test holds the port from the start.
func holdingEnforcer(t *testing.T) (landlock.Enforcer, int) {
	t.Helper()

	held, port := landlock.Bound(t)
	e := landlock.WithBind(landlock.New(), func(asked int) (*net.TCPListener, error) {
		assert.Equal(t, port, asked, "the enforcer binds the listen port of the plan")

		return held, nil
	})

	return e, port
}

// runProbe runs the probe on the steps under the plan with the proxy port and returns what it printed, one answer for each step.
func runProbe(t *testing.T, plan sandbox.Plan, proxyPort int, steps ...string) []string {
	t.Helper()

	self, base := probePlan(t)
	plan.Read, plan.Write = base.Read, base.Write

	var out, errOut bytes.Buffer

	code, err := landlock.New().Run(t.Context(), plan, proxyPort, sandbox.Command{Argv: append([]string{self, contract.ProbeArg}, steps...), Dir: "/", Env: []string{"PATH=/usr/bin:/bin"}, Stdout: &out, Stderr: &errOut})
	require.NoError(t, err)
	require.Zero(t, code, out.String()+errOut.String())

	answers := strings.Split(strings.TrimSpace(out.String()), "\n")
	for i, answer := range answers {
		_, answers[i], _ = strings.Cut(answer, "=")
	}

	return answers
}

func TestEnforcer_AGrantedLoopbackPortDoesNotReachALANAddress(t *testing.T) {
	t.Parallel()
	needNamespace(t)

	lan := lanAddress(t)
	port := greeter(t, "0.0.0.0:0", "host")
	onLAN, onLoopback := net.JoinHostPort(lan, strconv.Itoa(port)), "127.0.0.1:"+strconv.Itoa(port)

	require.Equal(t, "host", readLine(onLAN), "control: outside the sandbox the listener answers on the LAN address")

	granted := runProbe(t, sandbox.Plan{Loopback: []int{port}}, 0, "read:"+onLoopback, "read:"+onLAN, "dial:"+onLAN)
	assert.Equal(t, []string{"host", "refused", "refused"}, granted, "the granted port opens on the loopback address only")

	closed := runProbe(t, sandbox.Plan{}, 0, "read:"+onLoopback, "dial:"+onLAN)
	assert.Equal(t, []string{"refused", "refused"}, closed, "control: with no grant the port opens on no address")
}

func TestEnforcer_TheProxyAndAProviderPortAreReachedThroughTheBridge(t *testing.T) {
	t.Parallel()
	needNamespace(t)

	proxy, provider, other := greeter(t, "127.0.0.1:0", "proxy"), greeter(t, "127.0.0.1:0", "provider"), greeter(t, "127.0.0.1:0", "other")
	_, silent := landlock.Bound(t)

	got := runProbe(t, sandbox.Plan{Network: true, Loopback: []int{provider, silent}}, proxy,
		"read:127.0.0.1:"+strconv.Itoa(proxy), "read:127.0.0.1:"+strconv.Itoa(provider), "read:127.0.0.1:"+strconv.Itoa(other), "read:127.0.0.1:"+strconv.Itoa(silent))
	assert.Equal(t, []string{"proxy", "provider", "refused", "refused"}, got,
		"the proxy and the provider answer through the bridge; a port outside the plan and a port with no listener on the host give no answer")
}

func TestEnforcer_AServerInTheNamespaceIsReachedFromTheHostOnlyAfterItListens(t *testing.T) {
	t.Parallel()
	needNamespace(t)

	self, plan := probePlan(t)
	e, port := holdingEnforcer(t)
	address := "127.0.0.1:" + strconv.Itoa(port)
	plan.Listen = port

	stdin, feed := io.Pipe()

	var out, errOut bytes.Buffer

	child, err := e.Start(t.Context(), plan, 0, sandbox.Command{Argv: []string{self, contract.ProbeArg, "hold:" + address}, Dir: "/", Env: []string{"PATH=/usr/bin:/bin"}, Stdin: stdin, Stdout: &out, Stderr: &errOut})
	require.NoError(t, err)

	require.Never(t, func() bool { return contract.Dial(address) == nil }, 300*time.Millisecond, 50*time.Millisecond, "before the server listens, the port has no listener on the host")

	_, taken := (&net.ListenConfig{}).Listen(t.Context(), "tcp", address)
	require.Error(t, taken, "before the server listens, no other process takes the port on the host")

	_, err = io.WriteString(feed, "listen\n")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return readLine(address) == "held" }, 10*time.Second, 50*time.Millisecond, "the server answers on the loopback address of the host")

	require.NoError(t, feed.Close())
	require.NoError(t, child.Wait(), out.String()+errOut.String())
	assert.Equal(t, "hold:"+address+"=ok\n", out.String())
	require.Eventually(t, func() bool { return contract.Dial(address) != nil }, 10*time.Second, 50*time.Millisecond, "the port closes on the host when the server ends")
}

func TestStart_APlanWithALoopbackPortOnAMachineWithoutBubblewrapDoesNotStart(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	_, err := landlock.New().Start(t.Context(), sandbox.Plan{Loopback: []int{4101}}, 0, sandbox.Command{Argv: []string{"true"}})
	require.ErrorContains(t, err, "Install bubblewrap, then run the step again.")
}
