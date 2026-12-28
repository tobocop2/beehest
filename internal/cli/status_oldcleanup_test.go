package cli_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

func TestStatus_AnOldCleanupIsNotTheReasonThatTheHostIsLowNow(t *testing.T) {
	t.Parallel()

	at, exit := time.Date(2026, time.December, 8, 9, 12, 0, 0, time.UTC), 0

	for name, tc := range map[string]struct {
		low  host.DiskLow
		text string
	}{
		"ended":   {host.DiskLow{FloorGB: 50, Command: true, Cleanup: model.CleanupEnded, Started: &at, Ended: &at, Exit: &exit}, "The last cleanup ended at 2026-12-08 09:12 UTC with exit 0. It starts again with the next job"},
		"stopped": {host.DiskLow{FloorGB: 50, Command: true, Cleanup: model.CleanupStopped, Started: &at}, "The last cleanup started at 2026-12-08 09:12 UTC and was stopped. It starts again with the next job"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			reading := answeredHost("box", host.VerdictDiskLow)
			reading.DiskLow = &tc.low

			rig := newRig(t)
			rig.steering.hosts = []host.Reading{reading}

			code, stdout, stderr := rig.execute(t.Context(), "status")
			require.Equal(t, 0, code, stderr)
			assert.Contains(t, stdout, "\n  under the floor of 50G. "+tc.text+"\n")
			assert.NotContains(t, stdout, "did not free enough")
		})
	}
}
