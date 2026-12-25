package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/rogpeppe/go-internal/testscript"
)

// e2eSendLimitVariable holds the time that a command of a script waits for the database to take a message, so a script does not wait the two minutes of the product.
const e2eSendLimitVariable = "E2E_SEND_LIMIT"

// e2eSendLimit is the limit that the script sets, or zero for the limit of the product.
func e2eSendLimit() time.Duration {
	limit, _ := time.ParseDuration(os.Getenv(e2eSendLimitVariable)) //nolint:errcheck,forbidigo // only the scripts set the limit, and a script that sets none gets the limit of the product

	return limit
}

// silentDatabase is a proxy in front of a Postgres server. The server stores the first messages that come through it, and the client gets no reply to them.
type silentDatabase struct {
	target string
	// left is the number of messages that still get no reply.
	left atomic.Int64
}

// cmdSilentDB is "silentdb <n>": it puts a proxy in front of the database of BEEHEST_DATABASE_URL and sets the variable to it. The next <n> messages through it are stored, and their senders get no reply.
func cmdSilentDB(ts *testscript.TestScript, _ bool, args []string) {
	if len(args) != 1 {
		ts.Fatalf("usage: silentdb <n>")
	}

	count, err := strconv.ParseInt(args[0], 10, 64)
	ts.Check(err)

	address, err := url.Parse(ts.Getenv(e2eDatabaseVariable))
	ts.Check(err)

	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	ts.Check(err)
	ts.Defer(func() { _ = listener.Close() })

	proxy := &silentDatabase{target: address.Host}
	proxy.left.Store(count)

	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}

			go proxy.serve(client)
		}
	}()

	address.Host = listener.Addr().String()
	ts.Setenv(e2eDatabaseVariable, address.String())
}

// serve copies both ways between a client and the server until one of them ends.
func (p *silentDatabase) serve(client net.Conn) {
	defer func() { _ = client.Close() }()

	server, err := (&net.Dialer{}).DialContext(context.Background(), "tcp", p.target)
	if err != nil {
		return
	}

	defer func() { _ = server.Close() }()

	var silent atomic.Bool

	go func() {
		defer func() { _ = client.Close() }()

		_, _ = io.Copy(replies{client, &silent}, server) //nolint:errcheck // a connection that breaks ends the copy
	}()

	_, _ = io.Copy(&requests{Writer: server, proxy: p, silent: &silent}, client) //nolint:errcheck // a connection that breaks ends the copy
}

// replies passes what the server says to the client until the connection is silent.
type replies struct {
	io.Writer

	silent *atomic.Bool
}

func (r replies) Write(sent []byte) (int, error) {
	if r.silent.Load() {
		return len(sent), nil
	}

	return r.Writer.Write(sent)
}

// requests passes what the client says to the server. The driver prepares the insert of a message and reads the reply before it sends the values, so the connection goes silent at the values.
type requests struct {
	io.Writer

	proxy    *silentDatabase
	silent   *atomic.Bool
	prepared bool
}

func (r *requests) Write(sent []byte) (int, error) {
	if r.prepared && !r.silent.Load() && r.proxy.left.Add(-1) >= 0 {
		r.silent.Store(true)
	}

	r.prepared = bytes.Contains(sent, []byte("INSERT INTO messages"))

	return r.Writer.Write(sent)
}

// adviceFlags matches the flags that an error tells the person to put into the command, and the command that they follow.
var adviceFlags = regexp.MustCompile(`put (--.+?) directly after beehest (\w+)`)

// cmdRepeatAdvice is "repeatadvice <command>": it does what the error of the last command tells the person to do, as printed. <command> is the last command, which runs again with the flags of the advice.
func cmdRepeatAdvice(ts *testscript.TestScript, _ bool, args []string) {
	if len(args) == 0 {
		ts.Fatalf("usage: repeatadvice <command>")
	}

	said := ts.ReadFile("stderr")

	if !strings.Contains(said, "run the command again") {
		found := adviceFlags.FindStringSubmatch(said)
		if found == nil {
			ts.Fatalf("the error gives no repeat: %s", said)
		}

		place := slices.Index(args, found[2]) + 1
		if place == 0 {
			ts.Fatalf("the command has no %s, where the error puts the flags", found[2])
		}

		args = slices.Insert(args, place, strings.Fields(found[1])...)
	}

	ts.Logf("the repeat: %s", strings.Join(args, " "))
	ts.Check(ts.Exec(args[0], args[1:]...))
}
