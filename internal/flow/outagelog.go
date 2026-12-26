package flow

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

const (
	// outageLine is the time between two lines of one connection error that repeats.
	outageLine = 15 * time.Second
	// outageKinds is the most connection errors that the log keeps apart. Past it the log forgets them all, so each one is written in full again.
	outageKinds = 100
)

// outage counts the connection errors of a database that the log has written already, so that an error that repeats gives one line for each interval.
type outage struct {
	mu   sync.Mutex
	seen map[string]repeat
}

// repeat is one connection error: the time of its last line, and the number of times that it came since.
type repeat struct {
	written time.Time
	since   int
}

// pass reports whether the error is written now, and how many times it came since its last line.
func (o *outage) pass(key string, now time.Time) (int, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()

	known, found := o.seen[key]
	if found && now.Sub(known.written) < outageLine {
		known.since++
		o.seen[key] = known

		return 0, false
	}

	if o.seen == nil || (!found && len(o.seen) >= outageKinds) {
		o.seen = map[string]repeat{}
	}

	o.seen[key] = repeat{written: now}

	return known.since, true
}

// over ends the outage and returns the number of errors that no line counts yet. The next error is written in full.
func (o *outage) over() int {
	o.mu.Lock()
	defer o.mu.Unlock()

	left := 0
	for _, known := range o.seen {
		left += known.since
	}

	o.seen = nil

	return left
}

// outageHandler writes the first of the connection errors that repeat, then one line for each interval with the count. It passes every other record.
// It stands before the handler that removes secrets, because that one turns each error into text.
type outageHandler struct {
	inner slog.Handler
	seen  *outage
}

func (h outageHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.inner.Enabled(ctx, level)
}

func (h outageHandler) Handle(ctx context.Context, record slog.Record) error {
	key, lost := outageKey(record)
	if !lost {
		return h.inner.Handle(ctx, record)
	}

	since, write := h.seen.pass(key, record.Time)
	if !write {
		return nil
	}

	if since > 0 {
		record = record.Clone()
		record.AddAttrs(slog.Int("repeated", since))
	}

	return h.inner.Handle(ctx, record)
}

func (h outageHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return outageHandler{inner: h.inner.WithAttrs(attrs), seen: h.seen}
}

func (h outageHandler) WithGroup(name string) slog.Handler {
	return outageHandler{inner: h.inner.WithGroup(name), seen: h.seen}
}

// outageKey names the connection error in the record: its message, its error and its other attributes. The second value is false for a record with no such error.
// The attributes that a logger adds to all its records are not in the key: one outage hits the worker of every queue with the same error.
func outageKey(record slog.Record) (string, bool) {
	var parts []string

	lost := false

	record.Attrs(func(attr slog.Attr) bool {
		if err, ok := attr.Value.Any().(error); ok && connectionLost(err) {
			lost = true

			parts = append(parts, steadyText(err))
		} else {
			parts = append(parts, attr.String())
		}

		return true
	})

	return strings.Join(append(parts, record.Message), "\n"), lost
}

// connectionLost reports whether the error says that the connection to the database failed or ended. An error that the server gives for a statement is none.
func connectionLost(err error) bool {
	if refused, ok := errors.AsType[*pgconn.PgError](err); ok {
		// The classes 08 and 57P are the end of a connection and a server that stops or starts.
		return strings.HasPrefix(refused.Code, "08") || strings.HasPrefix(refused.Code, "57P")
	}

	_, connect := errors.AsType[*pgconn.ConnectError](err)
	_, network := errors.AsType[*net.OpError](err)

	return connect || network || errors.Is(err, pgconn.ErrConnClosed) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

// steadyText is the text of a connection error without the port of this machine, which differs for each connection.
func steadyText(err error) string {
	if network, ok := errors.AsType[*net.OpError](err); ok && network.Source != nil {
		return strings.ReplaceAll(err.Error(), network.Source.String(), "")
	}

	return err.Error()
}
