package ssh_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// untrusted are the state folders and markers that say nothing sure about a drain. Each one is made under the work root.
var untrusted = map[string]func(t *testing.T, root string){
	"a state folder that cannot be entered": func(t *testing.T, root string) {
		t.Helper()

		state := filepath.Join(root, ".beehest")
		markDrain(t, root)
		require.NoError(t, os.Chmod(state, 0o000))
		t.Cleanup(func() { assert.NoError(t, os.Chmod(state, 0o700)) }) //nolint:gosec // a folder needs the execute bit
	},
	"a marker that is a link to nothing": func(t *testing.T, root string) {
		t.Helper()

		require.NoError(t, os.Mkdir(filepath.Join(root, ".beehest"), 0o700))
		require.NoError(t, os.Symlink(filepath.Join(root, "nowhere"), filepath.Join(root, ".beehest", "drain")))
	},
	"a state folder that is a link to nothing": func(t *testing.T, root string) {
		t.Helper()

		require.NoError(t, os.Symlink(filepath.Join(root, "nowhere"), filepath.Join(root, ".beehest")))
	},
	"a file in the place of the state folder": func(t *testing.T, root string) {
		t.Helper()

		require.NoError(t, os.WriteFile(filepath.Join(root, ".beehest"), nil, 0o600))
	},
}

func TestHostDrain_AMarkerOrFolderThatCannotBeTrustedIsAnErrorInEachShell(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root enters every folder")
	}

	for _, shell := range hostShells {
		for name, make := range untrusted {
			t.Run(shell+" "+name, func(t *testing.T) {
				t.Parallel()

				root := filepath.Join(t.TempDir(), letters)
				require.NoError(t, os.Mkdir(root, 0o700))

				h := hostIn(t, root, shellFolder(t, shell))
				make(t, root)

				_, _, err := h.DrainNote(t.Context())
				require.Error(t, err, "the read of the note")

				status, err := h.Status(t.Context())
				require.Error(t, err, "the status is %s", status.State)

				if runtime.GOOS == "linux" {
					read, _, err := h.ReadHost(t.Context())
					require.Error(t, err, "the read of the load says %s", read.State)
				}
			})
		}
	}
}

func TestHostDrain_AHostWithNoStateFolderOrNoWorkRootIsOpenInEachShell(t *testing.T) {
	t.Parallel()

	for _, shell := range hostShells {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()

			first := shellFolder(t, shell)

			for name, root := range map[string]string{
				"no state folder": t.TempDir(),
				"no work root":    filepath.Join(t.TempDir(), letters, "work"),
			} {
				_, drained, err := hostIn(t, root, first).DrainNote(t.Context())
				require.NoError(t, err, name)
				assert.False(t, drained, name)
			}
		})
	}
}

func TestCleanup_AMarkerThatIsALinkToNothingStartsNoCommand(t *testing.T) {
	t.Parallel()

	requireFlock(t)

	tools := newCleanupTools(t)
	between(t, tools, "ln -s "+tools.root+"/nowhere "+tools.root+"/.beehest/drain")

	run, err := tools.host(t, "touch "+tools.root+"/ran").Cleanup(t.Context())
	require.NoError(t, err)
	assert.Equal(t, model.CleanupDrained, run.State)
	assert.False(t, exists(filepath.Join(tools.root, "ran")))
}
