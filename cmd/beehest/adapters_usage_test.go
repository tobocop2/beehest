package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store/beads/beadstest"
)

func TestAdapters_TheUsageReadOfTheClaudeAdapterStartsUnderTheBubblewrapOnThePathOfTheEnvironment(t *testing.T) {
	t.Parallel()

	tools := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(tools, "claude"), "#!/bin/sh\necho fake-claude-ran >&2\nexit 7\n"))
	writeBwrapTo(t, tools)

	table := newAdapters(beadstest.NewBd(t), nil, map[string]string{"PATH": tools, "HOME": t.TempDir()})

	adapter, ok := table.agent(claude.Name).(claude.Adapter)
	require.True(t, ok, "the table builds the adapter of Claude")

	reading := adapter.ReadUsage(t.Context(), model.Runner{Name: "a", Agent: claude.Name, ConfigDir: t.TempDir()})

	require.Equal(t, "claude exited 7: fake-claude-ran", reading.Reason(), "the bubblewrap that the read found on the PATH of the environment started the CLI")

	logged := filepath.Join(tools, "bwrap.log")
	if runtime.GOOS != outerOS {
		assert.NoFileExists(t, logged, "a system with no outer layer starts the CLI as it is")

		return
	}

	text, err := os.ReadFile(filepath.Clean(logged))
	require.NoError(t, err)
	assert.Contains(t, string(text), " cmd="+filepath.Join(tools, "claude"))
}
