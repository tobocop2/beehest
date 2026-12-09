package main

import (
	"context"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/ledger"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store/local"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

func TestOpenClient_TheClientOfAPostgresAddressFindsTheRoundThatTheLedgerInPostgresHolds(t *testing.T) {
	t.Parallel()

	state := t.TempDir() + "/state"
	require.NoError(t, os.Mkdir(state, 0o700))

	database := storetest.NewPostgres(t)
	held, err := ledger.Open(t.Context(), database, state)
	require.NoError(t, err)

	number, err := held.BeginRound(t.Context(), "main", "v1", "steps")
	require.NoError(t, err)
	require.NoError(t, held.Close())

	opts := flow.Options{StateDir: state, Version: "v1", MaxConcurrent: 1, MaxReviewConcurrent: 1, Env: map[string]string{}, Database: database}

	client, err := openClient(t.Context(), config.Config{}, opts)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.Close()) })

	open, err := client.OpenRound(t.Context(), "main")
	require.NoError(t, err)
	assert.Equal(t, number, open, "the client reads the ledger of the database of the options")

	_, err = os.Stat(filepath.Join(state, "ledger.db"))
	require.ErrorIs(t, err, os.ErrNotExist)
}

// runOnPostgres runs the engine that build makes over an item that only Postgres holds. The agent of the run fails, and want is the text of that failure.
// A run that reaches the agent step has found the item and taken the claim. The pick reads the usage through claude in the first engine, which gives the text of the fake,
// and the second engine reads no usage, so its agent step ends with the exit code only.
func runOnPostgres(t *testing.T, want string, build func(context.Context, config.Config, flow.Options) (*flow.Engine, error)) {
	t.Helper()

	cfg, opts := usageFixture(t)
	cfg.Projects = map[string]config.Project{"p": {Project: model.Project{Name: "p", Claims: local.Claims, Tracker: local.Tracker}}}
	opts.StateDir = t.TempDir() + "/state"
	opts.Version = "v1"
	opts.MaxConcurrent = 1
	opts.MaxReviewConcurrent = 1
	opts.Database = storetest.NewPostgres(t)

	require.NoError(t, os.Mkdir(opts.StateDir, 0o700))

	items, err := local.Open(t.Context(), opts.Database, opts.StateDir, "p", time.Now)
	require.NoError(t, err)
	require.NoError(t, items.Add(t.Context(), "12", "an item", "its body"))
	require.NoError(t, items.Close())

	engine, err := build(t.Context(), cfg, opts)
	require.NoError(t, err)

	require.NoError(t, engine.Launch())
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })

	dir := t.TempDir()
	require.NoError(t, os.Mkdir(dir+"/prompts", 0o700))
	require.NoError(t, os.WriteFile(dir+"/prompts/a.md", []byte("Write to {{ .output_file }}\n"), 0o600))
	file := dir + "/workflow.star"
	require.NoError(t, os.WriteFile(file, []byte("def main(item):\n    agent(model = \"m\", prompt = \"prompts/a.md\", name = \"a\")\n"), 0o600))

	_, err = engine.RunFile("12", "p", file, flow.RunSandbox(model.SandboxOff))
	require.ErrorContains(t, err, want)

	for _, name := range []string{"local.db", "ledger.db"} {
		_, statErr := os.Stat(filepath.Join(opts.StateDir, name))
		require.ErrorIs(t, statErr, os.ErrNotExist, name+" is in Postgres")
	}

	pool, err := opts.Database.Pool(t.Context())
	require.NoError(t, err)

	var claims int

	require.NoError(t, pool.QueryRow(t.Context(), `SELECT count(*) FROM claims WHERE project = 'p' AND item = '12'`).Scan(&claims))
	assert.Equal(t, 1, claims, "the run took its claim in Postgres")
}

func TestNewEngine_ARunOnAPostgresAddressReadsTheItemAndTakesTheClaimInPostgres(t *testing.T) {
	t.Parallel()

	runOnPostgres(t, "claude exited 7: fake-claude-ran", newEngine)
}

func TestNewEngineReading_ARunOnAPostgresAddressReadsTheItemAndTakesTheClaimInPostgres(t *testing.T) {
	t.Parallel()

	idle := func(context.Context, model.Runner) model.Reading { return model.Known(model.Usage{}) }

	runOnPostgres(t, "the agent step of item 12 ended as exited (exit 7)", func(ctx context.Context, cfg config.Config, opts flow.Options) (*flow.Engine, error) {
		return newEngineReading(ctx, cfg, opts, idle)
	})
}

func TestNewAdapters_TheTrackerAndTheClaimsOfOneTableShareOnePoolAndHoldOneConnection(t *testing.T) {
	t.Parallel()

	database := storetest.NewPostgres(t)
	env := map[string]string{"BEEHEST_DATABASE_URL": database.URL()}
	table := newAdapters(nil, stateAt(t.TempDir()), env)

	tracker, err := table.tracker(t.Context(), localProjectNamed("p"))
	require.NoError(t, err)

	closer, ok := tracker.(io.Closer)
	require.True(t, ok)

	defer func() { require.NoError(t, closer.Close()) }()

	rows, err := table.leases(t.Context(), localProjectNamed("p"))
	require.NoError(t, err)

	defer func() { require.NoError(t, rows.Close()) }()

	_, err = rows.HeldRows(t.Context())
	require.NoError(t, err)

	conn, err := pgx.ParseConfig(database.URL())
	require.NoError(t, err)

	meter := stdlib.OpenDB(*conn)
	defer func() { require.NoError(t, meter.Close()) }()

	var held int

	require.NoError(t, meter.QueryRowContext(t.Context(),
		`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND backend_type = 'client backend' AND pid <> pg_backend_pid()`).Scan(&held))
	assert.Equal(t, 1, held, "one parse of the address gives one pool, so two opens leave one connection")
}

// The environment names a database that does not exist, so a table built from it opens a pool of its own on that address and the read fails.
func TestOwnProgramFor_TheOwnerCommandReadsTheItemsOfTheDatabaseOfItsOptionsAndOpensNoPoolOnTheEnvironment(t *testing.T) {
	t.Parallel()

	state := t.TempDir() + "/state"
	require.NoError(t, os.Mkdir(state, 0o700))

	database := storetest.NewPostgres(t)
	items, err := local.Open(t.Context(), database, state, "p", time.Now)
	require.NoError(t, err)
	require.NoError(t, items.Add(t.Context(), "12", "an item", "its body"))
	require.NoError(t, items.Close())

	address, err := url.Parse(database.URL())
	require.NoError(t, err)

	address.Path = "/beehest_no_such_database"

	project := localProjectNamed("p")
	project.Forge = "github"
	project.Repo = "o/n"
	project.BaseBranch = "main"

	cfg := config.Config{Projects: map[string]config.Project{"p": {Project: project}}}
	opts := flow.Options{
		StateDir: state, Version: "v1", MaxConcurrent: 1, MaxReviewConcurrent: 1, Database: database,
		Env: map[string]string{"BEEHEST_DATABASE_URL": address.String()},
	}

	deps, err := ownProgramFor(t.Context(), cfg, opts, "p")
	require.NoError(t, err)

	listed, err := deps.OpenItems(t.Context())
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, "12", listed[0].ID)

	_, err = os.Stat(filepath.Join(state, "local.db"))
	require.ErrorIs(t, err, os.ErrNotExist, "the items of the owner command are in Postgres")
}
