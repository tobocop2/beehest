package skypilot

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTailShell_PrintsTheLastBytesOfTheLogFileOfAPathInARealShell(t *testing.T) {
	t.Parallel()

	login := t.TempDir()

	folder := filepath.Join(login, "job folder")
	require.NoError(t, os.MkdirAll(folder, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(folder, "run.log"), []byte("in the folder\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(login, "short.log"), []byte("short\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(login, "long.log"), []byte(strings.Repeat("a", 23616)+strings.Repeat("b", 16384)), 0o600))

	for _, tc := range []struct{ name, path, want string }{
		{"a file of the login folder with ~/", "~/short.log", "short\n"},
		{"a folder with ~/ holds run.log", "~/job folder", "in the folder\n"},
		{"a folder holds run.log", folder, "in the folder\n"},
		{"a path with a space", filepath.Join(folder, "run.log"), "in the folder\n"},
		{"a short file is printed whole", filepath.Join(login, "short.log"), "short\n"},
		{"a file over 16384 bytes is cut to 16384", filepath.Join(login, "long.log"), strings.Repeat("b", 16384)},
		{"a missing file fails", "~/missing.log", ""},
		{"an empty path fails", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			command := exec.CommandContext(t.Context(), "sh", "-c", tailShell, "sh", tc.path, "16384") //nolint:gosec // fixed script, arguments from the test
			command.Env = []string{"HOME=" + login, "PATH=/usr/bin:/bin"}

			out, err := command.Output()

			if tc.want == "" {
				require.Error(t, err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, string(out))
		})
	}
}
