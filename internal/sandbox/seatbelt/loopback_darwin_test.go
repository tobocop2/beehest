//go:build darwin

package seatbelt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/contract"
)

// TestMain lets the test binary act as the probe of the loopback tests and of the process information test.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == contract.ProbeArg {
		contract.Probe(os.Args[2:], os.Stdout, ownVerb)
		os.Exit(0)
	}

	os.Exit(m.Run())
}

// reusePort lets a socket bind a port that another socket with the same option holds.
func reusePort(fd uintptr) error {
	return syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEPORT, 1)
}

// ownVerb answers the probe verbs of this package: "share" and "parent".
func ownVerb(verb, value string) string {
	switch verb {
	case "share":
		return share(value)
	case "parent":
		return parentHolds(value)
	}

	return contract.NoMoreVerbs(verb, value)
}

// share listens on the address of a port that the test holds, and connects to the listener.
func share(address string) string {
	config := net.ListenConfig{Control: func(_, _ string, raw syscall.RawConn) error {
		var option error

		err := raw.Control(func(fd uintptr) { option = reusePort(fd) })

		return errors.Join(err, option)
	}}

	ln, err := config.Listen(context.Background(), "tcp", address)
	if err != nil {
		return contract.Verdict(err)
	}

	return contract.Verdict(errors.Join(contract.Dial(ln.Addr().String()), ln.Close()))
}

// heldPort binds a socket with no listener to a free port of 127.0.0.1, holds it until the test ends and returns the port. Only a socket that shares it
// can bind it, so no other process takes it before the command does.
func heldPort(t *testing.T) int {
	t.Helper()

	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = syscall.Close(fd) })
	require.NoError(t, reusePort(uintptr(fd)))
	require.NoError(t, syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}))

	name, err := syscall.Getsockname(fd)
	require.NoError(t, err)

	bound, ok := name.(*syscall.SockaddrInet4)
	require.True(t, ok, "an IPv4 socket has an IPv4 name")

	return bound.Port
}

// remoteHost is an address on the public internet that takes connections on port 443, and remotePort is that port.
const (
	remoteHost = "1.1.1.1:443"
	remotePort = 443
)

// probeUnder runs the probe on step under sandbox-exec with the arguments of plan, and with rule added to the end of the profile.
func probeUnder(t *testing.T, plan sandbox.Plan, rule, step string) string {
	t.Helper()

	self, err := os.Executable()
	require.NoError(t, err)

	plan.Read, plan.Write = append(sandbox.SystemRead(), filepath.Dir(self)), sandbox.SystemWrite()
	args := arguments(plan, 0, self, []string{contract.ProbeArg, step})
	args[1] += rule

	child := exec.CommandContext(t.Context(), sandboxExec, args...) //nolint:gosec // the arguments are the profile of the plan and the test binary
	child.Dir, child.Env = "/", systemPath

	out, err := child.Output()
	require.NoError(t, err, string(out))

	return strings.TrimSpace(string(out))
}

func TestEnforcer_AGrantedLoopbackPortReachesNoRemoteHost(t *testing.T) {
	t.Parallel()

	if err := contract.Dial(remoteHost); err != nil {
		t.Skipf("this machine does not reach %s, so the dial has no control: %v", remoteHost, err)
	}

	plan, step := sandbox.Plan{Loopback: []int{remotePort}}, "dial:"+remoteHost

	assert.Equal(t, step+"=refused", probeUnder(t, plan, "", step), "a granted port opens no host but this one")
	assert.Equal(t, step+"=ok", probeUnder(t, plan, "(allow network-outbound (remote ip \"*:443\"))\n", step), "control: the same dial passes under a rule for every host")
}

func TestEnforcer_APlanWithLoopbackPortsLetsTheCommandListenOnThatPortAndNoOther(t *testing.T) {
	t.Parallel()

	self, err := os.Executable()
	require.NoError(t, err)

	other, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = other.Close() })

	port := heldPort(t)
	address := "127.0.0.1:" + strconv.Itoa(port)
	_, taken := (&net.ListenConfig{}).Listen(t.Context(), "tcp", address)
	require.Error(t, taken, "the test holds the port, so no other process takes it before the command does")

	steps := []string{"share:" + address, "bind:127.0.0.1:0", "bind:0.0.0.0:0", "dial:" + other.Addr().String(), "dial:192.0.2.1:80"}
	plan := sandbox.Plan{Read: append(sandbox.SystemRead(), filepath.Dir(self)), Write: sandbox.SystemWrite(), Listen: port}

	var out, errOut bytes.Buffer

	code, err := New().Run(t.Context(), plan, 0, sandbox.Command{Argv: append([]string{self, contract.ProbeArg}, steps...), Dir: "/", Env: systemPath, Stdout: &out, Stderr: &errOut})
	require.NoError(t, err)
	require.Zero(t, code, out.String()+errOut.String())

	want := fmt.Sprintf("%s=ok\n%s=refused\n%s=refused\n%s=refused\n%s=refused\n", steps[0], steps[1], steps[2], steps[3], steps[4])
	assert.Equal(t, want, out.String(), "only the port of the plan opens, for bind, inbound and connect")
}
