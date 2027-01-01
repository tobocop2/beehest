package skypilot

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/model"
)

func TestStatus_ReadsTheTemporaryFolderOfTheHeadNodeOnAnotherFileSystem(t *testing.T) {
	t.Parallel()

	h, sky, ssh := newHost(t, hostConfig(nil))
	sky.Plan(upCluster, "status")
	ssh.PlanResult(model.CommandResult{ExitCode: 1}, "sh", ".beehest/draining")
	ssh.PlanContaining(hosttest.DF+"tmpfs 2097152 2097152 0 100% /tmp\n", "df -P")

	got, err := h.Status(context.Background())

	require.NoError(t, err)
	assert.Equal(t, model.DiskReading{FreeBytes: 94371840 * 1024, Readable: true, TempFolder: "/tmp"}, got.Disk)
	assert.True(t, ssh.CalledContaining(host.DiskCall+`"$1" "${TMPDIR:-/tmp}"`), "the read names the temporary folder: %v", ssh.Calls)
}
