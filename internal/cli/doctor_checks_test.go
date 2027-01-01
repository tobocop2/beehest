package cli_test

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
)

// runRefusal returns what `beehest run` prints on the error stream on the machine, for a start that ends before the engine.
func runRefusal(t *testing.T, m machine, env map[string]string) string {
	t.Helper()

	rig := newRig(t)
	rig.dir, rig.env = m.config, env

	code, _, stderr := rig.execute(t.Context(), "run", "12", "p")
	require.Equal(t, 1, code, stderr)
	require.Zero(t, rig.engines, "the start ends before the engine")

	return stderr
}

// A state folder inside a source that other users can read has two faults. A run stops at the first one it checks, and doctor names that one first.
func TestDoctor_NamesFirstTheFaultThatARunNamesForAStateFolderWithTwoFaults(t *testing.T) {
	t.Parallel()

	m := newMachine(t)
	source := t.TempDir()
	state := filepath.Join(source, "state")
	require.NoError(t, os.Mkdir(state, 0o700))
	require.NoError(t, exectest.ChmodFolder(state, 0o755))
	writeConfig(t, m.config, "projects/p.star", localSourceProject(source))
	env := m.env()
	env["BEEHEST_STATE_DIR"] = state

	code, out := runDoctor(t, m, cli.Doctor{}, env)
	refusal := runRefusal(t, m, env)

	require.Equal(t, 1, code)
	assert.Contains(t, refusal, "inside the source folder")
	require.Contains(t, out, "ok   config readable\nFAIL state folder outside the sources\n     fix: ")
	assert.Contains(t, out, "FAIL state folder\n     fix: ", "the second fault is reported too")

	_, first, _ := bytes.Cut([]byte(out), []byte("fix: "))
	line, _, _ := bytes.Cut(first, []byte("\n"))
	assert.Contains(t, refusal, string(line))
}

func TestDoctor_RefusesALogFileThatARunCannotOpen(t *testing.T) {
	t.Parallel()

	m := newMachine(t)
	require.NoError(t, os.Mkdir(m.state(), 0o700))
	log := filepath.Join(m.state(), "flow.log")
	require.NoError(t, os.WriteFile(log, []byte("kept\n"), 0o400))

	code, out := runDoctor(t, m, cli.Doctor{}, m.env())

	require.Equal(t, 1, code)
	require.Contains(t, out, "ok   state folder\nFAIL log file\n     fix: open the log file: open "+log+": permission denied. Give your user the right to write this file, or move it away, and a run makes a new one\n")
}

func TestDoctor_RefusesADatabaseAddressWithTheTextOfARun(t *testing.T) {
	t.Parallel()

	m := newMachine(t)
	env := m.env()
	env["BEEHEST_DATABASE_URL"] = "mysql://u:secret-word@host/db"

	code, out := runDoctor(t, m, cli.Doctor{}, env)

	require.Equal(t, 1, code)
	assert.Contains(t, out, "FAIL database address\n     fix: ")
	assert.NotContains(t, out, "secret-word")
	assert.NotContains(t, out, "FAIL database\n")

	_, want := config.DatabaseOf(env)
	require.Error(t, want)
	assert.Contains(t, out, want.Error())
}

func TestDoctor_RefusesAPostgresServerThatDoesNotAnswerAndPrintsNoPassword(t *testing.T) {
	t.Parallel()

	m := newMachine(t)
	env := m.env()
	address := url.URL{Scheme: "postgres", User: url.UserPassword("beehest", "secret-word"), Host: "127.0.0.1:1", Path: "/none"}
	env["BEEHEST_DATABASE_URL"] = address.String()

	code, out := runDoctor(t, m, cli.Doctor{}, env)

	require.Equal(t, 1, code)
	require.Contains(t, out, "FAIL database\n     fix: cannot reach the database at ")
	assert.Contains(t, out, "Check that the server runs and that the address is right")
	assert.NotContains(t, out, "secret-word")
	assert.NoDirExists(t, m.state())
}

func TestDoctor_RefusesAFolderAtTheNameOfADatabaseFile(t *testing.T) {
	t.Parallel()

	m := newMachine(t)
	require.NoError(t, os.MkdirAll(filepath.Join(m.state(), "ledger.db"), 0o700))

	code, out := runDoctor(t, m, cli.Doctor{}, m.env())

	require.Equal(t, 1, code)
	require.Contains(t, out, "FAIL database\n     fix: ledger.db is a folder. Move ledger.db")
}

func TestDoctor_ReportsTheCheckOfTheTokensAndTheForgeAndRunsItOnlyOnAConfigThatLoads(t *testing.T) {
	t.Parallel()

	m := newMachine(t)
	calls := 0
	refused := cli.Doctor{Writers: func(_ context.Context, cfg config.Config, env map[string]string) error {
		calls++

		assert.Contains(t, cfg.Projects, "p")
		assert.Equal(t, m.state(), env["BEEHEST_STATE_DIR"])

		return errors.New("project p: the writer token can change CI")
	}}

	code, out := runDoctor(t, m, refused, m.env())

	require.Equal(t, 1, code)
	require.Contains(t, out, "FAIL tokens and forge abilities\n     fix: project p: the writer token can change CI\n")
	require.Equal(t, 1, calls)

	source := t.TempDir()
	writeConfig(t, m.config, "projects/p.star", localSourceProject(source))

	env := m.env()
	env["TMPDIR"] = filepath.Join(source, "tmp")

	code, out = runDoctor(t, m, refused, env)

	require.Equal(t, 1, code)
	require.Contains(t, out, "FAIL temporary folder outside the sources\n")
	assert.NotContains(t, out, "tokens and forge abilities", "the check makes a temporary folder, so it does not run with one inside a source")
	assert.Equal(t, 1, calls)

	writeConfig(t, m.config, "projects/bad.star", "project(")

	code, out = runDoctor(t, m, refused, m.env())

	require.Equal(t, 1, code)
	assert.NotContains(t, out, "tokens and forge abilities", "a run reads no token from a config that does not load")
	assert.Equal(t, 1, calls)
}
