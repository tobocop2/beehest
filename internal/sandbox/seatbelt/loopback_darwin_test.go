//go:build darwin

package seatbelt

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/contract"
)

// TestMain lets the test binary act as the network probe of the loopback test.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == contract.ProbeArg {
		contract.Probe(os.Args[2:], os.Stdout, contract.NoMoreVerbs)
		os.Exit(0)
	}

	os.Exit(m.Run())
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

	port := contract.FreePort(t)
	steps := []string{"serve:127.0.0.1:" + strconv.Itoa(port), "bind:127.0.0.1:0", "bind:0.0.0.0:0", "dial:" + other.Addr().String(), "dial:192.0.2.1:80"}
	plan := sandbox.Plan{Read: append(sandbox.SystemRead(), filepath.Dir(self)), Write: sandbox.SystemWrite(), Listen: port}

	var out, errOut bytes.Buffer

	code, err := New().Run(t.Context(), plan, 0, sandbox.Command{Argv: append([]string{self, contract.ProbeArg}, steps...), Dir: "/", Env: systemPath, Stdout: &out, Stderr: &errOut})
	require.NoError(t, err)
	require.Zero(t, code, out.String()+errOut.String())

	want := fmt.Sprintf("%s=ok\n%s=refused\n%s=refused\n%s=refused\n%s=refused\n", steps[0], steps[1], steps[2], steps[3], steps[4])
	assert.Equal(t, want, out.String(), "only the port of the plan opens, for bind, inbound and connect")
}
