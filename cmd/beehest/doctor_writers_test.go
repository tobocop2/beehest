package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
)

// The test sets TMPDIR for the process, so it does not run beside others.
func TestDoctorWriters_ReadsTheWriterTokenAndLeavesNoFile(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)

	cfg, opts := writerHome(t)
	state := filepath.Join(t.TempDir(), "state")
	env := opts.Env
	env["BEEHEST_STATE_DIR"] = state

	require.NoError(t, doctorWriters(t.Context(), cfg, env))

	left, err := os.ReadDir(temp)
	require.NoError(t, err)
	assert.Empty(t, left, "the gh config folder of the check is removed")
	assert.NoDirExists(t, state)

	require.NoError(t, os.Remove(filepath.Join(env["HOME"], ".config", "beehest", "credentials", "writer.token")))

	refused := doctorWriters(t.Context(), cfg, env)

	_, run := (adapters{writers: &writers{}}).started(t.Context(), cfg, opts)
	require.Error(t, run)
	require.EqualError(t, refused, run.Error(), "doctor refuses with the words of a run")
	assert.NotContains(t, refused.Error(), writerToken)
}

func TestDoctorWriters_NeedsNoTemporaryFolderWithoutAWriter(t *testing.T) {
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "none"))

	require.NoError(t, doctorWriters(t.Context(), config.Config{}, map[string]string{}))

	cfg, opts := writerHome(t)
	require.ErrorContains(t, doctorWriters(t.Context(), cfg, opts.Env), "set TMPDIR to a folder that you can write")
}

// A file where a run makes the gh config folder stops a run, so doctor refuses it.
func TestDoctorWriters_RefusesAFileWhereARunMakesTheGhConfigFolder(t *testing.T) {
	t.Parallel()

	for name, file := range map[string]string{"the folder of all roles": "roles", "the folder of the role": filepath.Join("roles", "p")} {
		cfg, opts := writerHome(t)
		state := t.TempDir()
		opts.Env["BEEHEST_STATE_DIR"] = state
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(state, file)), 0o700), name)
		require.NoError(t, os.WriteFile(filepath.Join(state, file), nil, 0o600), name)

		err := doctorWriters(t.Context(), cfg, opts.Env)
		require.ErrorContains(t, err, "project p: make the gh config folder: ", name)
		require.ErrorContains(t, err, "Move "+model.ShellQuote(filepath.Join(state, file))+" away", name)
		require.Error(t, (&writers{}).start(t.Context(), cfg, flow.Options{StateDir: state, Env: opts.Env}), name)
	}

	for name, link := range map[string]string{"a link to nothing for all roles": "roles", "a link to nothing for the role": filepath.Join("roles", "p")} {
		cfg, opts := writerHome(t)
		state := t.TempDir()
		opts.Env["BEEHEST_STATE_DIR"] = state
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(state, link)), 0o700), name)
		require.NoError(t, os.Symlink("gone", filepath.Join(state, link)), name)

		require.ErrorContains(t, doctorWriters(t.Context(), cfg, opts.Env), "Move "+model.ShellQuote(filepath.Join(state, link))+" away", name)
		require.Error(t, (&writers{}).start(t.Context(), cfg, flow.Options{StateDir: state, Env: opts.Env}), name)
	}

	for name, closed := range map[string]string{"all roles closed": "roles", "the role closed": filepath.Join("roles", "p")} {
		cfg, opts := writerHome(t)
		state := t.TempDir()
		opts.Env["BEEHEST_STATE_DIR"] = state
		folder := filepath.Join(state, closed)
		require.NoError(t, os.MkdirAll(folder, 0o700), name)
		require.NoError(t, os.Chmod(folder, 0o500), name)                //nolint:gosec // the test closes a folder, which the check refuses
		t.Cleanup(func() { assert.NoError(t, os.Chmod(folder, 0o700)) }) //nolint:gosec // a folder needs the right to search it

		require.ErrorContains(t, doctorWriters(t.Context(), cfg, opts.Env), "Run `chmod u+wx "+model.ShellQuote(folder)+"`", name)
		require.Error(t, (&writers{}).start(t.Context(), cfg, flow.Options{StateDir: state, Env: opts.Env}), name)
	}

	cfg, opts := writerHome(t)
	opts.Env["BEEHEST_STATE_DIR"] = "relative"
	require.NoError(t, doctorWriters(t.Context(), cfg, opts.Env), "the check of the state folder reports the path")
}

// A gh run of doctor carries the variable that keeps gh from writing its ID file, and a gh run of the engine does not.
func TestWritersRunner_OnlyDoctorSetsTheQuietVariable(t *testing.T) {
	t.Parallel()

	cfg, opts := writerHome(t)
	writer := cfg.Projects["p"].Project
	plain := writer
	plain.Credentials = nil

	for name, quiet := range map[string][]string{"a run": nil, "doctor": {quietGh}} {
		roles := &writers{}
		roles.owner.quiet = quiet
		require.NoError(t, roles.start(t.Context(), cfg, opts), name)

		owner, err := roles.runner(plain)
		require.NoError(t, err, name)
		role, err := roles.runner(writer)
		require.NoError(t, err, name)

		assert.Equal(t, quiet, owner.Env, name)

		if quiet == nil {
			assert.NotContains(t, role.Only, quietGh, name)
		} else {
			assert.Contains(t, role.Only, quietGh, name)
		}
	}
}

// The gh run that reads the token of the owner carries the same variable. The test sets PATH, so it does not run beside others.
func TestOwnerToken_OnlyDoctorSetsTheQuietVariable(t *testing.T) {
	bin := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(bin, "gh"), "#!/bin/sh\necho \"track=$DO_NOT_TRACK\"\n"))
	t.Setenv("PATH", bin)
	t.Setenv("DO_NOT_TRACK", "0")

	for want, quiet := range map[string][]string{"track=0": nil, "track=1": {quietGh}} {
		token, err := (&ownerTokens{quiet: quiet}).fetchToken(t.Context(), "github.com")
		require.NoError(t, err)
		assert.Equal(t, want, token)
	}
}
