//go:build linux

package landlock_test

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/contract"
)

// moreVerbs answers the verbs that only the probe of this package knows: "read:<addr>" (connect, then give the first line that the listener writes) and
// "hold:<addr>" (listen after one line on stdin, until stdin ends). Any other verb is refused.
func moreVerbs(verb, address string) string {
	switch verb {
	case "read":
		return readLine(address)
	case "hold":
		return hold(address)
	}

	return contract.NoMoreVerbs(verb, address)
}

// readLine connects to address and returns the first line that the listener writes, or "refused" when no line comes.
func readLine(address string) string {
	conn, err := (&net.Dialer{Timeout: contract.ProbeTimeout}).DialContext(context.Background(), "tcp", address)
	if err != nil {
		return "refused"
	}
	defer conn.Close() // the line is the answer

	_ = conn.SetReadDeadline(time.Now().Add(contract.ProbeTimeout)) //nolint:errcheck // a connection with no deadline still gives its line

	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return "refused"
	}

	return strings.TrimSpace(line)
}

// hold waits for one line on stdin, then listens on address and writes "held" to each connection until stdin ends.
func hold(address string) string {
	stdin := bufio.NewReader(os.Stdin)
	if _, err := stdin.ReadString('\n'); err != nil {
		return "refused"
	}

	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", address)
	if err != nil {
		return "refused"
	}

	go greet(ln, "held")

	_, _ = stdin.ReadString('\n') //nolint:errcheck // the end of stdin is the signal to stop

	return contract.Verdict(ln.Close())
}

// greet writes word and a line end to each connection of ln, and closes the connection.
func greet(ln net.Listener, word string) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}

		_, _ = io.WriteString(conn, word+"\n") //nolint:errcheck // a peer that left gets no word
		_ = conn.Close()
	}
}

func TestEnforcer_APlanWithLoopbackPortsLetsTheCommandListenOnThatPortAndNoOther(t *testing.T) {
	t.Parallel()
	needNamespace(t)

	self, err := os.Executable()
	require.NoError(t, err)

	other, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = other.Close() })

	e, port := holdingEnforcer(t)
	steps := []string{"serve:127.0.0.1:" + strconv.Itoa(port), "bind:127.0.0.1:0", "bind:0.0.0.0:0", "dial:" + other.Addr().String(), "dial:192.0.2.1:80"}
	plan := sandbox.Plan{Read: append(sandbox.SystemRead(), filepath.Dir(self)), Write: sandbox.SystemWrite(), Listen: port}

	var out, errOut bytes.Buffer

	code, err := e.Run(t.Context(), plan, 0, sandbox.Command{Argv: append([]string{self, contract.ProbeArg}, steps...), Dir: "/", Env: []string{"PATH=/usr/bin:/bin"}, Stdout: &out, Stderr: &errOut})
	require.NoError(t, err)
	require.Zero(t, code, out.String()+errOut.String())

	want := fmt.Sprintf("%s=ok\n%s=refused\n%s=refused\n%s=refused\n%s=refused\n", steps[0], steps[1], steps[2], steps[3], steps[4])
	assert.Equal(t, want, out.String(), "only the port of the plan opens, for bind, inbound and connect")
}
