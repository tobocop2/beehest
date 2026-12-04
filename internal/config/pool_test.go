package config_test

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
)

func postgresAt(t *testing.T, name, query string) config.Database {
	t.Helper()

	address := url.URL{Scheme: "postgres", User: url.UserPassword("user", "hunter2"), Host: "127.0.0.1:1", Path: "/" + name, RawQuery: query}
	database, err := config.ParseDatabase(address.String())
	require.NoError(t, err)

	return database
}

func TestDatabase_APoolOfTheZeroDatabaseIsRefusedAndClosingItDoesNothing(t *testing.T) {
	t.Parallel()

	pool, err := config.Database{}.Pool(t.Context())

	require.ErrorContains(t, err, "not a Postgres database")
	assert.Nil(t, pool)

	assert.NotPanics(t, config.Database{}.Close)
}

func TestDatabase_EveryCopyGivesOnePoolBoundedByPoolSizeWithTheSchemaFirstAndANamedDatabaseGivesAnother(t *testing.T) {
	t.Parallel()

	database := postgresAt(t, "shared", "")
	pool, err := database.Pool(t.Context())
	require.NoError(t, err)

	again, err := database.Pool(t.Context())
	require.NoError(t, err)

	other, err := database.Named("other").Pool(t.Context())
	require.NoError(t, err)

	t.Cleanup(other.Close)

	assert.Same(t, pool, again, "a copy of the Database shares the pool")
	assert.NotSame(t, pool, other, "a database of another name has its own pool")
	assert.Equal(t, int32(config.PoolSize), pool.Config().MaxConns)
	assert.Equal(t, config.PostgresSchema, pool.Config().ConnConfig.RuntimeParams["search_path"])

	database.Close()

	_, err = pool.Acquire(t.Context())
	assert.ErrorContains(t, err, "closed pool", "a closed pool hands out no connection")
}

func TestDatabase_AClosedDatabaseThatNeverOpenedAPoolIsLeftAloneAndOpensNoPoolLater(t *testing.T) {
	t.Parallel()

	database := postgresAt(t, "never", "")

	assert.NotPanics(t, database.Close)

	pool, err := database.Pool(t.Context())

	require.ErrorContains(t, err, "closed")
	assert.Nil(t, pool)
}

func TestDatabase_TwoParsesOwnTwoPoolsAndClosingOneLeavesTheOtherOpen(t *testing.T) {
	t.Parallel()

	first, second := postgresAt(t, "twice", ""), postgresAt(t, "twice", "")

	one, err := first.Pool(t.Context())
	require.NoError(t, err)

	two, err := second.Pool(t.Context())
	require.NoError(t, err)

	t.Cleanup(second.Close)
	assert.NotSame(t, one, two, "a parse owns its pool, and no registry joins two parses")

	first.Close()

	_, err = one.Acquire(t.Context())
	require.ErrorContains(t, err, "closed pool", "the pool of the closed Database refuses a connection because it is closed, not because the server is down")

	again, err := second.Pool(t.Context())
	require.NoError(t, err)
	assert.Same(t, two, again)
}

func TestDatabase_AnAddressTheDriverRefusesGivesNoPoolAndTheErrorIsCleanedByRedact(t *testing.T) {
	t.Parallel()

	database := postgresAt(t, "bogus", "sslmode=bogus")

	pool, err := database.Pool(t.Context())

	require.Error(t, err)
	assert.Nil(t, pool)
	assert.NotContains(t, database.Redact(err.Error()), "hunter2")
}

func TestDatabase_APoolThatWasOpenedThenClosedIsRefusedByEveryCopy(t *testing.T) {
	t.Parallel()

	database := postgresAt(t, "opened", "")
	copyOf := database

	_, err := database.Pool(t.Context())
	require.NoError(t, err)

	database.Close()
	assert.NotPanics(t, database.Close, "a second Close does nothing")

	for name, held := range map[string]config.Database{"the closed one": database, "a copy": copyOf} {
		pool, poolErr := held.Pool(t.Context())

		require.ErrorContains(t, poolErr, "closed", name)
		assert.Nil(t, pool, name)
	}
}
