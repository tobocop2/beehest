package ssh_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

func TestReadLoad_AWorkRootWithLettersIsReadInEachShell(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("the read script reads /proc")
	}

	requireFlock(t)

	for _, shell := range hostShells {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()

			first := shellFolder(t, shell)
			login := t.TempDir()

			for name, root := range map[string]string{
				"an absolute root":              filepath.Join(login, letters),
				"a root under the login folder": "~/" + letters,
			} {
				folder := filepath.Join(login, letters)
				slots := filepath.Join(folder, ".beehest", "slots")
				require.NoError(t, os.MkdirAll(filepath.Join(slots, "bench"), 0o700), name)
				require.NoError(t, os.WriteFile(filepath.Join(slots, "bench", "1.lock"), nil, 0o600), name)
				require.NoError(t, os.WriteFile(filepath.Join(slots, ".host.lock"), []byte("beehest-a\n"), 0o600), name)
				markDrain(t, folder)
				holdLock(t, filepath.Join(slots, "bench", "1.lock"))
				holdLock(t, filepath.Join(slots, ".host.lock"))

				h, err := ssh.New("box", configRoot(root), cLocale{localRunner{first: first, dir: login}})
				require.NoError(t, err, name)

				load, err := h.ReadLoad(t.Context())
				require.NoError(t, err, name)
				assert.True(t, load.Draining, name)
				assert.True(t, load.Whole.Held, name)
				require.Len(t, load.Held, 1, name)
				assert.Equal(t, "bench", load.Held[0].Class, name)

				login = t.TempDir()
			}
		})
	}
}

func TestCleanup_ADrainedWorkRootWithLettersStartsNoCommandInEachShell(t *testing.T) {
	t.Parallel()

	for _, shell := range hostShells {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()

			tools := newCleanupTools(t)
			tools.root = filepath.Join(tools.root, letters)
			markDrain(t, tools.root)
			require.NoError(t, os.Symlink(filepath.Join(shellFolder(t, shell), "sh"), filepath.Join(tools.folder, "sh")))

			var runner proc.Runner = cLocale{tools.runner()}

			run, err := cleanupHost(t, tools.root, "true", runner).Cleanup(t.Context())

			require.NoError(t, err)
			assert.Equal(t, model.Cleanup{State: model.CleanupDrained}, run)
			assert.Zero(t, tools.starts(t))
		})
	}
}

func TestCleanup_AWorkRootWithLettersRunsItsCommandInEachShell(t *testing.T) {
	t.Parallel()

	requireFlock(t)

	for _, shell := range hostShells {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()

			tools := newCleanupTools(t)
			tools.root = filepath.Join(tools.root, letters)
			require.NoError(t, os.MkdirAll(filepath.Join(tools.root, ".beehest"), 0o700))
			require.NoError(t, os.Symlink(filepath.Join(shellFolder(t, shell), "sh"), filepath.Join(tools.folder, "sh")))

			var runner proc.Runner = cLocale{tools.runner()}

			run, err := cleanupHost(t, tools.root, "echo freed", runner).Cleanup(t.Context())
			require.NoError(t, err)
			assert.Equal(t, model.CleanupEnded, run.State)

			text, err := os.ReadFile(filepath.Join(tools.root, ".beehest", "cleanup.log"))
			require.NoError(t, err)
			assert.Equal(t, "freed\n", string(text))

			holder, err := os.ReadFile(filepath.Join(tools.root, ".beehest", host.SlotsFolder, host.WholeLock)) //nolint:gosec // the path is inside the temporary folder of the test
			require.NoError(t, err)
			assert.Equal(t, "beehest-cleanup\n", string(holder), "the lock of the whole host names the cleanup")
		})
	}
}
