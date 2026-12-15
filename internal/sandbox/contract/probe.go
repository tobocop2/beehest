package contract

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

// ProbeArg is the argument that makes the test binary of an enforcer act as the network probe of its loopback tests.
const ProbeArg = "--loopback-probe"

// ProbeTimeout bounds each connect of the probe.
const ProbeTimeout = 1500 * time.Millisecond

// refused is the answer of a step that the sandbox or the network stops.
const refused = "refused"

// Probe tries each step, "<verb>:<address>", and prints "<step>=<answer>" to out. The verb "dial" connects to the address, "bind" listens on it and "serve"
// listens on it and then connects to the listener: the answer is "ok" or "refused". The function more gives the answer of any other verb.
func Probe(steps []string, out io.Writer, more func(verb, address string) string) {
	for _, step := range steps {
		verb, address, _ := strings.Cut(step, ":")
		fmt.Fprintf(out, "%s=%s\n", step, probeStep(verb, address, more))
	}
}

// probeStep runs one step of Probe.
func probeStep(verb, address string, more func(verb, address string) string) string {
	if verb == "dial" {
		return Verdict(Dial(address))
	}

	if verb != "bind" && verb != "serve" {
		return more(verb, address)
	}

	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", address)
	if err != nil {
		return refused
	}

	if verb == "serve" {
		err = Dial(ln.Addr().String())
	}

	return Verdict(errors.Join(err, ln.Close()))
}

// NoMoreVerbs is the more function of a probe that knows only the verbs of Probe: any other verb is refused.
func NoMoreVerbs(_, _ string) string {
	return refused
}

// Dial connects to address and closes the connection.
func Dial(address string) error {
	conn, err := (&net.Dialer{Timeout: ProbeTimeout}).DialContext(context.Background(), "tcp", address)
	if err != nil {
		return err
	}

	return conn.Close()
}

// Verdict is "ok" for no error and "refused" for one.
func Verdict(err error) string {
	if err != nil {
		return refused
	}

	return "ok"
}

// FreePort returns a port of 127.0.0.1 that no listener holds now.
func FreePort(r reporter) int {
	r.Helper()

	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	must(r, err)

	addr, ok := ln.Addr().(*net.TCPAddr)
	expect(r, ok, "a tcp listener has a tcp address")
	must(r, ln.Close())

	return addr.Port
}
