package flow

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/ledger"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// twoItemFlow runs a round of two items: the round item run starts item 21 and pass 1 starts item 22, which asks the owner.
const twoItemFlow = `def first(item):
    command(name = "w", run = ["w", "21"])

def second(item):
    answer = wait(name = "ask", question = "go?").answer
    command(name = "w", run = ["w", "22", answer])

def main(item):
    p = round_pass()
    if p.number == 0:
        gather(spawn(items = ["21"], entry = "first", name = "one"), name = "one")
        next_pass()
        return None
    gather(spawn(items = ["22"], entry = "second", name = "two"), name = "two")
`

// moveAdvice reads the files that a refusal says to move away, and whether it says to move their side files too.
var moveAdvice = regexp.MustCompile(`(?i)\bmove (.+?) away( with their -wal and -shm files)?`)

// runTwoItems runs a round of two items to its end, with answer as the answer of the owner to item 22, and returns what the items of this round ran.
func runTwoItems(t *testing.T, h *harness, answer string) []string {
	t.Helper()

	before := len(h.commands.ran())
	engine, err := NewEngine(t.Context(), h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, engine.Launch())

	defer func() { require.NoError(t, engine.Shutdown(t.Context())) }()

	client := h.client(t, testVersion)
	_, err = engine.RunFile(testRound, testProject, writeFlow(t, twoItemFlow), modeOff())
	require.NoError(t, err)

	// A round that stops early never asks, so the end of pass 1 also ends this wait.
	pass := passID(testRoundBase, 1, 1)
	waitOn(t, condition(func() bool {
		return stateOfRun(t, client, pass) == runDone || client.Reply("22", Reply{Text: answer}) == nil
	}))
	pollRunState(t, client, pass, runDone)

	return h.commands.ran()[before:]
}

// doAsRefused does what the refusal says, word for word: it moves the named files of the state folder away, or gives the harness a new database.
func doAsRefused(t *testing.T, h *harness, refusal error) {
	t.Helper()

	if h.opts.Database.Postgres() {
		require.ErrorContains(t, refusal, "et BEEHEST_DATABASE_URL to the address of a new, empty database")
		h.opts.Database = storetest.NewPostgres(t)

		return
	}

	advice := moveAdvice.FindStringSubmatch(refusal.Error())
	require.NotNil(t, advice, "the refusal names the files to move away: %v", refusal)

	kept := t.TempDir()

	for _, name := range strings.Split(strings.ReplaceAll(advice[1], " and ", ", "), ", ") {
		require.NoError(t, os.Rename(filepath.Join(h.opts.StateDir, name), filepath.Join(kept, name)))

		if advice[2] == "" {
			continue
		}

		// The client of the first round still holds its files, so they are there as after a process that was killed.
		for _, side := range []string{name + "-wal", name + "-shm"} {
			if err := os.Rename(filepath.Join(h.opts.StateDir, side), filepath.Join(kept, side)); !errors.Is(err, fs.ErrNotExist) {
				require.NoError(t, err)
			}
		}
	}
}

func TestNewEngine_AnUpdateThatFollowsItsRefusalRunsARoundOfTwoItemsToItsEnd(t *testing.T) {
	t.Parallel()

	breaks := map[string]func(*testing.T, *harness){
		"a_ledger_of_an_earlier_version": func(t *testing.T, h *harness) {
			t.Helper()
			ledgerSQL(t, h, `UPDATE beehest_schema SET version = 3 WHERE store = 'ledger'`)
		},
		"only_the_ledger_is_gone": func(t *testing.T, h *harness) {
			t.Helper()

			if h.opts.Database.Postgres() {
				ledgerSQL(t, h, `DROP SCHEMA beehest CASCADE`)

				return
			}

			require.NoError(t, os.Remove(filepath.Join(h.opts.StateDir, ledger.FileName)))
		},
	}

	for database, newOn := range map[string]func(*testing.T) *harness{"sqlite": newHarness, "postgres": postgresHarness} {
		for name, broken := range breaks {
			t.Run(database+"_"+name, func(t *testing.T) {
				t.Parallel()

				h := newOn(t)
				h.repository = func(string) bool { return false }
				// With the retention off, no start deletes the messages of runs that are gone, so a new run would read an old answer.
				h.opts.KeepRuns = true
				require.Equal(t, []string{"w 21", "w 22 old"}, runTwoItems(t, h, "old"))
				broken(t, h)

				_, err := NewEngine(t.Context(), h.opts, h.deps())
				require.Error(t, err)
				doAsRefused(t, h, err)

				assert.Equal(t, []string{"w 21", "w 22 new"}, runTwoItems(t, h, "new"), "both items run, and the second takes no answer of the old round")
			})
		}
	}
}

// ledgerSQL runs one statement on the ledger of the harness while no engine holds it.
func ledgerSQL(t *testing.T, h *harness, statement string) {
	t.Helper()

	held, err := ledger.Open(t.Context(), h.opts.Database, h.opts.StateDir)
	require.NoError(t, err)

	_, err = held.DB().ExecContext(t.Context(), statement)
	require.NoError(t, err)
	require.NoError(t, held.Close())
}

func TestRefuseUnrecordedPass_ARefusalThatReadsNoStoreKeepsItsCause(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	require.Equal(t, []string{"w 21", "w 22 yes"}, runTwoItems(t, h, "yes"))

	engine, err := NewEngine(t.Context(), h.opts, h.deps())
	require.NoError(t, err)

	held, err := ledger.Open(t.Context(), config.Database{}, h.opts.StateDir)
	require.NoError(t, err)
	require.NoError(t, refuseUnrecordedPass(t.Context(), engine.store(), held, config.Database{}), "the ledger of the store has a row for each of its passes")
	require.NoError(t, recordedPass(t.Context(), held, passID(testRoundBase, 1, 1)+"-1"), "a run that is no pass needs no row")
	require.NoError(t, held.Close())

	err = refuseUnrecordedPass(t.Context(), engine.store(), held, config.Database{})
	require.ErrorContains(t, err, "database is closed")
	require.NoError(t, engine.Shutdown(t.Context()))

	err = refuseUnrecordedPass(t.Context(), engine.store(), held, config.Database{})
	require.ErrorContains(t, err, "list the passes of the rounds")
}

func TestNewEngine_ARefusedOpenClosesTheWorkflowStore(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	require.Equal(t, []string{"w 21", "w 22 yes"}, runTwoItems(t, h, "yes"))

	// The client of the round holds the files of the state folder, so the refused open reads a copy of the workflow store in a new folder.
	copied := filepath.Join(filepath.Dir(h.opts.StateDir), "copied")
	require.NoError(t, os.MkdirAll(copied, 0o700))

	target, err := os.OpenRoot(copied)
	require.NoError(t, err)

	for _, name := range []string{databaseFile, databaseFile + "-wal"} {
		data, err := fs.ReadFile(os.DirFS(h.opts.StateDir), name)
		require.NoError(t, err)
		require.NoError(t, target.WriteFile(name, data, 0o600))
	}

	require.NoError(t, target.Close())
	h.opts.StateDir = copied

	_, err = NewEngine(t.Context(), h.opts, h.deps())
	require.ErrorIs(t, err, errUnrecordedPass)
	assert.NoFileExists(t, filepath.Join(copied, databaseFile+"-wal"), "SQLite removes the file when the last connection closes")
}
