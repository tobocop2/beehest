package ssh_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
)

func TestReadLoad_ACleanupRecordThatCannotBeReadIsReportedAndIsNotARun(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	for name, plant := range map[string]func(record string) error{
		"a link to nothing":   func(record string) error { return os.Symlink(record+".gone", record) },
		"a start cut short":   func(record string) error { return os.WriteFile(record, []byte("17000"), 0o600) },
		"an end with no exit": func(record string) error { return os.WriteFile(record, []byte("1700000000 1700000600"), 0o600) },
		"no permission":       func(record string) error { return os.WriteFile(record, []byte("1700000000"), 0o000) },
	} {
		if name == "no permission" && os.Geteuid() == 0 {
			continue
		}

		tools := newCleanupTools(t)
		require.NoError(t, plant(filepath.Join(tools.runtime, "beehest-cleanup")), name)

		load, err := tools.host(t, "true").ReadLoad(t.Context())

		require.NoError(t, err, name)
		assert.Equal(t, model.Cleanup{State: model.CleanupUnreadable}, load.Cleanup, name)
	}

	load, err := newCleanupTools(t).host(t, "true").ReadLoad(t.Context())
	require.NoError(t, err)
	assert.Equal(t, model.Cleanup{}, load.Cleanup, "no record is no report")
}
