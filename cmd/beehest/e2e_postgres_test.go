package main

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/rogpeppe/go-internal/testscript"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// The scripts that run on Postgres start with [!postgres] skip, and then "pgdatabase". The condition and the server are the ones of the Go tests:
// the variable BEEHEST_TEST_POSTGRES names the server, and a machine without it skips the script.

const (
	e2ePostgresCondition = "postgres"
	e2eDatabaseVariable  = "BEEHEST_DATABASE_URL"
	e2eQueryLimit        = 30 * time.Second
)

const (
	e2eUserManagerCondition = "usermanager"
	e2eSandboxCondition     = "sandbox"
	e2eDashFaultCondition   = "dashfault"
	e2eRootCondition        = "root"
	e2eFlockCondition       = "flock"
	e2eHostRuntimeVariable  = "HOST_XDG_RUNTIME_DIR"
	e2eHostSystemdRunDir    = "HOST_SYSTEMD_RUN_DIR"
)

// systemdRunDir is the folder of the systemd-run that the PATH of the test names, the one that the product starts. It is empty when there is none.
func systemdRunDir() string {
	found, err := exec.LookPath("systemd-run")
	if err != nil {
		return ""
	}

	return filepath.Dir(found)
}

// hostRuntimeDir is the runtime folder of the user that runs the tests, where the user bus lives.
func hostRuntimeDir() string {
	if dir := config.ProcessEnv()["XDG_RUNTIME_DIR"]; dir != "" {
		return dir
	}

	return filepath.Join("/run/user", strconv.Itoa(os.Getuid()))
}

// e2eCondition answers the conditions of a script that testscript does not know.
// "dashfault" is true under a dash that changes non-ASCII names.
// "postgres" is true when BEEHEST_TEST_POSTGRES names a server. "usermanager" is true when systemd-run and the user bus of the test user exist.
// "root" is true when root runs the tests, so a folder with no write permission stops nothing.
// "flock" is true when flock is on PATH. On a Linux machine with none, it fails the script.
func e2eCondition(name string) (bool, error) {
	switch name {
	case e2eFlockCondition:
		return exectest.Flock()
	case e2eRootCondition:
		return os.Geteuid() == 0, nil
	case e2ePostgresCondition:
		return config.ProcessEnv()[storetest.PostgresVariable] != "", nil
	case e2eUserManagerCondition:
		if systemdRunDir() == "" {
			return false, nil
		}

		info, err := os.Stat(filepath.Join(hostRuntimeDir(), "bus"))

		return err == nil && info.Mode().Type() == os.ModeSocket, nil
	case e2eSandboxCondition:
		_, err := gitreads.ChooseEnforcer("")

		return err == nil, nil
	case e2eDashFaultCondition:
		return dashChangesNames(), nil
	default:
		return false, &unknownCondition{name}
	}
}

// dashChangesNames assigns "\u00fc" in dash, in the locale of a script, and reports whether the bytes come back changed.
func dashChangesNames() bool {
	const name = "\u00fc"

	cmd := exec.CommandContext(context.Background(), "dash", "-c", `x=$1; printf %s "$x"`, "dash", name)
	cmd.Env = []string{"LC_ALL=C"}
	out, err := cmd.Output()

	return err == nil && string(out) != name
}

// unknownCondition is the refusal of a condition that no script may use.
type unknownCondition struct{ name string }

func (c *unknownCondition) Error() string { return "unknown condition " + c.name }

// scriptScratch lets a script hold a scratch database: a failure stops the script, and the database is dropped when the script ends.
type scriptScratch struct{ ts *testscript.TestScript }

func (scriptScratch) Helper() {}

func (s scriptScratch) Skipf(format string, args ...any) { s.ts.Fatalf(format, args...) }

func (s scriptScratch) Fatalf(format string, args ...any) { s.ts.Fatalf(format, args...) }

func (s scriptScratch) Cleanup(fn func()) { s.ts.Defer(fn) }

func (scriptScratch) Name() string { return "an e2e script" }

func (scriptScratch) Context() context.Context { return context.Background() }

// cmdPgDatabase is "pgdatabase": it makes a new empty database on the server of BEEHEST_TEST_POSTGRES, drops it when the script ends,
// and sets BEEHEST_DATABASE_URL to its address, so every beehest command of the script runs on Postgres.
func cmdPgDatabase(ts *testscript.TestScript, _ bool, args []string) {
	if len(args) != 0 {
		ts.Fatalf("usage: pgdatabase")
	}

	ts.Setenv(e2eDatabaseVariable, storetest.NewPostgresFor(scriptScratch{ts}).URL())
}

// cmdDBQuery is "dbquery <want> <statement>": it runs the statement on the database of BEEHEST_DATABASE_URL and fails unless the rows are <want>.
// The columns of a row are joined by a tab and the rows by a new line. The script reads the database itself, with no psql, so the proof that a row is in Postgres does not depend on beehest.
func cmdDBQuery(ts *testscript.TestScript, _ bool, args []string) {
	if len(args) != 2 {
		ts.Fatalf("usage: dbquery <want> <statement>")
	}

	database, err := config.ParseDatabase(ts.Getenv(e2eDatabaseVariable))
	if err != nil {
		ts.Fatalf("dbquery: %v", err)
	}

	got, err := queryRows(database, args[1])
	if err != nil {
		ts.Fatalf("dbquery: %s", database.Redact(err.Error()))
	}

	if got != args[0] {
		ts.Fatalf("dbquery: %s\nwant %q\ngot  %q", args[1], args[0], got)
	}
}

// queryRows runs the statement and returns its rows as text.
func queryRows(database config.Database, statement string) (string, error) {
	conn, err := pgx.ParseConfig(database.URL())
	if err != nil {
		return "", err
	}

	db := stdlib.OpenDB(*conn)

	defer func() { _ = db.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), e2eQueryLimit)
	defer cancel()

	rows, err := db.QueryContext(ctx, statement)
	if err != nil {
		return "", err
	}

	defer func() { _ = rows.Close() }()

	columns, err := rows.Columns()
	if err != nil {
		return "", err
	}

	var lines []string

	for rows.Next() {
		cells := make([]sql.NullString, len(columns))
		targets := make([]any, len(columns))

		for i := range cells {
			targets[i] = &cells[i]
		}

		if err := rows.Scan(targets...); err != nil {
			return "", err
		}

		texts := make([]string, len(cells))
		for i, cell := range cells {
			texts[i] = cell.String
		}

		lines = append(lines, strings.Join(texts, "\t"))
	}

	return strings.Join(lines, "\n"), rows.Err()
}
