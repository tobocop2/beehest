package gate

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestJobKey_AGateWithNoDigestFindsItsJobOnlyForTheSameCommandAndFolder(t *testing.T) {
	t.Parallel()

	noShell := func(context.Context, string, string) (string, int) { return "fatal: bad object", 128 }
	keyOf := func(command, dir string, clean bool) string {
		request := Request{Project: model.Project{Name: "demo", Gate: command, BuildHost: "gpu-a", PinFile: ".tool-versions"}, Dir: dir, JobKey: "run-1:4", BaseSHA: "b1"}
		tree := State{Head: "a1", Clean: clean}
		g := New(noShell, nil, nil)

		require.Empty(t, g.keyID(context.Background(), request, tree), "the gate has no digest")

		return g.jobKey(context.Background(), request, tree)
	}

	for name, clean := range map[string]bool{"a_pin_file_that_cannot_be_read": true, "a_tree_with_changes": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			first := keyOf("make old", "/state-1/trees/demo/1", clean)

			assert.Equal(t, first, keyOf("make old", "/state-1/trees/demo/1", clean), "the same call finds its job")
			assert.NotEqual(t, first, keyOf("make new", "/state-1/trees/demo/1", clean), "another command gets a job of its own")
			assert.NotEqual(t, first, keyOf("make old", "/state-2/trees/demo/1", clean), "another state folder gets a job of its own")
		})
	}
}
