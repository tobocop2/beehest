package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

// slowSky puts a fake sky first on the PATH whose call of the given word takes the seconds.
func slowSky(t *testing.T, word, seconds string) {
	t.Helper()

	fakeCluster(t)

	bin := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(bin, "sky"), "#!/bin/sh\nif [ \"$1\" = "+word+" ]; then exec sleep "+seconds+"; fi\nexit 0\n"))
	require.NoError(t, exectest.Write(filepath.Join(bin, "ssh"), fakeSSHFlock))
	t.Setenv("PATH", bin+":"+testPath)
}

func TestNewSkyPilotHost_ALaunchHasTheRunLimitForTheSetupOnTopOfTheLimitOfACall(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	slowSky(t, "launch", "3")

	h, err := newSkyPilotHostWithin(setupProject(), forgeAt("https://example.test/forge/n.git"), time.Second)
	require.NoError(t, err)

	require.NoError(t, h.Up(t.Context()))
}

func TestNewSkyPilotHost_ALaunchWithNoSetupCommandKeepsTheLimitOfACall(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	slowSky(t, "launch", "30")

	project := setupProject()
	project.Host.SetupCommand = ""
	h, err := newSkyPilotHostWithin(project, forgeAt("https://example.test/forge/n.git"), time.Second)
	require.NoError(t, err)

	began := time.Now()

	require.Error(t, h.Up(t.Context()))
	assert.Less(t, time.Since(began), 20*time.Second)
}

func TestNewSkyPilotHost_EveryOtherCallKeepsTheLimitOfACall(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	slowSky(t, "down", "30")

	h, err := newSkyPilotHostWithin(setupProject(), forgeAt("https://example.test/forge/n.git"), time.Second)
	require.NoError(t, err)

	began := time.Now()

	require.Error(t, h.Down(t.Context()))
	assert.Less(t, time.Since(began), 20*time.Second)
}

func TestNewSkyPilotHost_ACancelEndsTheLaunchAtOnce(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	slowSky(t, "launch", "30")

	h, err := newSkyPilotHost(setupProject(), forgeAt("https://example.test/forge/n.git"))
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	began := time.Now()

	require.Error(t, h.Up(ctx))
	assert.Less(t, time.Since(began), 20*time.Second)
}
