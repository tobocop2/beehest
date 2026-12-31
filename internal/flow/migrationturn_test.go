package flow

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
)

// session opens one connection to the database and closes it when the test ends.
func session(t *testing.T, database config.Database) *pgx.Conn {
	t.Helper()

	conn, err := pgx.Connect(t.Context(), database.URL())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(context.WithoutCancel(t.Context())) })

	return conn
}

// poolOf is the pool of the database, which the test closes when it ends.
func poolOf(t *testing.T, database config.Database) *pgxpool.Pool {
	t.Helper()

	pool, err := database.Pool(t.Context())
	require.NoError(t, err)
	t.Cleanup(database.Close)

	return pool
}

// execAll runs the statements on the connection in order.
func execAll(t *testing.T, conn *pgx.Conn, statements ...string) {
	t.Helper()

	for _, one := range statements {
		_, err := conn.Exec(t.Context(), one)
		require.NoError(t, err, one)
	}
}

// counted reads one count.
func counted(t *testing.T, conn *pgx.Conn, query string, args ...any) int {
	t.Helper()

	var count int

	require.NoError(t, conn.QueryRow(t.Context(), query, args...).Scan(&count))

	return count
}

// The queries about the turns of one database.
const (
	heldTurns    = `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND granted AND objid = $1::bigint AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`
	askedTurns   = `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid() AND (query LIKE '%pg_try_advisory_xact_lock(%' OR query = 'ROLLBACK')`
	waitingTurns = `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND state = 'idle' AND query = 'ROLLBACK'`
	librarySpace = `SELECT count(*) FROM information_schema.schemata WHERE schema_name = 'dbos'`
)

// openInBackground opens a client of the database in the background and returns its result.
func openInBackground(t *testing.T, h *harness, limit time.Duration) <-chan error {
	t.Helper()

	opts := h.opts
	opts.Database = sameDatabase(t, h.opts.Database)

	ctx, cancel := context.WithTimeout(t.Context(), limit)
	done := make(chan error, 1)

	go func() {
		defer cancel()

		client, err := OpenClient(ctx, opts, ReleaseDeps{})
		if err == nil {
			err = client.Close()
		}

		done <- err
	}()

	return done
}

func TestOpenClient_ACommandMakesNoTableWhileAnotherHasTheTurnAndGoesOnWhenThatOneEnds(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)
	watch := session(t, h.opts.Database)

	first, _, err := takeMigrationTurn(t.Context(), poolOf(t, sameDatabase(t, h.opts.Database)), nil)
	require.NoError(t, err)
	t.Cleanup(func() { endMigrationTurn(t.Context(), first) })

	second := openInBackground(t, h, openLimit)

	// A command that waits holds no transaction: an index build could wait for its end.
	soon(t, func() bool { return counted(t, watch, waitingTurns) == 1 }, "the second command asks for the turn and ends the transaction of its try")
	assert.Zero(t, counted(t, watch, librarySpace), "the second command made nothing")
	assert.Empty(t, second, "the second command waits")

	// The process of the first command dies: its connection ends with no word to the server.
	require.NoError(t, first.PgConn().Conn().Close())

	require.NoError(t, <-second)
	assert.Equal(t, 1, counted(t, watch, librarySpace))
}

func TestOpenClient_ACommandThatIsStoppedStopsWaitingForItsTurn(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)

	first, _, err := takeMigrationTurn(t.Context(), poolOf(t, sameDatabase(t, h.opts.Database)), nil)
	require.NoError(t, err)
	t.Cleanup(func() { endMigrationTurn(t.Context(), first) })

	ctx, stop := context.WithCancel(t.Context())
	defer stop()

	opts := h.opts
	opts.Database = sameDatabase(t, h.opts.Database)
	stopped := make(chan error, 1)

	go func() {
		_, err := OpenClient(ctx, opts, ReleaseDeps{})
		stopped <- err
	}()

	watch := session(t, h.opts.Database)
	soon(t, func() bool { return counted(t, watch, waitingTurns) == 1 }, "the command asked for its turn")

	// The server answers before the command reads the answer. A second try shows that the command waits.
	var asked time.Time

	require.NoError(t, watch.QueryRow(t.Context(), `SELECT coalesce(max(query_start), now()) FROM pg_stat_activity WHERE datname = current_database() AND query = 'ROLLBACK'`).Scan(&asked))
	soon(t, func() bool { return counted(t, watch, waitingTurns+` AND query_start > $1`, asked) == 1 }, "the command waits for its turn")
	stop()

	err = <-stopped

	require.ErrorContains(t, err, "cannot make the workflow tables in the database at "+h.opts.Database.Host()+": stopped while it waited for another command")
	require.ErrorContains(t, err, context.Canceled.Error())
	soon(t, func() bool { return counted(t, watch, askedTurns) == 1 }, "the stopped command closes the connection of its wait")
}

// A command that waits longer than a moment says on the terminal what it waits for, once.
func TestOpenClient_ACommandThatWaitsLongSaysWhatItWaitsFor(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)

	first, _, err := takeMigrationTurn(t.Context(), poolOf(t, sameDatabase(t, h.opts.Database)), nil)
	require.NoError(t, err)

	said := &safeBuffer{}
	h.opts.Progress = said
	start := time.Now()
	opened := openInBackground(t, h, openLimit)

	soon(t, func() bool { return said.String() != "" }, "the command says that it waits")
	assert.GreaterOrEqual(t, time.Since(start), migrationNotice, "a short wait is not said")
	// Some more tries follow the line.
	time.Sleep(5 * migrationPause)
	endMigrationTurn(t.Context(), first)

	require.NoError(t, <-opened)
	assert.Equal(t, "waiting for "+migrationBlocker+"\n", said.String())
}

// The address of a database can set the size of the pool. Only the parser of the pool knows such a setting.
func TestOpenClient_AnAddressWithASettingOfThePoolOpens(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)
	address, err := url.Parse(h.opts.Database.URL())
	require.NoError(t, err)

	query := address.Query()
	query.Set("pool_max_conns", "4")
	address.RawQuery = query.Encode()

	opts := h.opts
	opts.Database, err = config.ParseDatabase(address.String())
	require.NoError(t, err)

	client, err := OpenClient(t.Context(), opts, ReleaseDeps{})
	require.NoError(t, err)
	require.NoError(t, client.Close())
}

// A server can refuse the lock to a role. The connection that asked stays open until the command closes it.
func TestTakeMigrationTurn_ARefusedCommandLeavesNoSession(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)
	admin := session(t, h.opts.Database)

	var role string

	require.NoError(t, admin.QueryRow(t.Context(), `SELECT current_database() || '_refused'`).Scan(&role))
	execAll(t, admin, `CREATE ROLE `+role+` LOGIN PASSWORD 'refused'`, `REVOKE EXECUTE ON FUNCTION pg_try_advisory_xact_lock(bigint) FROM PUBLIC`)
	t.Cleanup(func() {
		_, err := admin.Exec(context.WithoutCancel(t.Context()), `DROP ROLE `+role)
		assert.NoError(t, err)
	})

	address, err := url.Parse(h.opts.Database.URL())
	require.NoError(t, err)

	address.User = url.UserPassword(role, "refused")
	settings, err := pgxpool.ParseConfig(address.String())
	require.NoError(t, err)

	// The test keeps each network connection. A connection that nothing holds is closed by the garbage collector, and that would hide a missing close.
	var dialed []net.Conn

	settings.ConnConfig.DialFunc = func(ctx context.Context, network, to string) (net.Conn, error) {
		conn, err := new(net.Dialer).DialContext(ctx, network, to)
		dialed = append(dialed, conn)

		return conn, err
	}

	pool, err := pgxpool.NewWithConfig(t.Context(), settings)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	_, _, err = takeMigrationTurn(t.Context(), pool, nil)

	require.ErrorContains(t, err, "permission denied")
	require.Len(t, dialed, 1)
	assert.ErrorIs(t, dialed[0].SetDeadline(time.Time{}), net.ErrClosed, "the refused command closes its connection")
}

// The server goes on with the index build of a command that died. The next command waits for its end: its migration would drop the half built index.
func TestOpenClient_ACommandWaitsForTheIndexBuildThatADeadCommandLeft(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)
	require.NoError(t, <-openInBackground(t, h, openLimit))

	watch := session(t, h.opts.Database)

	// This snapshot holds the build back, so it lasts as long as the test wants.
	older := session(t, h.opts.Database)
	execAll(t, older, `BEGIN ISOLATION LEVEL REPEATABLE READ`, `SELECT 1`)

	left := session(t, h.opts.Database)
	built := make(chan error, 1)

	go func() {
		_, err := left.Exec(t.Context(), `CREATE INDEX CONCURRENTLY left_behind ON dbos.workflow_status (workflow_uuid)`)
		built <- err
	}()

	soon(t, func() bool {
		return counted(t, watch, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event = 'virtualxid' AND query LIKE '%left_behind%'`) == 1
	}, "the index build waits for the older snapshot")

	opened := openInBackground(t, h, openLimit)

	soon(t, func() bool { return counted(t, watch, waitingTurns) == 1 }, "the command waits for the build")

	execAll(t, older, `COMMIT`)
	require.NoError(t, <-built)
	require.NoError(t, <-opened)
}

// VACUUM and ANALYZE take on a table the lock that an index build takes. A command beside them has nothing to wait for.
func TestOpenClient_ACommandOpensBesideAnOpenTransactionThatAnalyzed(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)
	require.NoError(t, <-openInBackground(t, h, openLimit))

	analyst := session(t, h.opts.Database)
	execAll(t, analyst, `BEGIN`, `ANALYZE dbos.workflow_status`, `CREATE STATISTICS beside ON workflow_uuid, status FROM dbos.workflow_status`)

	require.NoError(t, <-openInBackground(t, h, openLimit))
}

// The server builds the entry of a new index after the build began. A command that looks in between waits too.
func TestOpenClient_ACommandWaitsForAnIndexBuildThatHasNoIndexYet(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)
	require.NoError(t, <-openInBackground(t, h, openLimit))

	watch := session(t, h.opts.Database)

	// This lock holds the build back before it can write the entry of its index.
	catalog := session(t, h.opts.Database)
	execAll(t, catalog, `BEGIN`, `LOCK TABLE pg_catalog.pg_index IN SHARE MODE`)

	left := session(t, h.opts.Database)
	built := make(chan error, 1)

	go func() {
		_, err := left.Exec(t.Context(), `CREATE INDEX CONCURRENTLY left_behind ON dbos.workflow_status (workflow_uuid)`)
		built <- err
	}()

	soon(t, func() bool {
		return counted(t, watch, `SELECT count(*) FROM pg_stat_progress_create_index WHERE datname = current_database()`) == 1
	}, "the index build began")
	require.Zero(t, counted(t, watch, `SELECT count(*) FROM pg_class WHERE relname = 'left_behind'`))

	opened := openInBackground(t, h, openLimit)

	soon(t, func() bool { return counted(t, watch, waitingTurns) == 1 }, "the command waits for the build")

	execAll(t, catalog, `COMMIT`)
	require.NoError(t, <-built)
	require.NoError(t, <-opened)
}

// The server goes on with a drop of an index too. No view lists the progress of a drop.
func TestOpenClient_ACommandWaitsForTheIndexDropThatADeadCommandLeft(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)
	require.NoError(t, <-openInBackground(t, h, openLimit))

	watch := session(t, h.opts.Database)
	execAll(t, watch, `CREATE INDEX left_behind ON dbos.workflow_status (workflow_uuid)`)

	// This transaction read the table, and the drop waits for its end.
	reader := session(t, h.opts.Database)
	execAll(t, reader, `BEGIN`, `SELECT 1 FROM dbos.workflow_status LIMIT 1`)

	left := session(t, h.opts.Database)
	dropped := make(chan error, 1)

	go func() {
		_, err := left.Exec(t.Context(), `DROP INDEX CONCURRENTLY dbos.left_behind`)
		dropped <- err
	}()

	soon(t, func() bool {
		return counted(t, watch, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event = 'virtualxid' AND query LIKE '%left_behind%'`) == 1
	}, "the drop waits for the reader")

	opened := openInBackground(t, h, openLimit)

	soon(t, func() bool { return counted(t, watch, waitingTurns) == 1 }, "the command waits for the drop")

	execAll(t, reader, `COMMIT`)
	require.NoError(t, <-dropped)
	require.NoError(t, <-opened)
}

// The stores wait for their own lock inside a statement. A command that makes the tables of the library takes another lock.
func TestOpenClient_TheTablesAreMadeWhileAStoreMakesItsOwn(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)
	execAll(t, session(t, h.opts.Database), `SELECT pg_advisory_lock(4131304)`)

	require.NoError(t, <-openInBackground(t, h, openLimit))
}

// An index build waits for every older snapshot. A transaction that keeps its snapshot between statements would keep the build of its own command waiting for ever.
func TestOpenClient_ADatabaseWhoseTransactionsKeepTheirSnapshotOpens(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)
	admin := session(t, h.opts.Database)
	execAll(t, admin, `DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET default_transaction_isolation = ''repeatable read''', current_database()); END $$`)

	require.NoError(t, <-openInBackground(t, h, openLimit))
}

// A server can end a session that is idle in a transaction. The turn is one, so it takes that limit off.
func TestOpenClient_TheTurnOutlivesTheIdleLimitOfTheServer(t *testing.T) {
	t.Parallel()

	const idleLimit = 500 * time.Millisecond

	h := postgresHarness(t)
	watch := session(t, h.opts.Database)

	// This snapshot holds the first index build of the library back, so the turn lasts as long as the test wants.
	older := session(t, h.opts.Database)
	execAll(t, older, `SET idle_in_transaction_session_timeout = 0`, `BEGIN ISOLATION LEVEL REPEATABLE READ`, `SELECT 1`)
	execAll(t, watch, `DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET idle_in_transaction_session_timeout = ''500ms''', current_database()); END $$`)

	opened := openInBackground(t, h, openLimit)

	soon(t, func() bool {
		return counted(t, watch, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event = 'virtualxid' AND query LIKE '%CONCURRENTLY%'`) == 1
	}, "an index build waits for the older snapshot")
	require.Never(t, func() bool { return counted(t, watch, heldTurns, migrationLockKey) != 1 }, 3*idleLimit, idleLimit/10, "the command keeps its turn")

	execAll(t, older, `COMMIT`)
	require.NoError(t, <-opened)
}

// The server ends the connection of a turn soon after the machine of its command is gone, as it ends the lock of an engine.
func TestTakeMigrationTurn_TheServerFreesTheTurnOfADeadMachine(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)
	turn, _, err := takeMigrationTurn(t.Context(), poolOf(t, sameDatabase(t, h.opts.Database)), nil)
	require.NoError(t, err)
	t.Cleanup(func() { endMigrationTurn(t.Context(), turn) })

	assert.Equal(t, 10, counted(t, turn, `SELECT current_setting('tcp_keepalives_idle')::int`))
}

func TestMigrateInTurn_AServerThatDoesNotAnswerGivesTheError(t *testing.T) {
	t.Parallel()

	database, err := config.ParseDatabase(deadAddress())
	require.NoError(t, err)

	require.ErrorContains(t, migrateInTurn(t.Context(), poolOf(t, database), database, slog.New(slog.DiscardHandler), nil), "connect")
}

// Only a server with a transaction limit gets one more setting in the address: a pooler can refuse a setting that it does not know.
func TestMigrationAddress_OnlyALimitedServerGetsTheSetting(t *testing.T) {
	t.Parallel()

	database, err := config.ParseDatabase("postgres://beehest@db.example.test:5432/beehest?sslmode=disable")
	require.NoError(t, err)

	assert.Equal(t, database.URL(), migrationAddress(database, false))
	assert.Equal(t, database.URL()+"&transaction_timeout=0", migrationAddress(database, true))
}

// limitTransactions gives each new session of the database of the harness a transaction limit. A server before Postgres 17 has no such limit, and the answer is false.
func limitTransactions(t *testing.T, h *harness, limit time.Duration) bool {
	t.Helper()

	admin := session(t, h.opts.Database)
	if counted(t, admin, `SELECT count(*) FROM pg_settings WHERE name = 'transaction_timeout'`) == 0 {
		return false
	}

	var name string

	require.NoError(t, admin.QueryRow(t.Context(), `SELECT current_database()`).Scan(&name))
	execAll(t, admin, fmt.Sprintf(`ALTER DATABASE %s SET transaction_timeout = %d`, name, limit.Milliseconds()))

	return true
}

// shown reads a setting of the session with a plain query, which keeps no snapshot.
func shown(t *testing.T, conn *pgx.Conn, setting string) string {
	t.Helper()

	results, err := conn.PgConn().Exec(t.Context(), `SHOW `+setting).ReadAll()
	require.NoError(t, err)

	return string(results[0].Rows[0][0])
}

// The transaction of the turn stays open while the tables are made, which can take longer than the transaction limit of the server.
func TestTakeMigrationTurn_NoTransactionLimitOfTheServerEndsTheTurn(t *testing.T) {
	t.Parallel()

	const limit = 2 * time.Second

	h := postgresHarness(t)
	limits := limitTransactions(t, h, limit)

	turn, limited, err := takeMigrationTurn(t.Context(), poolOf(t, sameDatabase(t, h.opts.Database)), nil)
	require.NoError(t, err)
	t.Cleanup(func() { endMigrationTurn(t.Context(), turn) })

	assert.Equal(t, limits, limited)

	// The server ends a transaction by its own clock.
	time.Sleep(limit + time.Second)

	assert.Equal(t, 1, counted(t, session(t, h.opts.Database), heldTurns, migrationLockKey))

	if !limits {
		return
	}

	assert.Equal(t, "0", shown(t, turn, "transaction_timeout"))
	execAll(t, turn, `COMMIT`)
	assert.Equal(t, "2s", shown(t, turn, "transaction_timeout"), "the setting goes back when the step ends")
}

// A statement of the library that takes longer than the transaction limit of the server still ends well. A trigger of the server makes one such statement.
func TestOpenClient_ATransactionLimitOfTheServerEndsNoStatementOfTheFirstStart(t *testing.T) {
	t.Parallel()

	const limit = 3 * time.Second

	h := postgresHarness(t)
	if !limitTransactions(t, h, limit) {
		t.Skip("the server is older than Postgres 17 and has no transaction limit")
	}

	admin := session(t, h.opts.Database)
	execAll(t, admin,
		`CREATE FUNCTION public.slow_table() RETURNS event_trigger LANGUAGE plpgsql AS $$ BEGIN `+
			`IF EXISTS (SELECT FROM pg_event_trigger_ddl_commands() WHERE object_identity = 'dbos.workflow_status') THEN PERFORM pg_sleep(4); END IF; END $$`,
		`CREATE EVENT TRIGGER slow_table ON ddl_command_end WHEN TAG IN ('CREATE TABLE') EXECUTE FUNCTION public.slow_table()`)

	require.NoError(t, <-openInBackground(t, h, openLimit))
	assert.Equal(t, 1, counted(t, admin, librarySpace))
}

// The address of the migration changes only when the server limits the time of a transaction: a pooler can refuse a setting that it does not know.
func TestTakeMigrationTurn_ADatabaseWithNoTransactionLimitHasNone(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)

	turn, limited, err := takeMigrationTurn(t.Context(), poolOf(t, sameDatabase(t, h.opts.Database)), nil)
	require.NoError(t, err)
	t.Cleanup(func() { endMigrationTurn(t.Context(), turn) })

	assert.False(t, limited)
}
