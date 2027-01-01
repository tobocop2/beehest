package ssh_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/sshtest"
	"github.com/tobocop2/beehest/internal/model"
)

// smallTemp is the answer of host.DiskScript on a machine whose temporary folder is on a file system of its own with no space.
const smallTemp = hosttest.DF + "tmpfs 2097152 2097152 0 100% /tmp\n"

var smallTempReading = model.DiskReading{FreeBytes: 94371840 * 1024, Readable: true, TempFolder: "/tmp"}

func TestStatus_ReadsTheTemporaryFolderOfAnotherFileSystem(t *testing.T) {
	t.Parallel()

	m := sshtest.New(hosttest.Working)
	m.Say = map[string]string{"sh -c beehest_df": smallTemp}
	h, _, _ := newHost(t, m, config())

	got, err := h.Status(t.Context())

	require.NoError(t, err)
	assert.Equal(t, smallTempReading, got.Disk)
	assert.Contains(t, fmt.Sprint(m.Calls), host.DiskCall+`"$1" `+host.UnitTempExpr)
}

func TestReadLoad_ReadsTheTemporaryFolderOfAnotherFileSystem(t *testing.T) {
	t.Parallel()

	m := sshtest.New(hosttest.Working)
	m.Say = map[string]string{loadCall: loadHead + "beehest-df\n" + smallTemp}
	h, _, _ := newHost(t, m, config())

	got, err := h.ReadLoad(t.Context())

	require.NoError(t, err)
	assert.Equal(t, smallTempReading, got.Disk)
	assert.Contains(t, fmt.Sprint(m.Calls), host.DiskCall+". "+host.UnitTempExpr)
}
