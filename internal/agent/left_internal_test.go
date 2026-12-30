package agent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc"
)

// The stop of what a program of a run left behind gives what it could not end to the function of the context of the run.
func TestWaited_TheEndOfAProgramGivesWhatItLeftToTheFunctionOfTheContext(t *testing.T) {
	var noted []error

	ctx := proc.WithLeft(t.Context(), func(err error) { noted = append(noted, err) })
	cmd := proc.GroupCommand(t.Context(), "sleep", []string{"60"}, t.TempDir())
	require.NoError(t, cmd.Start())

	bin := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(bin, "ps"), "#!/bin/sh\necho no process\n"))
	server := waited(ctx, cmd, func() string { return "" })
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/bin")

	assert.Empty(t, server.end())
	assert.Len(t, noted, 1)
}
