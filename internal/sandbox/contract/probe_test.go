package contract

import (
	"bytes"
	"fmt"
	"net"
	"testing"
)

func TestProbe_AnswersOkOrRefusedForItsVerbsAndAsksMoreForAnyOther(t *testing.T) {
	t.Parallel()

	held, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = held.Close() })

	// Port 0 is no port to connect to, and a listen on it gets a free port from the kernel. So no step needs a port that another process can take first.
	const none = "127.0.0.1:0"

	steps := []string{"dial:" + held.Addr().String(), "dial:" + none, "bind:" + none, "bind:" + held.Addr().String(), "serve:" + none, "read:" + none}
	answers := []string{"ok", "refused", "ok", "refused", "ok", "more read " + none}

	var out, want bytes.Buffer

	Probe(steps, &out, func(verb, address string) string { return "more " + verb + " " + address })

	for i, step := range steps {
		fmt.Fprintf(&want, "%s=%s\n", step, answers[i])
	}

	if out.String() != want.String() {
		t.Errorf("the probe printed\n%swant\n%s", out.String(), want.String())
	}
}

func TestFreePort_GivesATCPPort(t *testing.T) {
	t.Parallel()

	if port := FreePort(t); port < 1 || port > 65535 {
		t.Errorf("the port is %d, want one in 1 to 65535", port)
	}
}

func TestProbe_AProbeWithNoMoreVerbsRefusesAnyOtherVerb(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	Probe([]string{"hold:127.0.0.1:1"}, &out, NoMoreVerbs)

	if out.String() != "hold:127.0.0.1:1=refused\n" {
		t.Errorf("the probe printed %q", out.String())
	}
}
