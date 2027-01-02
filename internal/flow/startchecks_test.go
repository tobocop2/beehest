package flow

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// namesIn returns the names in dir, and in the folders under it.
func namesIn(t *testing.T, dir string) []string {
	t.Helper()

	var names []string

	require.NoError(t, fs.WalkDir(os.DirFS(dir), ".", func(path string, _ fs.DirEntry, err error) error {
		names = append(names, path)

		return err
	}))

	return names
}

func TestCheckLogFile_PassesAndChangesNothing(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "state")
	require.NoError(t, CheckLogFile(missing))
	assert.NoDirExists(t, missing)

	empty := t.TempDir()
	require.NoError(t, CheckLogFile(empty))
	assert.Equal(t, []string{"."}, namesIn(t, empty), "the check makes no file")

	held := t.TempDir()
	log := filepath.Join(held, logFileName)
	require.NoError(t, os.WriteFile(log, []byte("kept\n"), 0o600))
	before, err := os.Stat(log)
	require.NoError(t, err)

	require.NoError(t, CheckLogFile(held))

	after, err := os.Stat(log)
	require.NoError(t, err)
	assert.Equal(t, before.ModTime(), after.ModTime())
	assert.Equal(t, before.Mode(), after.Mode())
	text, err := os.ReadFile(log) //nolint:gosec // a file of the test
	require.NoError(t, err)
	assert.Equal(t, "kept\n", string(text))

	linked := t.TempDir()
	require.NoError(t, os.Symlink("later.log", filepath.Join(linked, logFileName)))
	require.NoError(t, CheckLogFile(linked), "a run makes the target of the link")
	assert.Equal(t, []string{".", logFileName}, namesIn(t, linked))
}

func TestCheckLogFile_RefusesWhatARunCannotOpen(t *testing.T) {
	t.Parallel()

	for name, prepare := range map[string]func(t *testing.T, state string){
		"a file with no write right": func(t *testing.T, state string) {
			t.Helper()
			require.NoError(t, os.WriteFile(filepath.Join(state, logFileName), nil, 0o400))
		},
		"a folder": func(t *testing.T, state string) {
			t.Helper()
			require.NoError(t, os.Mkdir(filepath.Join(state, logFileName), 0o700))
		},
		"a pipe with no reader": func(t *testing.T, state string) {
			t.Helper()
			require.NoError(t, syscall.Mkfifo(filepath.Join(state, logFileName), 0o600))
		},
		"a link into a folder that is not there": func(t *testing.T, state string) {
			t.Helper()
			require.NoError(t, os.Symlink(filepath.Join("none", "flow.log"), filepath.Join(state, logFileName)))
		},
		"no file in a folder with no write right": func(t *testing.T, state string) {
			t.Helper()
			require.NoError(t, exectest.ChmodFolder(state, 0o500))
			t.Cleanup(func() { assert.NoError(t, exectest.ChmodFolder(state, 0o700)) })
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			state := t.TempDir()
			prepare(t, state)

			err := CheckLogFile(state)

			require.ErrorContains(t, err, "open the log file: ")
			require.ErrorContains(t, err, "Give your user the right to write this file, or move it away")
		})
	}
}

func TestCheckLogFile_SaysWhatTheStartOfAnEngineSays(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	require.NoError(t, os.WriteFile(filepath.Join(h.opts.StateDir, logFileName), nil, 0o400))

	checked := CheckLogFile(h.opts.StateDir)
	require.Error(t, checked)

	_, started := NewEngine(t.Context(), h.opts, h.deps())
	require.ErrorContains(t, started, checked.Error())
}

func TestCheckDatabase_RefusesTheNamesThatARunRefusesAndMakesNoFile(t *testing.T) {
	t.Parallel()

	var database config.Database

	empty := t.TempDir()
	require.NoError(t, CheckDatabase(t.Context(), database, empty))
	assert.Equal(t, []string{"."}, namesIn(t, empty))
	require.NoError(t, CheckDatabase(t.Context(), database, filepath.Join(empty, "state")))

	linked := t.TempDir()
	elsewhere := filepath.Join(t.TempDir(), "dbos.db")
	require.NoError(t, os.WriteFile(elsewhere, nil, 0o600))
	require.NoError(t, os.Symlink(elsewhere, filepath.Join(linked, databaseFile)))
	require.NoError(t, CheckDatabase(t.Context(), database, linked), "a run takes a link at the workflow file")

	for name, tc := range map[string]struct {
		prepare func(t *testing.T, state string)
		want    string
	}{
		"a workflow file with no write right": {func(t *testing.T, state string) {
			t.Helper()
			require.NoError(t, os.WriteFile(filepath.Join(state, databaseFile), nil, 0o400))
		}, "cannot open dbos.db: "},
		"a folder at the workflow file": {func(t *testing.T, state string) {
			t.Helper()
			require.NoError(t, os.Mkdir(filepath.Join(state, databaseFile), 0o700))
		}, "cannot open dbos.db: "},
		"a folder at the ledger": {func(t *testing.T, state string) {
			t.Helper()
			require.NoError(t, os.Mkdir(filepath.Join(state, "ledger.db"), 0o700))
		}, "ledger.db is a folder. Move ledger.db"},
		"a link at the inbox": {func(t *testing.T, state string) {
			t.Helper()
			require.NoError(t, os.Symlink("gone", filepath.Join(state, "inbox.db")))
		}, "inbox.db is a symbolic link. Remove the link"},
		"a link beside the local store": {func(t *testing.T, state string) {
			t.Helper()
			require.NoError(t, os.Symlink("gone", filepath.Join(state, "local.db-wal")))
		}, "local.db-wal is a symbolic link. Remove the link"},
		"a folder beside the workflow file": {func(t *testing.T, state string) {
			t.Helper()
			require.NoError(t, os.Mkdir(filepath.Join(state, databaseFile+"-wal"), 0o700))
		}, "dbos.db-wal is not a file. Remove dbos.db-wal"},
		"a link to nothing beside the workflow file": {func(t *testing.T, state string) {
			t.Helper()
			require.NoError(t, os.Symlink("gone", filepath.Join(state, databaseFile+"-wal")))
		}, "dbos.db-wal is a link to nothing. Remove the link"},
		"a folder beside the ledger": {func(t *testing.T, state string) {
			t.Helper()
			require.NoError(t, os.Mkdir(filepath.Join(state, "ledger.db-shm"), 0o700))
		}, "ledger.db-shm is not a file. Remove ledger.db-shm"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			state := t.TempDir()
			tc.prepare(t, state)
			before := namesIn(t, state)

			require.ErrorContains(t, CheckDatabase(t.Context(), database, state), tc.want)
			assert.Equal(t, before, namesIn(t, state))
		})
	}
}

func TestCheckDatabase_PassesBesideARunningEngineOnSQLiteAndTakesNoFile(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.engine(t)
	before := namesIn(t, h.opts.StateDir)

	require.NoError(t, CheckDatabase(t.Context(), h.opts.Database, h.opts.StateDir))
	require.NoError(t, CheckLogFile(h.opts.StateDir))

	assert.Subset(t, before, namesIn(t, h.opts.StateDir), "the checks add no file")
}

func TestCheckDatabase_SaysWhatTheStartOfAnEngineSaysWhenNoPostgresServerAnswers(t *testing.T) {
	t.Parallel()

	database, err := config.ParseDatabase(deadAddress())
	require.NoError(t, err)
	t.Cleanup(database.Close)

	h := newHarness(t)
	h.opts.Database = database

	checked := CheckDatabase(t.Context(), database, h.opts.StateDir)
	require.ErrorContains(t, checked, "cannot reach the database at ")
	assert.NotContains(t, checked.Error(), deadWord)

	_, started := NewEngine(t.Context(), h.opts, h.deps())
	require.ErrorContains(t, started, checked.Error())
}

// The test opens Postgres through storetest.NewPostgres, which skips when BEEHEST_TEST_POSTGRES names no server.
func TestCheckDatabase_MakesNoSchemaInAPostgresDatabase(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)

	require.NoError(t, CheckDatabase(t.Context(), database, t.TempDir()))

	pool, err := database.Pool(t.Context())
	require.NoError(t, err)

	var schemas int

	require.NoError(t, pool.QueryRow(t.Context(), `SELECT count(*) FROM information_schema.schemata WHERE schema_name IN ('dbos', 'beehest')`).Scan(&schemas))
	assert.Zero(t, schemas)
}

func TestCheckDatabase_PassesBesideARunningEngineOnPostgres(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)
	h.engine(t)

	require.NoError(t, CheckDatabase(t.Context(), sameDatabase(t, h.opts.Database), h.opts.StateDir), "the check takes no lock of the engine")
}
