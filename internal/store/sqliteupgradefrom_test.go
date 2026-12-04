package store_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/store"
)

func TestOpenSQLite_TakesAHeaderFromTheUpgradeFieldUpToTheVersionBefore(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		from   int
		header string
		want   string
	}{
		{name: "upgrades_a_header_at_the_field", from: 1, header: "1"},
		{name: "upgrades_a_header_above_the_field", from: 1, header: "2"},
		{name: "default_field_upgrades_the_version_before", from: 0, header: "2"},
		{name: "default_field_refuses_a_lower_header", from: 0, header: "1", want: "cannot open test.db: the file has schema version 1, and this build upgrades from version 2. Use a build that knows version 1 to read it, or move test.db away"},
		{name: "refuses_a_header_below_the_field", from: 2, header: "1", want: "cannot open test.db: the file has schema version 1, and this build upgrades from version 2. Use a build that knows version 1 to read it, or move test.db away"},
		{name: "refuses_a_header_at_the_build_version_as_a_file_of_another_store", from: 1, header: "3",
			want: "cannot open test.db: the file has no schema version for the store test, and its SQLite header holds version 3. It is a file of another store, or a damaged file. Move test.db away, and beehest makes a new file"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			rawExec(t, filepath.Join(dir, testFile), `CREATE TABLE t (x INTEGER); INSERT INTO t (x) VALUES (5); PRAGMA user_version = `+tc.header)

			spec := store.SQLiteFile{Name: testFile, Store: "test", Schema: `CREATE TABLE IF NOT EXISTS t (x INTEGER);`, Version: 3, UpgradeFrom: tc.from,
				Upgrade: `ALTER TABLE t ADD COLUMN y INTEGER NOT NULL DEFAULT 7;`, Owned: []string{"t"}, BusyMs: 1000}

			db, err := store.OpenSQLite(t.Context(), dir, spec)
			if tc.want != "" {
				require.EqualError(t, err, tc.want)

				return
			}

			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })

			var y int

			require.NoError(t, db.QueryRowContext(t.Context(), `SELECT y FROM t`).Scan(&y))
			assert.Equal(t, 7, y, "the upgrade ran")
			assert.Equal(t, "3 3", versionsOf(t, db))
		})
	}
}
