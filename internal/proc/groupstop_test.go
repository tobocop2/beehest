package proc

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

// underAGroupStop runs body in a copy of the test program whose process group gets a hangup and an interrupt while the program that body starts runs.
func underAGroupStop(t *testing.T, name, answer string, body func(t *testing.T, program string)) {
	t.Helper()

	if folder, copied := exectest.InTestCopy(); copied {
		body(t, filepath.Join(folder, name))

		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	folder := t.TempDir()
	require.NoError(t, exectest.Held(folder, name, answer))

	var out bytes.Buffer

	cmd := exectest.TestCopy(ctx, t.Name(), folder)
	cmd.Stdout, cmd.Stderr = &out, &out

	require.NoError(t, exectest.GroupStop(ctx, cmd, folder), out.String())
	require.Contains(t, out.String(), "--- PASS: "+t.Name())
}

func TestProcessTable_AHangupOfTheGroupDoesNotEndPs(t *testing.T) { //nolint:paralleltest // the copy sets PATH
	underAGroupStop(t, "ps", "echo '1 0 1 S'", func(t *testing.T, program string) {
		t.Setenv("PATH", filepath.Dir(program)+":/usr/bin:/bin")

		table, err := processTable()

		require.NoError(t, err)
		require.Len(t, table, 1)
	})
}
