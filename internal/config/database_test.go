package config_test

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
)

func TestDatabaseOf_AnUnsetOrEmptyVariableGivesSQLite(t *testing.T) {
	t.Parallel()

	for name, env := range map[string]map[string]string{
		"nil_environment": nil,
		"variable_unset":  {"OTHER": "x"},
		"variable_empty":  {"BEEHEST_DATABASE_URL": ""},
	} {
		got, err := config.DatabaseOf(env)

		require.NoError(t, err, name)
		assert.False(t, got.Postgres(), name)
		assert.Empty(t, got.Host(), name)
		assert.Empty(t, got.URL(), name)
		assert.Equal(t, "text", got.Redact("text"), name)
		assert.False(t, got.Named("other").Postgres(), name)
	}
}

func TestDatabaseOf_APostgresAddressOfEitherSchemeGivesPostgresAndTheHost(t *testing.T) {
	t.Parallel()

	for _, scheme := range []string{"postgres", "postgresql"} {
		address := addressOf(scheme, url.UserPassword("user", "hunter2"), "db.example.com:5432", "/beehest", "sslmode=require")

		got, err := config.DatabaseOf(map[string]string{"BEEHEST_DATABASE_URL": address})

		require.NoError(t, err, scheme)
		assert.True(t, got.Postgres(), scheme)
		assert.Equal(t, "db.example.com", got.Host(), scheme)
		assert.Equal(t, address, got.URL(), scheme)
	}
}

func TestDatabaseOf_AnAddressThatIsNotPostgresIsRefusedAndNamesTheSchemeAndNotThePassword(t *testing.T) {
	t.Parallel()

	address := addressOf("mysql", url.UserPassword("user", "hunter2"), "db.example.com", "/beehest", "")
	_, err := config.DatabaseOf(map[string]string{"BEEHEST_DATABASE_URL": address})

	require.ErrorIs(t, err, config.ErrRefused)
	require.ErrorContains(t, err, "BEEHEST_DATABASE_URL")
	require.ErrorContains(t, err, `"mysql"`)
	assert.NotContains(t, err.Error(), "hunter2")
}

func TestDatabaseOf_AnAddressThatDoesNotParseIsRefusedAndNeverHoldsTheAddress(t *testing.T) {
	t.Parallel()

	address := addressOf("postgres", url.UserPassword("user", "hunter2"), "db.example.com:port", "/beehest", "")
	_, err := config.DatabaseOf(map[string]string{"BEEHEST_DATABASE_URL": address})

	require.ErrorIs(t, err, config.ErrRefused)
	require.ErrorContains(t, err, "BEEHEST_DATABASE_URL")
	assert.NotContains(t, err.Error(), "hunter2")
	assert.NotContains(t, err.Error(), "db.example.com")
}

func TestDatabase_RedactReplacesThePasswordInATextAndLeavesAnAddressWithNoPasswordAlone(t *testing.T) {
	t.Parallel()

	secret, err := config.ParseDatabase(addressOf("postgres", url.UserPassword("user", "hunter2"), "db.example.com", "/beehest", ""))
	require.NoError(t, err)

	assert.Equal(t, "dial user:*** failed", secret.Redact("dial user:hunter2 failed"))

	for name, user := range map[string]*url.Userinfo{
		"no_user":      nil,
		"name_only":    url.User("user"),
		"empty_secret": url.UserPassword("user", ""),
	} {
		open, err := config.ParseDatabase(addressOf("postgres", user, "db.example.com", "/beehest", ""))
		require.NoError(t, err, name)
		assert.Equal(t, "dial user:hunter2 failed", open.Redact("dial user:hunter2 failed"), name)
	}
}

func TestDatabase_NamedKeepsTheServerAndTheRoleAndChangesTheDatabaseOnly(t *testing.T) {
	t.Parallel()

	user := url.UserPassword("user", "hunter2")
	first := addressOf("postgres", user, "db.example.com:5432", "/first", "sslmode=require")

	got, err := config.ParseDatabase(first)
	require.NoError(t, err)

	renamed := got.Named("second")

	assert.Equal(t, addressOf("postgres", user, "db.example.com:5432", "/second", "sslmode=require"), renamed.URL())
	assert.Equal(t, first, got.URL(), "the first value is unchanged")
}

// addressOf builds a database address from its parts, so that no test text holds a password in a URL.
func addressOf(scheme string, user *url.Userinfo, host, path, query string) string {
	return (&url.URL{Scheme: scheme, User: user, Host: host, Path: path, RawQuery: query}).String()
}

func TestDatabase_AnAddressWithOneMoreSettingKeepsTheOthersAndTheLastValueWins(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{"no query": "", "a query": "application_name=mine", "the setting already": "transaction_timeout=5s", "an ampersand at the end": "application_name=mine&"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			database := postgresAt(t, "one", query)

			longer, err := config.ParseDatabase(database.URLWith("transaction_timeout=0"))
			require.NoError(t, err)

			setup, err := longer.Connection()
			require.NoError(t, err)

			before, err := database.Connection()
			require.NoError(t, err)

			before.RuntimeParams["transaction_timeout"] = "0"

			assert.Equal(t, before.RuntimeParams, setup.RuntimeParams)
			assert.Equal(t, before.Password, setup.Password)
		})
	}

	assert.Empty(t, config.Database{}.URLWith("transaction_timeout=0"))
}
