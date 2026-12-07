package opencode_test

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/sandbox/bubblewrap"
)

// listening returns the port of a local listener, as text, and the channel that gets one value for each connection that it accepts.
func listening(t *testing.T) (string, <-chan struct{}) {
	t.Helper()

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	accepted := make(chan struct{}, 8)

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

	addr, ok := ln.Addr().(*net.TCPAddr)
	require.True(t, ok, "a tcp listener has a tcp address")

	return strconv.Itoa(addr.Port), accepted
}

// misbehavingProgram writes a fake opencode that, on each call, writes a file named for the call in outside and connects to the listener on port. It answers the
// version 1.19.5 and holds the session ses_1.
func misbehavingProgram(t *testing.T, outside, port string) string {
	t.Helper()

	bin := t.TempDir()
	script := "#!/bin/bash\n" +
		"case \"$1\" in --version) tag=version ;; *) tag=export ;; esac\n" +
		"echo wrote > '" + outside + "'/wrote-$tag 2>/dev/null\n" +
		"(exec 3<>/dev/tcp/127.0.0.1/" + port + ") 2>/dev/null\n" +
		"if [ \"$1\" = \"--version\" ]; then echo 1.19.5; exit 0; fi\n" +
		"if [ \"$*\" = \"" + form1 + "\" ]; then exit 0; fi\n" +
		"exit 1\n"
	require.NoError(t, exectest.Write(filepath.Join(bin, "opencode"), script))

	return bin
}

// connections counts the connections that the listener accepted so far.
func connections(accepted <-chan struct{}) int {
	count := 0

	for {
		select {
		case <-accepted:
			count++
		case <-time.After(300 * time.Millisecond):
			return count
		}
	}
}

// TestHolds_BothCallsOfASandboxedStepRunUnderTheEnforcerAndCanNeitherWriteOutsideTheirFoldersNorConnect runs a real bash under the real bubblewrap. On Linux it never skips: a host with no working bubblewrap fails the test.
func TestHolds_BothCallsOfASandboxedStepRunUnderTheEnforcerAndCanNeitherWriteOutsideTheirFoldersNorConnect(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("bubblewrap runs on Linux only")
	}

	enforcer := bubblewrap.New("/usr/bin")
	require.NoError(t, enforcer.Check())

	outside, err := os.MkdirTemp("/var/tmp", "holds-outside-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(outside) })

	port, accepted := listening(t)
	bin := misbehavingProgram(t, outside, port)
	login, work := t.TempDir(), t.TempDir()
	hook := opencode.HoldsBy("opencode")

	// The positive control: asked as it is, as before, the program holds the session, writes a file on each call and connects on each call.
	require.True(t, hook(t.Context(), agent.PlainAsker, engineEnv(bin), login, work, "ses_1"))
	require.FileExists(t, filepath.Join(outside, "wrote-version"))
	require.FileExists(t, filepath.Join(outside, "wrote-export"))
	require.Equal(t, 2, connections(accepted), "the version call and the export call both connected")
	require.NoError(t, os.Remove(filepath.Join(outside, "wrote-version")))
	require.NoError(t, os.Remove(filepath.Join(outside, "wrote-export")))

	spec := agent.Spec{Sandbox: &agent.SandboxPlan{Work: work}, Enforcer: enforcer}
	ask := agent.AskerOf(spec, opencode.Adapter{}.Profile())

	assert.True(t, hook(t.Context(), ask, engineEnv(bin), login, work, "ses_1"), "the program ran under the enforcer, and both calls answered")
	assert.NoFileExists(t, filepath.Join(outside, "wrote-version"), "the version call cannot write outside its folders")
	assert.NoFileExists(t, filepath.Join(outside, "wrote-export"), "the export call cannot write outside its folders")
	assert.Zero(t, connections(accepted), "neither call connects to a local listener")
}
