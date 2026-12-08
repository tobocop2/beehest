package bubblewrap_test

import (
	"bytes"
	"net"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/bubblewrap"
)

func TestArgs_APlanThatClosesTheNetworkGetsANewNetworkSpaceAndAPlanThatDoesNotGetsNone(t *testing.T) {
	t.Parallel()

	closed := bubblewrap.Args(sandbox.Plan{CloseNetwork: true})
	assert.Equal(t, []string{"--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp", "--unshare-net"}, closed)
	assert.NotContains(t, bubblewrap.Args(sandbox.Plan{Network: false}), "--unshare-net", "a plan with no network but no CloseNetwork is the outer layer of a CLI, which keeps the network")
}

func TestArgs_TheKeychainFieldOfAPlanChangesNothing(t *testing.T) {
	t.Parallel()

	plan := sandbox.Plan{Write: []string{"/w"}, CloseNetwork: true}
	withKeychain := plan
	withKeychain.Keychain = true

	assert.Equal(t, bubblewrap.Args(plan), bubblewrap.Args(withKeychain), "bubblewrap has no Keychain service to open")
}

// listener returns a local listener and the channel that gets one value for each connection that it accepts.
func listener(t *testing.T) (net.Listener, <-chan struct{}) {
	t.Helper()

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	accepted := make(chan struct{}, 1)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}

			accepted <- struct{}{}

			_ = conn.Close()
		}
	}()

	return ln, accepted
}

// connects runs a bash under the real bubblewrap with the plan, and the bash opens a connection to the listener. It returns the exit code of the bash.
func connects(t *testing.T, plan sandbox.Plan, ln net.Listener) int {
	t.Helper()

	addr, ok := ln.Addr().(*net.TCPAddr)
	require.True(t, ok, "a tcp listener has a tcp address")

	port := strconv.Itoa(addr.Port)

	var out bytes.Buffer

	code, err := bubblewrap.New("/usr/bin").Run(t.Context(), plan, 0, sandbox.Command{
		Argv: []string{"/bin/bash", "-c", "exec 3<>/dev/tcp/127.0.0.1/" + port}, Env: shell(), Stdout: &out, Stderr: &out,
	})
	require.NoError(t, err)

	return code
}

// TestRun_ACommandUnderAPlanThatClosesTheNetworkCannotConnectToALocalListener runs a real bash under the real bubblewrap. On Linux it never skips: a host with no working bubblewrap fails the test.
func TestRun_ACommandUnderAPlanThatClosesTheNetworkCannotConnectToALocalListener(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("bubblewrap runs on Linux only")
	}

	require.NoError(t, bubblewrap.New("/usr/bin").Check())

	ln, accepted := listener(t)

	// The control: the same command under a plan with no network and no CloseNetwork connects, as the version call of #1546 did.
	require.Zero(t, connects(t, sandbox.Plan{}, ln), "the bash connects when the plan leaves the network open")

	select {
	case <-accepted:
	case <-time.After(5 * time.Second):
		require.Fail(t, "the listener saw no connection from the control")
	}

	assert.NotZero(t, connects(t, sandbox.Plan{CloseNetwork: true}, ln), "the bash cannot connect when the plan closes the network")

	select {
	case <-accepted:
		assert.Fail(t, "the listener saw a connection from the command that had no network")
	default:
	}
}
