package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
)

func TestEngineStart_RefusesAnOldGhByItsVersionBeforeAnyOtherCallOfIt(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(bin, "gh-calls")
	script := "#!/bin/sh\necho \"$*\" >> " + log + "\n" +
		`[ "$1" = --version ] && echo 'gh version 2.29.0 (2023-05-10)' && exit 0` + "\n" +
		"echo 'unknown flag: --json' >&2; exit 1\n"
	require.NoError(t, exectest.Write(filepath.Join(bin, "gh"), script))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+testPath)

	_, cfg, opts := withForge(t, false, nil, nil)
	project := cfg.Projects["p"]
	project.Tools = []string{model.ToolGit, "gh"}
	cfg.Projects["p"] = project

	_, err := newEngine(t.Context(), cfg, opts)

	require.ErrorContains(t, err, "project p: beehest needs gh 2.94.0 or newer; found 2.29.0")
	assert.NotContains(t, err.Error(), "credential")

	calls, err := os.ReadFile(log) //nolint:gosec // the log of the test
	require.NoError(t, err)
	assert.Equal(t, "--version\n", string(calls))
}
