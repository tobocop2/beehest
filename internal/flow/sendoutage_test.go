package flow

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
)

// flakyServer is a proxy in front of a Postgres server. It stops, as the server does in an outage, when a client sends the insert of a message for the first time.
type flakyServer struct {
	target, address string
	stopped         chan struct{}

	mu       sync.Mutex
	down     bool
	listener net.Listener
	conns    []net.Conn
}

// behindFlakyServer returns the proxy and the database as a client of the proxy reaches it.
func behindFlakyServer(t *testing.T, database config.Database) (*flakyServer, config.Database) {
	t.Helper()

	address, err := url.Parse(database.URL())
	require.NoError(t, err)

	proxy := &flakyServer{target: address.Host, address: "127.0.0.1:0", stopped: make(chan struct{})}
	proxy.listen(t)
	t.Cleanup(proxy.stop)

	address.Host = proxy.address
	behind, err := config.ParseDatabase(address.String())
	require.NoError(t, err)
	t.Cleanup(behind.Close)

	return proxy, behind
}

// listen starts the proxy, and starts it again on the same address after a stop.
func (p *flakyServer) listen(t *testing.T) {
	t.Helper()

	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", p.address)
	require.NoError(t, err)

	p.mu.Lock()
	p.listener, p.address, p.down = listener, listener.Addr().String(), false
	p.mu.Unlock()

	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}

			go p.serve(client)
		}
	}()
}

// serve copies both ways between a client and the server until one of them ends.
func (p *flakyServer) serve(client net.Conn) {
	server, err := (&net.Dialer{}).DialContext(context.Background(), "tcp", p.target)
	if err != nil {
		_ = client.Close()

		return
	}

	p.mu.Lock()
	p.conns = append(p.conns, client, server)
	down := p.down
	p.mu.Unlock()

	if down {
		p.stop()

		return
	}

	go func() {
		_, _ = io.Copy(client, server) //nolint:errcheck // a connection that breaks ends the copy
		_ = client.Close()
	}()

	_, _ = io.Copy(server, io.TeeReader(client, p)) //nolint:errcheck // a connection that breaks ends the copy
	_ = server.Close()
}

// Write reads what a client sends and stops the proxy at the first insert of a message.
func (p *flakyServer) Write(sent []byte) (int, error) {
	if !bytes.Contains(sent, []byte("INSERT INTO messages")) {
		return len(sent), nil
	}

	select {
	case <-p.stopped:
		return len(sent), nil
	default:
	}

	close(p.stopped)
	p.stop()

	return 0, io.ErrClosedPipe
}

// stop refuses new connections and ends the open ones.
func (p *flakyServer) stop() {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.down = true
	_ = p.listener.Close()

	for _, conn := range p.conns {
		_ = conn.Close()
	}

	p.conns = nil
}

// The waits between all tries of the send last 1.5 seconds with this poll, and the outage lasts twice that. The first read of each try waits for the server, so the outage uses up no try.
func TestSend_AnOutageLongerThanAllTheTriesLosesNoMessageAndFailsNoRun(t *testing.T) {
	t.Parallel()

	const poll = 5 * time.Millisecond

	h := postgresHarness(t)
	h.flowIs(t, tellFlow)

	direct := h.opts.Database
	proxy, behind := behindFlakyServer(t, direct)
	h.opts.Database = behind

	done := runInBackground(retryingAfter(t, h, poll), testItem)
	receive(t, proxy.stopped)
	time.Sleep(2 * 301 * poll)
	proxy.listen(t)

	require.NoError(t, receive(t, done).err)
	assert.Equal(t, []string{"got x False"}, h.commands.ranBy(testItem))

	pool, err := direct.Pool(t.Context())
	require.NoError(t, err)

	var stored int

	require.NoError(t, pool.QueryRow(t.Context(), `SELECT count(*) FROM beehest.messages WHERE topic = 'found'`).Scan(&stored))
	assert.Equal(t, 1, stored)
}
