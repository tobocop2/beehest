package landlock

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// bridgeWait is the longest time that a test waits for an answer through the bridge.
const bridgeWait = 10 * time.Second

// listener listens on a free port of 127.0.0.1 and returns the listener and the port.
func listener(t *testing.T) (*net.TCPListener, int) {
	t.Helper()

	ln, err := listenLoopback(t.Context(), 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	addr, ok := ln.Addr().(*net.TCPAddr)
	require.True(t, ok, "a tcp listener has a tcp address")

	return ln, addr.Port
}

// greeting listens on a free port of 127.0.0.1, writes word to each connection, and returns the port.
func greeting(t *testing.T, word string) int {
	t.Helper()

	ln, port := listener(t)

	go func() {
		for {
			conn, err := ln.AcceptTCP()
			if err != nil {
				return
			}

			_, _ = conn.Write([]byte(word + "\n")) //nolint:errcheck // a peer that left gets no word
			_ = conn.Close()
		}
	}()

	return port
}

// bound binds a socket to a free port of 127.0.0.1 with no listener and returns the socket and the port. The test holds the port, and a connect to it is refused.
func bound(t *testing.T) (*net.TCPListener, int) {
	t.Helper()

	held, err := bindLoopback(0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = held.Close() })

	addr, ok := held.Addr().(*net.TCPAddr)
	require.True(t, ok, "a tcp socket has a tcp address")

	return held, addr.Port
}

// heard connects to the port and returns the first line that comes, or "" when the connection ends with no line.
func heard(t *testing.T, port int) string {
	t.Helper()

	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp4", loopbackAddress(port))
	if err != nil {
		return ""
	}
	defer conn.Close() // the line is the answer

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(bridgeWait)))

	line, _ := bufio.NewReader(conn).ReadString('\n') //nolint:errcheck // a connection that ends with no line gives ""

	return strings.TrimSpace(line)
}

// pair returns the two ends of a socket pair as connections, closed at the end of the test.
func pair(t *testing.T) (outer, inner *net.UnixConn) {
	t.Helper()

	outer, file, err := New().socketPair()
	require.NoError(t, err)

	inner, err = controlOf(file)
	require.NoError(t, err)

	t.Cleanup(func() {
		_ = outer.Close()
		_ = inner.Close()
	})

	return outer, inner
}

func TestHostBridge_ConnectsAConnectionOfAPlanPortToTheHostAndClosesAnyOther(t *testing.T) {
	t.Parallel()

	outer, inner := pair(t)
	host, unplanned := greeting(t, "host"), greeting(t, "other")
	_, silent := bound(t)

	planned, plannedPort := listener(t)
	other, otherPort := listener(t)
	dead, deadPort := listener(t)

	go forward(planned, inner, host)
	go forward(other, inner, unplanned)
	go forward(dead, inner, silent)

	done := make(chan struct{})

	go func() {
		hostBridge{control: outer, connect: []int{host, silent}}.serve(context.WithoutCancel(t.Context()))
		close(done)
	}()

	assert.Equal(t, "host", heard(t, plannedPort), "a connection of a port of the plan reaches the listener of the host")
	assert.Empty(t, heard(t, otherPort), "a connection of a port outside the plan is closed")
	assert.Empty(t, heard(t, deadPort), "a connection of a plan port with no listener on the host is closed")

	require.NoError(t, inner.Close())

	select {
	case <-done:
	case <-time.After(bridgeWait):
		require.Fail(t, "the bridge of the host did not end with the socket pair")
	}
}

func TestHostBridge_ListensOnTheHostOnlyAfterTheWordThatTheCommandListens(t *testing.T) {
	t.Parallel()

	outer, inner := pair(t)
	server := greeting(t, "served")
	reserved, port := bound(t)
	ctx := context.WithoutCancel(t.Context())

	bridge := hostBridge{control: outer, listen: port, reserved: reserved}

	go bridge.serve(ctx)
	go admit(ctx, inner, server)

	require.Never(t, func() bool { return heard(t, port) != "" }, 200*time.Millisecond, 50*time.Millisecond, "the host has no listener before the word")

	_, err := listenLoopback(t.Context(), port)
	require.Error(t, err, "no other process takes the port of the host before the word")

	require.NoError(t, send(inner, port+1, nil), "a word for another port opens nothing")
	announce(ctx, inner, server)
	require.NoError(t, send(inner, port, nil))
	require.NoError(t, send(inner, port, nil), "a second word opens no second listener")

	require.Eventually(t, func() bool { return heard(t, port) == "served" }, bridgeWait, 50*time.Millisecond, "a connection to the host port reaches the server")

	require.NoError(t, inner.Close())
	require.Eventually(t, func() bool { return heard(t, port) == "" }, bridgeWait, 50*time.Millisecond, "the host port closes with the socket pair")
}

func TestHostBridge_AHostPortThatAnotherProcessHoldsIsNotReserved(t *testing.T) {
	t.Parallel()

	_, held := listener(t)
	bridge := hostBridge{listen: held}

	require.ErrorIs(t, bridge.reserve(bindLoopback), syscall.EADDRINUSE)
	assert.False(t, bridge.handle(t.Context(), held, nil, false), "the word that the command listens opens no port that the bridge does not hold")
}

func TestHostBridge_AReservedPortThatIsClosedDoesNotListen(t *testing.T) {
	t.Parallel()

	reserved, port := bound(t)
	bridge := hostBridge{listen: port, reserved: reserved}
	require.NoError(t, reserved.Close())

	assert.False(t, bridge.open())
}

func TestHostBridge_ABridgeWithNoListenPortReservesNothing(t *testing.T) {
	t.Parallel()

	bridge := hostBridge{}

	require.NoError(t, bridge.reserve(bindLoopback))
	assert.Nil(t, bridge.reserved)
	assert.False(t, bridge.handle(t.Context(), 0, nil, false), "a word for port 0 opens nothing")
}

func TestStartNamespaced_AListenPortThatAnotherProcessHoldsDoesNotStart(t *testing.T) {
	t.Parallel()

	_, held := listener(t)

	_, err := namespaceEnforcer(t).Start(t.Context(), sandbox.Plan{Listen: held}, 0, sandbox.Command{Argv: []string{"true"}, Dir: "/"})
	require.ErrorContains(t, err, "that port is not free on this machine")
	require.ErrorIs(t, err, sandbox.ErrPortTaken, "the runner starts the server again on another port")
	require.ErrorContains(t, err, strconv.Itoa(held), "the note names the port")
}

func TestStartNamespaced_AListenPortThatCannotBeBoundForAnotherReasonIsNotAPortInUse(t *testing.T) {
	t.Parallel()

	e := namespaceEnforcer(t)
	e.bind = func(int) (*net.TCPListener, error) { return nil, syscall.EACCES }

	_, err := e.Start(t.Context(), sandbox.Plan{Listen: 80}, 0, sandbox.Command{Argv: []string{"true"}, Dir: "/"})
	require.ErrorContains(t, err, "that port is not free on this machine (permission denied)")
	assert.NotErrorIs(t, err, sandbox.ErrPortTaken, "another port does not help")
}

func TestStart_APlanWithAPortOutsideTheRangeDoesNotStartAndTheNoteNamesThePort(t *testing.T) {
	t.Parallel()

	for _, plan := range []sandbox.Plan{{Loopback: []int{103213}}, {Listen: 65536}} {
		_, err := New().Start(t.Context(), plan, 0, sandbox.Command{Argv: []string{"true"}, Dir: "/"})

		require.ErrorContains(t, err, sandbox.ErrLoopbackPort.Error(), "the kernel rule never gets a port that wraps through 16 bits")
		require.ErrorContains(t, err, "Correct the port, then run the step again.")
	}
}

func TestAnnounce_TellsTheOtherSideOnceThePortListensAndStopsWithTheContext(t *testing.T) {
	t.Parallel()

	outer, inner := pair(t)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, silent := bound(t)
	announce(ctx, inner, silent)

	server := greeting(t, "served")
	announce(t.Context(), inner, server)

	port, conn, err := receive(outer)
	require.NoError(t, err)
	assert.Equal(t, server, port)
	assert.Nil(t, conn, "the word carries no connection")
}

func TestReceive_ASocketPairThatEndedOrIsClosedGivesAnError(t *testing.T) {
	t.Parallel()

	outer, inner := pair(t)

	_, err := inner.Write([]byte{1})
	require.NoError(t, err)

	_, _, err = receive(outer)
	require.ErrorIs(t, err, io.EOF, "a message that is no port ends the bridge")

	require.NoError(t, inner.Close())

	_, _, err = receive(outer)
	require.Error(t, err, "the other side ended")

	require.NoError(t, outer.Close())

	_, _, err = receive(outer)
	require.Error(t, err, "this side is closed")

	admit(t.Context(), outer, 1)
}

func TestPassedConn_ControlDataWithNoTCPConnectionGivesNone(t *testing.T) {
	t.Parallel()

	file, err := os.Open(os.DevNull)
	require.NoError(t, err)

	fd, err := syscall.Dup(int(file.Fd()))
	require.NoError(t, err)
	require.NoError(t, file.Close())

	assert.Nil(t, passedConn(nil), "no control data")
	assert.Nil(t, passedConn([]byte{1}), "control data that does not parse")
	assert.Nil(t, passedConn(syscall.UnixCredentials(&syscall.Ucred{})), "control data that carries no descriptor")
	assert.Nil(t, passedConn(syscall.UnixRights(fd)), "a descriptor that is no socket")
}

func TestControlOf_ADescriptorThatIsNoUnixSocketIsRefused(t *testing.T) {
	t.Parallel()

	file, err := os.Open(os.DevNull)
	require.NoError(t, err)

	_, err = controlOf(file)
	require.ErrorContains(t, err, "open the namespace bridge")

	ln, _ := listener(t)
	tcp, err := ln.File()
	require.NoError(t, err)

	_, err = controlOf(tcp)
	require.ErrorContains(t, err, "is not a unix socket")
}

func TestListenEach_ListensOnEachPortOnTheLoopbackAddressAndNamesAPortThatIsHeld(t *testing.T) {
	t.Parallel()

	listeners, err := listenEach(t.Context(), []int{0, 0})
	require.NoError(t, err, "port 0 takes a free port, so the test holds each port that it gets")
	require.Len(t, listeners, 2)

	for _, ln := range listeners {
		t.Cleanup(func() { _ = ln.Close() })

		addr, ok := ln.Addr().(*net.TCPAddr)
		require.True(t, ok, "a tcp listener has a tcp address")
		assert.Equal(t, "127.0.0.1", addr.IP.String())

		conn, dialErr := (&net.Dialer{}).DialContext(t.Context(), "tcp4", loopbackAddress(addr.Port))
		require.NoError(t, dialErr, "the port has a listener")
		require.NoError(t, conn.Close())
	}

	_, held := listener(t)

	_, err = listenEach(t.Context(), []int{held})
	require.ErrorIs(t, err, syscall.EADDRINUSE)
	require.ErrorContains(t, err, "listen on the loopback port "+strconv.Itoa(held)+" inside the network namespace")
}

func TestConnectPorts_AreTheLoopbackPortsOfThePlanAndTheProxyPort(t *testing.T) {
	t.Parallel()

	plan := sandbox.Plan{Loopback: []int{4101, 4102}}

	assert.Equal(t, []int{4101, 4102, 4103}, connectPorts(spec{Plan: plan, Port: 4103}))
	assert.Equal(t, []int{4101, 4102}, connectPorts(spec{Plan: plan}), "a plan with no proxy has its loopback ports only")
}

func TestBridgeInside_HandsOutEachConnectionWithThePortOfItsListenerAndTellsTheHostWhenTheCommandListens(t *testing.T) {
	t.Parallel()

	outer, inner := pair(t)
	loopbackListener, loopback := listener(t)
	proxyListener, proxy := listener(t)
	server := greeting(t, "served")

	bridgeInside(t.Context(), inner, []*net.TCPListener{loopbackListener, proxyListener}, server)

	for _, want := range []int{loopback, proxy} {
		conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp4", loopbackAddress(want))
		require.NoError(t, err)
		require.NoError(t, conn.Close())
	}

	var got []int

	for range 3 {
		port, conn, err := receive(outer)
		require.NoError(t, err)

		if conn != nil {
			require.NoError(t, conn.Close())
		}

		got = append(got, port)
	}

	assert.ElementsMatch(t, []int{loopback, proxy, server}, got, "each connection goes out with the port of its listener, and the word names the port of the command")
}

// namespaceFiles returns a file that holds the spec text and one end of a socket pair, as the namespace helper gets them.
func namespaceFiles(t *testing.T, text string) (specFile, controlFile *os.File) {
	t.Helper()

	outer, controlFile, err := New().socketPair()
	require.NoError(t, err)
	t.Cleanup(func() { _ = outer.Close() })

	return os.NewFile(specDescriptor(t, text), "sandbox plan"), controlFile
}

func TestRunNamespace_APlanThatDoesNotReadOrAPortThatIsHeldStopsTheCommandWithTheReason(t *testing.T) {
	t.Parallel()

	_, held := listener(t)
	loopbackHeld, err := json.Marshal(spec{Plan: sandbox.Plan{Loopback: []int{held}}, Argv: []string{"true"}})
	require.NoError(t, err)

	proxyHeld, err := json.Marshal(spec{Port: held, Argv: []string{"true"}})
	require.NoError(t, err)

	for text, reason := range map[string]string{"not json": "read the sandbox plan", string(loopbackHeld): "inside the network namespace", string(proxyHeld): "inside the network namespace"} {
		var stderr bytes.Buffer

		specFile, controlFile := namespaceFiles(t, text)
		assert.Equal(t, helperFailed, runNamespace(specFile, controlFile, "/nowhere/beehest", &stderr))
		assert.Contains(t, stderr.String(), reason)
		assert.Contains(t, stderr.String(), "The command did not start.")
	}
}

func TestRunNamespace_AHelperThatDoesNotStartStopsTheCommandWithTheReason(t *testing.T) {
	t.Parallel()

	var stderr bytes.Buffer

	specFile, controlFile := namespaceFiles(t, `{"argv":["true"]}`)
	assert.Equal(t, helperFailed, runNamespace(specFile, controlFile, "/nowhere/beehest", &stderr))
	assert.Contains(t, stderr.String(), "start the sandbox helper")
}

func TestRunNamespace_GivesTheExitCodeOfTheHelper(t *testing.T) {
	t.Parallel()

	for program, want := range map[string]int{"true": 0, "false": 1} {
		self, err := exec.LookPath(program)
		require.NoError(t, err)

		var stderr bytes.Buffer

		specFile, controlFile := namespaceFiles(t, `{"argv":["true"]}`)
		assert.Equal(t, want, runNamespace(specFile, controlFile, self, &stderr), program)
		assert.Empty(t, stderr.String())
	}
}

func TestRunNamespace_TellsTheHostWhenTheCommandOfAPlanWithAListenPortListens(t *testing.T) {
	t.Parallel()

	outer, controlFile, err := New().socketPair()
	require.NoError(t, err)
	t.Cleanup(func() { _ = outer.Close() })

	server := greeting(t, "served")
	raw, err := json.Marshal(spec{Plan: sandbox.Plan{Listen: server}, Argv: []string{"true"}})
	require.NoError(t, err)

	self, err := exec.LookPath("true")
	require.NoError(t, err)

	var stderr bytes.Buffer

	require.Zero(t, runNamespace(os.NewFile(specDescriptor(t, string(raw)), "sandbox plan"), controlFile, self, &stderr), stderr.String())
	require.NoError(t, outer.SetReadDeadline(time.Now().Add(bridgeWait)))

	port, conn, err := receive(outer)
	require.NoError(t, err)
	assert.Equal(t, server, port, "the word names the port that the command listens on")
	assert.Nil(t, conn, "the word carries no connection")
}

func TestRunIfHelper_TheNamespaceArgumentRunsTheNamespaceHelper(t *testing.T) {
	t.Parallel()

	var stderr bytes.Buffer

	_, controlFile := namespaceFiles(t, "")
	bridge, err := syscall.Dup(int(controlFile.Fd()))
	require.NoError(t, err)
	require.NoError(t, controlFile.Close())

	code, helper := runIfHelper([]string{"/nowhere/beehest", netnsArg}, specDescriptor(t, "not json"), uintptr(bridge), &stderr)
	assert.True(t, helper)
	assert.Equal(t, helperFailed, code)
	assert.Contains(t, stderr.String(), "read the sandbox plan")
}

// namespaceEnforcer returns an enforcer whose namespace program is the program true of this machine.
func namespaceEnforcer(t *testing.T) Enforcer {
	t.Helper()

	e := New()
	e.lookPath = func(string) (string, error) { return exec.LookPath("true") }

	return e
}

func TestStartNamespaced_StartsTheNamespaceProgramWithTheHelperAndServesTheBridgeUntilItEnds(t *testing.T) {
	t.Parallel()

	child, err := namespaceEnforcer(t).Start(t.Context(), sandbox.Plan{Loopback: []int{4101}}, 0, sandbox.Command{Argv: []string{"true"}, Dir: "/"})
	require.NoError(t, err)
	require.NoError(t, child.Wait())

	self, err := os.Executable()
	require.NoError(t, err)
	assert.Equal(t, []string{"bwrap", "--dev-bind", "/", "/", "--unshare-net", "--", self, netnsArg}, child.Args)
	assert.Len(t, child.ExtraFiles, 2, "the spec on descriptor 3 and the socket pair on descriptor 4")
}

func TestStartNamespaced_AStartThatFailsIsReported(t *testing.T) {
	t.Parallel()

	failed := errors.New("no more descriptors")
	plan, cmd := sandbox.Plan{Loopback: []int{4101}}, sandbox.Command{Argv: []string{"true"}, Dir: "/"}

	e := namespaceEnforcer(t)
	e.executable = func() (string, error) { return "", failed }
	_, err := e.Start(t.Context(), plan, 0, cmd)
	require.ErrorIs(t, err, failed, "the path of this program")

	e = namespaceEnforcer(t)
	e.socketpair = func(int, int, int) ([2]int, error) { return [2]int{}, failed }
	_, err = e.Start(t.Context(), plan, 0, cmd)
	require.ErrorIs(t, err, failed, "the socket pair")

	e = namespaceEnforcer(t)
	e.pipe = func() (*os.File, *os.File, error) { return nil, nil, failed }
	_, err = e.Start(t.Context(), plan, 0, cmd)
	require.ErrorIs(t, err, failed, "the pipe of the plan")

	e = New()
	e.lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	_, err = e.Start(t.Context(), plan, 0, cmd)
	require.ErrorContains(t, err, "Install bubblewrap, then run the step again.")
}

func TestStart_AClosedPathInAWriteFolderIsMountedReadOnlyWithAndWithoutTheNetworkNamespace(t *testing.T) {
	t.Parallel()

	work := t.TempDir()
	closed := filepath.Join(work, ".git")
	require.NoError(t, os.Mkdir(closed, 0o700))

	self, err := os.Executable()
	require.NoError(t, err)

	mounts := []string{"bwrap", "--dev-bind", "/", "/", "--ro-bind", closed, closed}
	plan := sandbox.Plan{Write: []string{work}, DenyWrite: []string{closed}}

	child, err := namespaceEnforcer(t).Start(t.Context(), plan, 0, sandbox.Command{Argv: []string{"true"}, Dir: "/"})
	require.NoError(t, err)
	require.NoError(t, child.Wait())
	assert.Equal(t, append(slices.Clone(mounts), "--", self, helperArg), child.Args)

	plan.Loopback = []int{4101}
	child, err = namespaceEnforcer(t).Start(t.Context(), plan, 0, sandbox.Command{Argv: []string{"true"}, Dir: "/"})
	require.NoError(t, err)
	require.NoError(t, child.Wait())
	assert.Equal(t, append(slices.Clone(mounts), "--unshare-net", "--", self, netnsArg), child.Args)
}

func TestStart_AClosedPathWithNoBubblewrapStartsNoCommand(t *testing.T) {
	t.Parallel()

	e := New()
	e.lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	work := t.TempDir()

	_, err := e.Start(t.Context(), sandbox.Plan{Write: []string{work}, DenyWrite: []string{work}}, 0, sandbox.Command{Argv: []string{"true"}, Dir: "/"})
	require.ErrorContains(t, err, "Install bubblewrap")
}

// holderPlan returns a plan that closes a folder below another folder of the write folder, and that folder.
func holderPlan(t *testing.T) (sandbox.Plan, string) {
	t.Helper()

	work := t.TempDir()
	closed := filepath.Join(work, "a", ".husky")
	require.NoError(t, os.MkdirAll(closed, 0o700))

	return sandbox.Plan{Write: []string{work}, DenyWrite: []string{closed}}, filepath.Dir(closed)
}

// bubblewrapOf returns an enforcer whose bubblewrap is a program with the text script.
func bubblewrapOf(t *testing.T, script string) Enforcer {
	t.Helper()

	program := filepath.Join(t.TempDir(), namespaceProgram)
	require.NoError(t, exectest.Write(program, script))

	e := New()
	e.lookPath = func(string) (string, error) { return program, nil }

	return e
}

func TestStart_AFolderThatHoldsAClosedPathIsAMountOfAnOpenFolder(t *testing.T) {
	t.Parallel()

	plan, holder := holderPlan(t)
	e, cmd := bubblewrapOf(t, "#!/bin/sh\nexit 0\n"), sandbox.Command{Argv: []string{"true"}, Dir: "/"}

	child, err := e.Start(t.Context(), plan, 0, cmd)
	require.NoError(t, err)
	require.NoError(t, child.Wait())
	assert.Equal(t, []string{"bwrap", "--dev-bind", "/", "/", "--bind-fd", "4", holder, "--ro-bind", plan.DenyWrite[0], plan.DenyWrite[0], "--"}, child.Args[:11])
	require.Len(t, child.ExtraFiles, 2, "the spec on descriptor 3 and the folder on descriptor 4")
	require.ErrorIs(t, child.ExtraFiles[1].Close(), os.ErrClosed, "the start closes its own copy")

	plan.Loopback = []int{4101}
	child, err = e.Start(t.Context(), plan, 0, cmd)
	require.NoError(t, err)
	require.NoError(t, child.Wait())
	assert.Equal(t, []string{"--bind-fd", "5", holder}, child.Args[4:7])
	assert.Len(t, child.ExtraFiles, 3, "the spec, the socket pair and the folder on descriptor 5")
}

func TestStart_ABubblewrapWithNoOptionForAnOpenFolderStartsNoCommandAndNamesTheRepair(t *testing.T) {
	t.Parallel()

	plan, _ := holderPlan(t)
	e, cmd := bubblewrapOf(t, "#!/bin/sh\necho 'bwrap: Unknown option --bind-fd' >&2\nexit 1\n"), sandbox.Command{Argv: []string{"true"}, Dir: "/"}

	child, err := e.Start(t.Context(), plan, 0, cmd)
	require.ErrorContains(t, err, "The step did not start.")
	require.ErrorContains(t, err, "Install bubblewrap 0.10 or later")
	assert.Nil(t, child)

	plan.Loopback = []int{4101}
	child, err = e.Start(t.Context(), plan, 0, cmd)
	require.ErrorContains(t, err, "Install bubblewrap 0.10 or later")
	assert.Nil(t, child)
}
