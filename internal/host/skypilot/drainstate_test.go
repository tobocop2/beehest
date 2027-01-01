package skypilot

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/host/link"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// headShell runs the command of an ssh call in a real shell, in the login folder of a head node.
type headShell struct {
	proc.Runner
	login string
}

func (s headShell) Run(ctx context.Context, args []string) model.CommandResult {
	at := 0
	for at+1 < len(args) && args[at] == "-o" {
		at += 2
	}

	// The word at args[at] is the target. The others are quoted words of one shell command.
	return proc.NewExecRunner("sh", s.login).Run(ctx, []string{"-c", strings.Join(args[at+1:], " ")})
}

func TestDraining_ReadsTheMarkerOfARealFolder(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root enters every folder")
	}

	for name, tc := range map[string]struct {
		make    func(t *testing.T, state string)
		drains  bool
		failure error
	}{
		"no state folder": {make: func(*testing.T, string) {}},
		"a marker": {make: func(t *testing.T, state string) {
			t.Helper()
			require.NoError(t, os.Mkdir(state, 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(state, "draining"), nil, 0o600))
		}, drains: true},
		"a marker that is a link to nothing": {make: func(t *testing.T, state string) {
			t.Helper()
			require.NoError(t, os.Mkdir(state, 0o700))
			require.NoError(t, os.Symlink(filepath.Join(state, "nowhere"), filepath.Join(state, "draining")))
		}, drains: true},
		"a state folder that cannot be entered": {make: func(t *testing.T, state string) {
			t.Helper()
			require.NoError(t, os.Mkdir(state, 0o000))
			t.Cleanup(func() { assert.NoError(t, exectest.ChmodFolder(state, 0o700)) })
		}, failure: link.ErrCommand},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			login := t.TempDir()
			tc.make(t, filepath.Join(login, stateFolder))

			h := &Host{link: link.New(clusterName, headShell{login: login})}

			drains, err := h.draining(t.Context())

			require.ErrorIs(t, err, tc.failure)
			assert.Equal(t, tc.drains, drains)
		})
	}
}
