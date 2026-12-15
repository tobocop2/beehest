package landlock

import (
	"net"
	"testing"
)

// WithBind returns e with a bind of the host port of the command, which tests supply.
func WithBind(e Enforcer, bind func(port int) (*net.TCPListener, error)) Enforcer {
	e.bind = bind

	return e
}

// Bound returns a socket bound to a free port of 127.0.0.1 with no listener, held until the test ends, and its port.
func Bound(t *testing.T) (*net.TCPListener, int) {
	t.Helper()

	return bound(t)
}
