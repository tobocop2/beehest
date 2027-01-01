package config_test

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
)

// postgresServer is the Postgres server that the gate names in BEEHEST_TEST_POSTGRES. The test is skipped when no server is set.
func postgresServer(t *testing.T) config.Database {
	t.Helper()

	address := config.ProcessEnv()["BEEHEST_TEST_POSTGRES"]
	if address == "" {
		t.Skip("BEEHEST_TEST_POSTGRES is not set, so the Postgres run of " + t.Name() + " is skipped")
	}

	database, err := config.ParseDatabase(address)
	require.NoError(t, err)

	return database
}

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

// requireClosedErrorAtOnce calls Pool until Close has set its flag, and fails when one call takes over half a second. Before the flag is set a call gives the pool.
func requireClosedErrorAtOnce(t *testing.T, database config.Database) {
	t.Helper()

	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		answer := make(chan error, 1)

		go func() {
			_, err := database.Pool(context.WithoutCancel(t.Context()))
			answer <- err
		}()

		select {
		case err := <-answer:
			if err != nil {
				require.ErrorContains(t, err, "closed")

				return
			}
		case <-time.After(500 * time.Millisecond):
			require.FailNow(t, "a call for the pool waits on the lock that Close holds while the query runs")
		}
	}

	require.FailNow(t, "Close never set the closed flag")
}

func TestDatabase_ACallForThePoolDuringACloseThatWaitsForAQueryGetsTheClosedErrorAtOnce(t *testing.T) {
	t.Parallel()

	database := postgresServer(t)

	pool, err := database.Pool(t.Context())
	require.NoError(t, err)

	tx, err := pool.Begin(t.Context())
	require.NoError(t, err)

	t.Cleanup(func() {
		if rollbackErr := tx.Rollback(context.WithoutCancel(t.Context())); !errors.Is(rollbackErr, pgx.ErrTxClosed) {
			assert.NoError(t, rollbackErr)
		}
	})

	closed := make(chan struct{})

	go func() {
		database.Close()
		close(closed)
	}()

	requireClosedErrorAtOnce(t, database)

	require.Never(t, func() bool {
		select {
		case <-closed:
			return true
		default:
			return false
		}
	}, 500*time.Millisecond, 10*time.Millisecond, "Close returned while a transaction still held a connection")

	require.NoError(t, tx.Rollback(t.Context()))

	select {
	case <-closed:
	case <-time.After(30 * time.Second):
		require.FailNow(t, "Close did not return after the transaction ended")
	}
}

func TestDatabase_ManyCallsForThePoolAndManyClosesAtOnceGiveAPoolOrTheClosedErrorAndNoRace(t *testing.T) {
	t.Parallel()

	const callers, rounds = 64, 20

	for round := range rounds {
		database := postgresAt(t, "racing", "")
		start := make(chan struct{})

		var wg sync.WaitGroup

		var bad atomic.Int32

		for caller := range callers {
			wg.Go(func() {
				<-start

				if caller%4 == 0 {
					database.Close()

					return
				}

				pool, err := database.Pool(context.WithoutCancel(t.Context()))
				if (err == nil) == (pool == nil) || (err != nil && !strings.Contains(err.Error(), "closed")) {
					bad.Add(1)
				}
			})
		}

		close(start)
		wg.Wait()

		assert.Zero(t, bad.Load(), "round %d: a call for the pool gave neither a pool nor the closed error", round)

		pool, err := database.Pool(t.Context())
		require.ErrorContains(t, err, "closed", "round %d: a call for the pool after every Close returned", round)
		assert.Nil(t, pool)
	}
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

// poolSettings holds each setting that only the parser of the pool knows.
const poolSettings = "pool_max_conns=3&pool_min_conns=1&pool_min_idle_conns=1&pool_max_conn_lifetime=1h&pool_max_conn_idle_time=1m&pool_health_check_period=1m&pool_max_conn_lifetime_jitter=1s"

func TestDatabase_AConnectionSendsNoSettingOfThePoolToTheServer(t *testing.T) {
	t.Parallel()

	setup, err := postgresAt(t, "direct", poolSettings+"&application_name=mine").Connection()
	require.NoError(t, err)

	assert.Equal(t, map[string]string{"application_name": "mine"}, setup.RuntimeParams)
	assert.Equal(t, "direct", setup.Database)
}

func TestDatabase_AConnectionOfAnAddressThatThePoolRefusesIsRefusedWithoutThePassword(t *testing.T) {
	t.Parallel()

	database := postgresAt(t, "direct", "pool_max_conns=many")

	setup, err := database.Connection()

	require.ErrorContains(t, err, "pool_max_conns")
	assert.Nil(t, setup)
	assert.NotContains(t, database.Redact(err.Error()), "hunter2")
}
