package gaterun

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/sandbox/seatbelt"
)

// A shell of a gate writes a here-document to a temporary file. zsh takes its name from TMPPREFIX, and sh and bash from TMPDIR.
func TestSandbox_AHereDocumentWorksUnderSeatbelt(t *testing.T) {
	t.Parallel()

	const doc = "cat <<X\nfrom-a-here-document\nX\n"

	for name, argv := range map[string][]string{
		"zsh":  {"/bin/zsh", "-f", "-c", doc},
		"sh":   {"/bin/sh", "-c", doc},
		"bash": {"/bin/bash", "-c", doc},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			out, code := boxOver(t, seatbelt.New()).Run(t.Context(), "p", repoWithCommit(t), argv, nil, time.Minute)
			require.Zero(t, code, out)
			assert.Contains(t, out, "\nfrom-a-here-document\n")
		})
	}
}

func TestSandbox_TheSharedTemporaryFolderStaysClosedUnderSeatbelt(t *testing.T) {
	t.Parallel()

	shared := fmt.Sprintf("/private/tmp/beehest-gate-shared-%d-%d", os.Getpid(), time.Now().UnixNano())

	out, code := boxOver(t, seatbelt.New()).Run(t.Context(), "p", repoWithCommit(t), []string{"/bin/sh", "-c", "echo x > " + shared}, nil, time.Minute)
	require.NotZero(t, code, out)
	assert.Contains(t, out, "not permitted")
	assert.NoFileExists(t, shared)
}
