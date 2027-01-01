package flow

import (
	"context"
	"net/url"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
)

// rightsAdvice is the sentence of a failed open that Postgres refused for a missing right.
const rightsAdvice = "Open the store once with a role that owns its tables and can create in the database"

// roleOf makes a Postgres role with no right of its own on the database of the harness, and returns its name and the database as that role.
func roleOf(t *testing.T, h *harness, admin *pgx.Conn) (string, config.Database) {
	t.Helper()

	var role string

	require.NoError(t, admin.QueryRow(t.Context(), `SELECT current_database() || '_rows'`).Scan(&role))
	execAll(t, admin, `CREATE ROLE `+role+` LOGIN PASSWORD 'hunter2'`)
	t.Cleanup(func() {
		_, err := admin.Exec(context.WithoutCancel(t.Context()), `DROP OWNED BY `+role)
		assert.NoError(t, err)
		_, err = admin.Exec(context.WithoutCancel(t.Context()), `DROP ROLE `+role)
		assert.NoError(t, err)
	})

	address, err := url.Parse(h.opts.Database.URL())
	require.NoError(t, err)

	address.User = url.UserPassword(role, "hunter2")
	database, err := config.ParseDatabase(address.String())
	require.NoError(t, err)
	t.Cleanup(database.Close)

	return role, database
}

func TestOpenClient_APostgresRoleThatCannotMakeTheWorkflowTablesIsToldWhoCan(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)
	_, asRole := roleOf(t, h, session(t, h.opts.Database))
	opts := h.opts
	opts.Database = asRole

	_, err := OpenClient(t.Context(), opts, ReleaseDeps{})

	require.ErrorContains(t, err, "permission denied")
	require.ErrorContains(t, err, rightsAdvice)
	assert.NotContains(t, err.Error(), "hunter2")

	// An open by the role that made the database follows the advice. The role of the rows then needs its rights on the tables only.
	runOnce(t, h, testItem)
}

// TestNewEngine_ARoleWithTheDocumentedRightsRunsAnItemAndAnUpgradeNeedsTheOwnerOnce grants the rights that docs/design/configuration.md names for a role that only works on the rows.
func TestNewEngine_ARoleWithTheDocumentedRightsRunsAnItemAndAnUpgradeNeedsTheOwnerOnce(t *testing.T) {
	t.Parallel()

	h := postgresHarness(t)
	owner := h.opts.Database
	runOnce(t, h, testItem)

	admin := session(t, owner)
	role, asRole := roleOf(t, h, admin)
	execAll(t, admin,
		`GRANT USAGE ON SCHEMA beehest, dbos TO `+role,
		`GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA beehest, dbos TO `+role,
		`GRANT USAGE ON ALL SEQUENCES IN SCHEMA beehest, dbos TO `+role)

	h.opts.Database = asRole
	runOnce(t, h, "13")

	// An upgrade that adds an index to a table leaves the store as this statement does.
	execAll(t, admin, `DROP INDEX beehest.spend_by_run`)

	_, err := NewEngine(t.Context(), h.opts, h.deps())
	require.ErrorContains(t, err, rightsAdvice)

	h.opts.Database = owner
	runOnce(t, h, "14")

	h.opts.Database = asRole
	runOnce(t, h, "15")
}
