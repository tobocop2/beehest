package store_test

import (
	"path/filepath"
	"strconv"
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
		{name: "default_field_refuses_a_lower_header", from: 0, header: "1", want: "cannot open test.db: the file has schema version 1, and this build knows version 3. Use a build that knows version 1, or move test.db away"},
		{name: "refuses_a_header_below_the_field", from: 2, header: "1", want: "cannot open test.db: the file has schema version 1, and this build upgrades from version 2. Use a build that knows version 1 to read it, or move test.db away"},
		{name: "refuses_a_header_at_the_build_version_as_a_file_of_another_store", from: 1, header: "3", want: "cannot open test.db: the file has no schema version for the store test, and its SQLite header holds version 3. It is a file of another store, or a damaged file. Move test.db away, and beehest makes a new file"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			rawExec(t, filepath.Join(dir, testFile), `CREATE TABLE t (x INTEGER); INSERT INTO t (x) VALUES (5); PRAGMA user_version = `+tc.header)

			spec := testSpec()
			spec.Version = 3
			spec.UpgradeFrom = tc.from
			spec.Upgrade = `ALTER TABLE t ADD COLUMN y INTEGER NOT NULL DEFAULT 7;`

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

func TestOpenSQLite_RefusesAVersionRowBelowTheBuildWithTheTextOfEveryOtherRefusal(t *testing.T) {
	t.Parallel()

	for _, from := range []int{0, 1} {
		dir := t.TempDir()
		rawExec(t, filepath.Join(dir, testFile), `CREATE TABLE t (x INTEGER); CREATE TABLE beehest_schema (store TEXT NOT NULL PRIMARY KEY, version BIGINT NOT NULL);
			INSERT INTO beehest_schema (store, version) VALUES ('test', 1)`)

		spec := testSpec()
		spec.Version = 3
		spec.UpgradeFrom = from

		_, err := store.OpenSQLite(t.Context(), dir, spec)
		require.EqualError(t, err, "cannot open test.db: the file has schema version 1, and this build knows version 3. Use a build that knows version 1, or move test.db away",
			"a file with a version row is never upgraded, so the field does not change its text")
	}
}

func TestOpenSQLite_RefusesAnUpgradeFieldOutsideOneUpToTheVersionBefore(t *testing.T) {
	t.Parallel()

	for _, from := range []int{-1, 3, 4} {
		dir := t.TempDir()
		spec := testSpec()
		spec.Version = 3
		spec.UpgradeFrom = from

		_, err := store.OpenSQLite(t.Context(), dir, spec)
		require.ErrorContains(t, err, "the first upgrade version must be 1 or more and below version 3, and it is "+strconv.Itoa(from))
		require.NoFileExists(t, filepath.Join(dir, testFile), "the open stops before it makes a file")
	}
}
