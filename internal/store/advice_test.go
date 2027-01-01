package store_test

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store"
)

// advised matches the files that a message says to move away, and whether it says to move their side files.
var advised = regexp.MustCompile(`(?i)\bmove (.+?) away( with (?:its|their) -wal and -shm files)?`)

// writtenStore returns a folder that holds testFile with one row in its -wal file, and the connection that holds the file. The statements run after the row.
func writtenStore(t *testing.T, statements ...string) (string, *sql.DB) {
	t.Helper()

	dir := t.TempDir()
	db := openTest(t, dir)

	for _, statement := range append([]string{`INSERT INTO t (x) VALUES (1)`}, statements...) {
		_, err := db.ExecContext(t.Context(), statement)
		require.NoError(t, err)
	}

	return dir, db
}

// killedStore returns a copy of the folder of writtenStore, as a process that was killed leaves it.
func killedStore(t *testing.T, statements ...string) string {
	t.Helper()

	live, _ := writtenStore(t, statements...)
	left := t.TempDir()

	for _, name := range []string{testFile, testFile + "-wal", testFile + "-shm"} {
		data, err := fs.ReadFile(os.DirFS(live), name)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(left, name), data, 0o600))
	}

	return left
}

// followAdvice moves the files that the message names out of dir, word for word.
func followAdvice(t *testing.T, dir string, message error) {
	t.Helper()

	advice := advised.FindStringSubmatch(message.Error())
	require.NotNil(t, advice, "the message names the files to move away: %v", message)

	kept := t.TempDir()

	for _, name := range strings.Split(strings.ReplaceAll(advice[1], " and ", ", "), ", ") {
		if name == "it" {
			name = testFile
		}

		require.NoError(t, os.Rename(filepath.Join(dir, name), filepath.Join(kept, name)))

		if advice[2] == "" {
			continue
		}

		for _, side := range []string{name + "-wal", name + "-shm"} {
			if err := os.Rename(filepath.Join(dir, side), filepath.Join(kept, side)); !errors.Is(err, fs.ErrNotExist) {
				require.NoError(t, err)
			}
		}
	}
}

// refusedCase is one state of testFile that a build refuses.
type refusedCase struct {
	statements []string
	broken     func(*testing.T, string)
	says       string
	killedOnly bool
}

// followRefusal opens the state of the case, does what the message says and reads the new file.
func followRefusal(t *testing.T, tc refusedCase, held bool) {
	t.Helper()

	var dir string

	if held {
		dir, _ = writtenStore(t, tc.statements...)
	} else {
		dir = killedStore(t, tc.statements...)
	}

	if tc.broken != nil {
		tc.broken(t, dir)
	}

	_, err := store.OpenSQLite(t.Context(), dir, testSpec())
	require.ErrorContains(t, err, tc.says)
	followAdvice(t, dir, err)

	fresh, err := store.OpenSQLite(t.Context(), dir, testSpec())
	require.NoError(t, err, "the new file is not the old one")

	t.Cleanup(func() { require.NoError(t, fresh.Close()) })

	var rows int

	require.NoError(t, fresh.QueryRowContext(t.Context(), `SELECT count(*) FROM t`).Scan(&rows))
	assert.Zero(t, rows, "the new file holds no row of the old one")
}

func TestOpenSQLite_AUserWhoFollowsTheMessageFindsNoOldRow(t *testing.T) {
	t.Parallel()

	cases := map[string]refusedCase{
		"a_file_of_another_schema_version": {
			statements: []string{`UPDATE beehest_schema SET version = 9`},
			says:       "schema version 9",
		},
		"a_file_with_the_header_of_another_store": {
			statements: []string{`DELETE FROM beehest_schema`, `PRAGMA user_version = 5`},
			says:       "a file of another store",
		},
		"a_file_with_a_table_of_another_owner": {
			statements: []string{`DELETE FROM beehest_schema`, `PRAGMA user_version = 0`, `CREATE TABLE other (x INTEGER)`},
			says:       "which beehest does not own",
		},
		"a_damaged_file": {
			broken: func(t *testing.T, dir string) {
				t.Helper()

				data, err := fs.ReadFile(os.DirFS(dir), testFile)
				require.NoError(t, err)

				copy(data, strings.Repeat("x", 100))
				require.NoError(t, os.WriteFile(filepath.Join(dir, testFile), data, 0o600))
			},
			says: "If the file is damaged",
		},
		"a_folder_in_the_place_of_the_file": {
			broken: func(t *testing.T, dir string) {
				t.Helper()

				require.NoError(t, os.Remove(filepath.Join(dir, testFile)))
				require.NoError(t, os.Mkdir(filepath.Join(dir, testFile), 0o700))
			},
			says:       "is a folder",
			killedOnly: true,
		},
	}

	// A killed process leaves the files with no holder. A holder is a second process that has the file open while the build refuses it.
	for name, tc := range cases {
		for _, held := range []bool{false, true} {
			if held && tc.killedOnly {
				continue
			}

			t.Run(fmt.Sprintf("%s_held_%t", name, held), func(t *testing.T) {
				t.Parallel()
				followRefusal(t, tc, held)
			})
		}
	}
}

func TestAdviseWorkflowFile_AddsTheAdviceOnlyForAFolderAndADamagedFileOfSQLite(t *testing.T) {
	t.Parallel()

	cause := errors.New("the cause")
	advice := "move dbos.db and inbox.db away with their -wal and -shm files"
	garbage := func(t *testing.T, path string) {
		t.Helper()
		require.NoError(t, os.WriteFile(path, []byte("this is not a SQLite database, and it is long enough to have a header of its own"), 0o600))
	}
	postgres, err := config.ParseDatabase("postgres://user@db.example/beehest")
	require.NoError(t, err)

	for name, test := range map[string]struct {
		database config.Database
		made     func(*testing.T, string)
		says     string
	}{
		"no_file": {made: func(*testing.T, string) {}},
		"a_good_file": {made: func(t *testing.T, path string) {
			t.Helper()

			db, err := sql.Open("sqlite", path)
			require.NoError(t, err)
			_, err = db.ExecContext(t.Context(), `CREATE TABLE t (x INTEGER)`)
			require.NoError(t, err)
			require.NoError(t, db.Close())
		}},
		"a_folder": {made: func(t *testing.T, path string) {
			t.Helper()
			require.NoError(t, os.Mkdir(path, 0o700))
		}, says: "dbos.db is a folder. Move dbos.db and inbox.db away"},
		"not_a_database":              {made: garbage, says: "If the file is damaged, " + advice},
		"a_file_left_beside_postgres": {database: postgres, made: garbage},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			test.made(t, filepath.Join(dir, store.WorkflowFile))

			got := store.AdviseWorkflowFile(t.Context(), test.database, dir, cause)

			if test.says == "" {
				assert.Equal(t, cause, got)

				return
			}

			require.ErrorIs(t, got, cause)
			assert.Contains(t, got.Error(), test.says)
		})
	}
}
