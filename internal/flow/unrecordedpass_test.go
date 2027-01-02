package flow

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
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
        gather(spawn(items = ["21"], entry = "first", name = "one"), name = "one", failure = "return")
        next_pass()
        return None
    gather(spawn(items = ["22"], entry = "second", name = "two"), name = "two", failure = "return")
`

// moveAdvice reads the files that a refusal says to move away, and whether it says to move their side files too.
var moveAdvice = regexp.MustCompile(`(?i)\bmove (.+?) away( with (?:its|their) -wal and -shm files)?`)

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
				// The engine keeps all runs, so only the delete of the messages at the start removes an old answer.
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

// roundOfThreeRuns runs the run of the round item and then pass 1 and pass 2.
const roundOfThreeRuns = `def main(item):
    if round_pass().number < 2:
        next_pass()
`

func TestNewEngine_ALedgerThatLacksOnlyALaterPassIsRefused(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	engine, err := NewEngine(t.Context(), h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, engine.Launch())

	client := h.client(t, testVersion)
	_, err = engine.RunFile(testRound, testProject, writeFlow(t, roundOfThreeRuns), modeOff())
	require.NoError(t, err)
	pollRunState(t, client, passID(testRoundBase, 1, 2), runDone)
	require.NoError(t, engine.Shutdown(t.Context()))
	ledgerSQL(t, h, `DELETE FROM passes WHERE pass = 2`)

	_, err = NewEngine(t.Context(), h.opts, h.deps())
	require.ErrorIs(t, err, errUnrecordedPass)
	require.ErrorContains(t, err, "holds the run "+passID(testRoundBase, 1, 2), "the row of pass 1 is still there")
	assert.ErrorContains(t, err, "Move dbos.db and inbox.db away with their -wal and -shm files")
}

func TestRetain_ASweepThatFailsWithEveryRunKeptSaysWhatItCouldNotDelete(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.opts.KeepRuns = true
	engine := idleEngine(t, h)

	var logged bytes.Buffer

	engine.logger = slog.New(slog.NewTextHandler(&logged, nil))
	working := engine.inbox
	engine.inbox = brokenInbox(t)
	engine.retain()
	engine.inbox = working

	assert.Contains(t, logged.String(), "cannot delete the finished runs and the messages of runs that are gone")
}

func TestOpenWorkflows_AStoppedStartEndsTheCheckOfThePasses(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	require.Equal(t, []string{"w 21", "w 22 yes"}, runTwoItems(t, h, "yes"))

	engine := idleEngine(t, h)
	state, err := openStoreAt(h.opts.StateDir, filepath.EvalSymlinks)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, state.log.Close()) })

	stopped, stop := context.WithCancel(t.Context())
	stop()

	probe := &Engine{logger: engine.logger}
	err = probe.openWorkflows(stopped, h.opts, state, engine.ledger)
	require.ErrorContains(t, err, "list the passes of the rounds")
	require.ErrorIs(t, err, ErrStartStopped)
	assert.ErrorContains(t, err, context.Canceled.Error())
}

func TestRefuseUnrecordedPass_AFailedListOfTheRunsHidesThePasswordOfTheDatabase(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	engine, err := NewEngine(t.Context(), h.opts, h.deps())
	require.NoError(t, err)

	runs := engine.store()
	require.NoError(t, engine.Shutdown(t.Context()))

	// The password is a word of the error of a store that is shut down.
	database, err := config.ParseDatabase("postgres://beehest:closed@db.example/beehest")
	require.NoError(t, err)

	err = refuseUnrecordedPass(t.Context(), runs, nil, database)
	require.ErrorContains(t, err, "list the passes of the rounds")
	assert.NotContains(t, err.Error(), "closed")
}

func TestNewEngine_AnInboxLeftBesideANewLedgerGivesNoOldMessage(t *testing.T) {
	t.Parallel()

	for name, keepRuns := range map[string]bool{"with_retention": false, "with_every_run_kept": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := roundOfNoRepository(t)
			h.opts.KeepRuns = keepRuns
			require.Equal(t, []string{"w 21", "w 22 old"}, runTwoItems(t, h, "old"))

			kept := t.TempDir()
			for _, file := range []string{ledger.FileName, databaseFile} {
				for _, left := range []string{file, file + "-wal", file + "-shm"} {
					if err := os.Rename(filepath.Join(h.opts.StateDir, left), filepath.Join(kept, left)); !errors.Is(err, fs.ErrNotExist) {
						require.NoError(t, err)
					}
				}
			}

			assert.Equal(t, []string{"w 21", "w 22 new"}, runTwoItems(t, h, "new"), "the second item takes no answer of the old round")
		})
	}
}
