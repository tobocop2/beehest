//go:build linux

package proc_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/proc"
)

// The release image has the ps of busybox, which cannot show one process. Without the start time, no process group is recorded.
func TestStartTime_NeedsNoPs(t *testing.T) {
	one := startSleep(t).Process.Pid

	time.Sleep(50 * time.Millisecond)

	two := startSleep(t).Process.Pid

	t.Setenv("PATH", t.TempDir())

	first, err := proc.StartTime(t.Context(), one)
	require.NoError(t, err)

	later, err := proc.StartTime(t.Context(), two)
	require.NoError(t, err)

	assert.NotEqual(t, first, later)
}

func TestStartTime_ReadsTheProcessFiles(t *testing.T) {
	t.Parallel()

	// The fields of a stat file from the state to the start time, which is 4242.
	const fields = " S 1 7 7 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 4242 0 0\n"

	for _, c := range []struct {
		name  string
		files map[string]string
		want  string
		fails string
		gone  bool
	}{
		{name: "a_program_name_with_parentheses_and_spaces", files: map[string]string{"7/stat": "7 (a) b (c)" + fields, "sys/kernel/random/boot_id": "b-1\n"}, want: "b-1 4242"},
		{name: "no_process", files: map[string]string{"sys/kernel/random/boot_id": "b-1\n"}, fails: "no such process", gone: true},
		{name: "a_short_stat_file", files: map[string]string{"7/stat": "7 (a) S 1\n"}, fails: "the stat file is too short"},
		{name: "no_boot_id", files: map[string]string{"7/stat": "7 (a)" + fields}, fails: "boot_id"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			for name, text := range c.files {
				path := filepath.Join(root, name)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
				require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
			}

			got, err := proc.StartTimeIn(root, 7)

			if c.fails != "" {
				require.ErrorContains(t, err, c.fails)
				assert.Equal(t, c.gone, errors.Is(err, proc.ErrNoProcess))

				return
			}

			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}
}
