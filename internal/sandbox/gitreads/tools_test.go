package gitreads

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/bubblewrap"
)

func TestEngineTools_TakeTheChosenEnforcerOrTheOtherOneThatRuns(t *testing.T) {
	t.Parallel()

	first, other := &recorded{}, &passThrough{}
	paths := config.ProcessEnv()["PATH"]
	chosen := func(string) (sandbox.Enforcer, error) { return first, nil }
	none := func(string) (sandbox.Enforcer, error) { return nil, sandbox.ErrUnavailable }

	tools, err := engineTools(t.Context(), paths, chosen, other)
	require.NoError(t, err)
	assert.Same(t, first, tools.Enforcer)
	assert.FileExists(t, tools.Git.Binary)

	tools, err = engineTools(t.Context(), paths, none, other)
	require.NoError(t, err)
	assert.Same(t, other, tools.Enforcer)

	_, err = engineTools(t.Context(), paths, none, unavailable{})
	require.ErrorIs(t, err, sandbox.ErrUnavailable)

	_, err = engineTools(t.Context(), t.TempDir(), chosen, other)
	assert.ErrorContains(t, err, "find git")
}

func TestEngineTools_AreLookedUpOnceAndNotEndedByTheFirstCall(t *testing.T) {
	t.Parallel()

	ended, cancel := context.WithCancel(t.Context())
	cancel()

	lookup := EngineTools(config.ProcessEnv()["PATH"])
	first, errFirst := lookup(ended)
	second, errSecond := lookup(t.Context())

	require.NotErrorIs(t, errFirst, context.Canceled)
	assert.Equal(t, errFirst, errSecond)
	assert.Equal(t, first, second)
}

func TestEngineTools_ABubblewrapWithNoOptionForAnOpenFileGivesNoToolsAndNamesTheRepair(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(dir, bubblewrap.Program), "#!/bin/sh\necho 'bwrap: Unknown option --bind-fd' >&2\nexit 1\n"))

	none := func(string) (sandbox.Enforcer, error) { return nil, errors.New("no Landlock here") }

	tools, err := engineTools(t.Context(), config.ProcessEnv()["PATH"], none, bubblewrap.New(dir))
	require.ErrorContains(t, err, "no Landlock here")
	require.ErrorContains(t, err, "Install bubblewrap 0.10 or later")
	assert.Zero(t, tools, "a call with no tools does not start")
}
