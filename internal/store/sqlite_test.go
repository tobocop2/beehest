package store_test

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/store"
)

func TestSQLiteDSN_RunsTheBusyTimeoutBeforeThePragmasOfTheCaller(t *testing.T) {
	t.Parallel()

	address, err := url.Parse(store.SQLiteDSN("/a/b.db", 5, url.Values{"_pragma": {"journal_mode(WAL)"}}))

	require.NoError(t, err)
	assert.Equal(t, []string{"busy_timeout(5)", "journal_mode(WAL)"}, address.Query()["_pragma"])
}

func TestSQLiteDSN_AddsTheBusyTimeoutToTheCallersSettings(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "file:///a/b.db?_pragma=busy_timeout%285%29", store.SQLiteDSN("/a/b.db", 5, nil))
	assert.Equal(t, "file:///a/b.db?_pragma=busy_timeout%285%29&mode=ro", store.SQLiteDSN("/a/b.db", 5, url.Values{"mode": {"ro"}}))
}

func TestSQLiteDSN_AnAbsolutePathOfAnyDepthKeepsTheHostPartEmpty(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "file:///a.db?_pragma=busy_timeout%285%29", store.SQLiteDSN("/a.db", 5, nil))
	assert.Equal(t, "file:///var/lib/beehest/state/engine/b.db?_pragma=busy_timeout%285%29", store.SQLiteDSN("/var/lib/beehest/state/engine/b.db", 5, nil))
	assert.Equal(t, "file:///srv/my%20state/a%3Fb%23c.db?_pragma=busy_timeout%285%29", store.SQLiteDSN("/srv/my state/a?b#c.db", 5, nil))
}

func TestSQLiteDSN_AnEmptyPathGivesAnAddressWithNoPath(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "file:?_pragma=busy_timeout%285%29", store.SQLiteDSN("", 5, nil))
}

func TestSQLiteDSN_ARelativePathIsNotReadAsAHostName(t *testing.T) {
	t.Parallel()

	for path, want := range map[string]string{
		"ledger/a.db":    "file:ledger/a.db?_pragma=busy_timeout%285%29",
		"a.db":           "file:a.db?_pragma=busy_timeout%285%29",
		"../up dir/a.db": "file:../up%20dir/a.db?_pragma=busy_timeout%285%29",
		"a?b#c%d.db":     "file:a%3Fb%23c%25d.db?_pragma=busy_timeout%285%29",
	} {
		assert.Equal(t, want, store.SQLiteDSN(path, 5, nil), path)
	}
}

func TestInList_GivesOneNumberedPlaceholderForEachValueFromTheFirstNumberAndTheValuesInOrder(t *testing.T) {
	t.Parallel()

	for _, values := range [][]string{{"a"}, {"a", "b", "c"}} {
		list, args := store.InList(3, values)

		assert.Equal(t, map[int]string{1: "($3)", 3: "($3, $4, $5)"}[len(values)], list)
		assert.Len(t, args, len(values))

		for i, value := range values {
			assert.Equal(t, value, args[i])
		}
	}
}
