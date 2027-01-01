//go:build !linux

package proc

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The fake ps stands for the time zone of the system: it is the zone of the real ps when the environment names none.
func TestStartTime_AChangedTimeZoneOfTheSystemKeepsTheStartTime(t *testing.T) {
	dir := t.TempDir()
	zone := filepath.Join(dir, "zone")
	script := "#!/bin/sh\nTZ=${TZ-$(/bin/cat '" + zone + "')} exec /bin/ps \"$@\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ps"), []byte(script), 0o700))
	t.Setenv("PATH", dir)

	read := func(name string) string {
		require.NoError(t, os.WriteFile(zone, []byte(name), 0o600))
		started, err := StartTime(t.Context(), os.Getpid())
		require.NoError(t, err)

		return started
	}

	assert.Equal(t, read("Asia/Tokyo"), read("America/New_York"))
}
