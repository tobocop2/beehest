package flow

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
)

// outageRig writes records with chosen times through the logger of an engine on Postgres.
type outageRig struct {
	text   bytes.Buffer
	logger *slog.Logger
	seen   *outage
	start  time.Time
}

func newOutageRig(t *testing.T) *outageRig {
	t.Helper()

	database, err := config.ParseDatabase(deadAddress())
	require.NoError(t, err)

	rig := &outageRig{start: time.Now()}
	rig.logger, rig.seen = newStoreLogger(&rig.text, runRedactor(nil), database)

	return rig
}

// write writes one record at the given time after the start and returns the lines that the log gained.
func (r *outageRig) write(t *testing.T, after time.Duration, message string, attrs ...slog.Attr) string {
	t.Helper()

	before := r.text.Len()
	record := slog.NewRecord(r.start.Add(after), slog.LevelError, message, 0)
	record.AddAttrs(attrs...)
	require.NoError(t, r.logger.Handler().Handle(t.Context(), record))

	return r.text.String()[before:]
}

// refusedFrom is the error of a connection that ended, with the port of this machine that the system chose.
func refusedFrom(port int) error {
	return fmt.Errorf("read the queue: %w", &net.OpError{
		Op: "read", Net: "tcp", Source: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}, Addr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 5432}, Err: errFake,
	})
}

func TestOutageLog_AnErrorThatRepeatsGivesOneLineForEachIntervalWithTheCount(t *testing.T) {
	t.Parallel()

	rig := newOutageRig(t)

	assert.Contains(t, rig.write(t, 0, "Retrying", slog.Any("error", refusedFrom(50001))), "read the queue: read tcp 127.0.0.1:50001", "the first error is written in full")
	assert.Empty(t, rig.write(t, time.Second, "Retrying", slog.Any("error", refusedFrom(50002))), "another port of this machine is the same error")
	assert.Empty(t, rig.write(t, outageLine-1, "Retrying", slog.Any("error", refusedFrom(50003))))

	line := rig.write(t, outageLine, "Retrying", slog.Any("error", refusedFrom(50004)))
	assert.Contains(t, line, "repeated=2")
	assert.Equal(t, 1, strings.Count(line, "\n"))

	assert.Empty(t, rig.write(t, outageLine+time.Second, "Retrying", slog.Any("error", refusedFrom(50005))), "the interval starts again at each line")
	assert.Equal(t, 1, rig.seen.over(), "one error has no line yet")
	assert.NotContains(t, rig.write(t, outageLine+2*time.Second, "Retrying", slog.Any("error", refusedFrom(50006))), "repeated", "the next outage starts in full")
}

// resetting is an address that reads the first message of each connection and resets it, as a tunnel with no server behind it.
func resetting(t *testing.T) string {
	t.Helper()

	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}

			tcp, ok := conn.(*net.TCPConn)
			if !ok || tcp.SetLinger(0) != nil {
				return
			}

			if _, err := tcp.Read(make([]byte, 8)); err != nil {
				return
			}

			_ = tcp.Close()
		}
	}()

	return listener.Addr().String()
}

func TestOutageLog_AnAddressThatResetsEachConnectionGivesOneLine(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"", "?sslmode=disable"} {
		rig := newOutageRig(t)
		address := "postgres://beehest@" + resetting(t) + "/x" + mode

		for range 20 {
			_, err := pgx.Connect(t.Context(), address)
			require.Error(t, err)
			rig.write(t, 0, "Retrying", slog.Any("error", err))
		}

		assert.Equal(t, 1, strings.Count(rig.text.String(), "\n"), "the driver tries with TLS and without it, and each try has a port of its own: %s", rig.text.String())
	}
}

func TestOutageLog_APortOrAClockInTheTextOfAnErrorMakesNoNewError(t *testing.T) {
	t.Parallel()

	for _, texts := range [][2]string{
		{"lookup db.example on 10.0.0.53:53: read udp 10.0.0.2:40001->10.0.0.53:53: i/o timeout", "lookup db.example on 10.0.0.53:53: read udp 10.0.0.2:53999->10.0.0.53:53: i/o timeout"},
		{"certificate has expired: current time 2026-12-27T14:30:46Z is after 2026-12-27T00:00:00Z", "certificate has expired: current time 2026-12-27T14:31:02Z is after 2026-12-27T00:00:00Z"},
	} {
		rig := newOutageRig(t)

		for index, text := range texts {
			lines := strings.Count(rig.write(t, 0, "Retrying", slog.Any("error", fmt.Errorf("%s: %w", text, io.EOF))), "\n")
			assert.Equal(t, 1-index, lines, text)
		}
	}
}

func TestOutageLog_ADifferentErrorIsNeverHidden(t *testing.T) {
	t.Parallel()

	rig := newOutageRig(t)
	refusedFor := func(code string) error { return &pgconn.PgError{Code: code, Message: "no"} }

	for _, record := range []struct {
		message string
		attrs   []slog.Attr
	}{
		{"Retrying", []slog.Attr{slog.Any("error", refusedFrom(1))}},
		{"Exception", []slog.Attr{slog.Any("error", refusedFrom(1))}},
		{"Retrying", []slog.Attr{slog.Any("error", refusedFrom(1)), slog.String("item", "12")}},
		{"Retrying", []slog.Attr{slog.Any("error", refusedFor("57P01"))}},
		{"Retrying", []slog.Attr{slog.Any("error", refusedFor("57P03"))}},
		{"Retrying", []slog.Attr{slog.Any("error", io.ErrUnexpectedEOF)}},
		{"Retrying", []slog.Attr{slog.Any("error", fmt.Errorf("dial tcp 10.0.0.1:5432: %w", io.EOF))}},
		{"Retrying", []slog.Attr{slog.Any("error", fmt.Errorf("dial tcp 10.0.0.2:5432: %w", io.EOF))}},
		{"Retrying", []slog.Attr{slog.Any("error", fmt.Errorf("write the step: %w", refusedFrom(1)))}},
	} {
		assert.NotEmpty(t, rig.write(t, 0, record.message, record.attrs...))
		assert.Empty(t, rig.write(t, 0, record.message, record.attrs...))
	}
}

func TestOutageLog_ARecordWithNoConnectionErrorIsAlwaysWritten(t *testing.T) {
	t.Parallel()

	rig := newOutageRig(t)

	for _, err := range []error{errFake, context.DeadlineExceeded, &pgconn.PgError{Code: "42P01"}} {
		assert.NotEmpty(t, rig.write(t, 0, "Retrying", slog.Any("error", err)))
		assert.NotEmpty(t, rig.write(t, 0, "Retrying", slog.Any("error", err)))
	}
}

func TestOutageLog_TheLoggersOfTheWorkersShareTheCount(t *testing.T) {
	t.Parallel()

	rig := newOutageRig(t)
	rig.logger.With("queue_name", "agents").Error("Error listing", "error", io.EOF)
	rig.logger.With("queue_name", "reviews").WithGroup("g").Error("Error listing", "error", io.EOF)

	assert.Equal(t, 1, strings.Count(rig.text.String(), "\n"))
	assert.Equal(t, 1, rig.seen.over())
	assert.False(t, rig.logger.Enabled(t.Context(), slog.LevelDebug))
}

func TestOutageLog_ManyDifferentErrorsDoNotGrowTheCountWithoutALimit(t *testing.T) {
	t.Parallel()

	rig := newOutageRig(t)

	for index := range 3 * outageKinds {
		require.NotEmpty(t, rig.write(t, 0, fmt.Sprint("Retrying ", index), slog.Any("error", io.EOF)))
	}

	assert.LessOrEqual(t, len(rig.seen.seen), outageKinds)
}

func TestOutageLog_SQLiteWritesEveryLine(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	logger, _ := newStoreLogger(&out, runRedactor(nil), config.Database{})
	logger.Error("Retrying", "error", io.EOF)
	logger.Error("Retrying", "error", io.EOF)

	assert.Equal(t, 2, strings.Count(out.String(), "\n"))
}

func TestOutageLog_AnEngineAndAClientOnPostgresHoldTheRepeatsBack(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)
	engine, err := NewEngine(t.Context(), h.opts, h.deps())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.WithoutCancel(t.Context()))) })

	reader := h.opts
	reader.StateDir = t.TempDir() + "/state"
	reader.Database = sameDatabase(t, h.opts.Database)
	client, err := OpenClient(t.Context(), reader, ReleaseDeps{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.Close()) })

	for dir, logger := range map[string]*slog.Logger{h.opts.StateDir: engine.logger, reader.StateDir: client.logger} {
		logger.Error("a try of this test", "error", io.EOF)
		logger.Error("a try of this test", "error", io.EOF)

		text, err := os.ReadFile(filepath.Clean(filepath.Join(dir, "flow.log")))
		require.NoError(t, err)
		assert.Equal(t, 1, strings.Count(string(text), "a try of this test"))
	}
}

func TestConnectionLost_EachWayThatAConnectionEndsCounts(t *testing.T) {
	t.Parallel()

	for _, err := range []error{&pgconn.ConnectError{Config: &pgconn.Config{}}, refusedFrom(1), pgconn.ErrConnClosed, io.EOF, io.ErrUnexpectedEOF, &pgconn.PgError{Code: "08006"}, &pgconn.PgError{Code: "57P01"}} {
		assert.True(t, connectionLost(err), "%T", err)
	}

	for _, err := range []error{errors.New("no such table"), context.Canceled, context.DeadlineExceeded, &pgconn.PgError{Code: "40001"}} {
		assert.False(t, connectionLost(err), "%T", err)
	}
}
