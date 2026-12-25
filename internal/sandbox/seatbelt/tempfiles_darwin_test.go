//go:build darwin

package seatbelt_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/seatbelt"
)

// A step keeps its temporary files in the folder that the plan gives it. mktemp of macOS asks the system for the folder of the user and falls back to TMPDIR
// when the profile does not give it that folder, and zsh keeps a here-document under TMPPREFIX.
func TestProfile_MktempAndAHereDocumentWorkInTheTemporaryFolderOfThePlan(t *testing.T) {
	t.Parallel()

	if err := seatbelt.New().Check(); err != nil {
		unavailable(t, "Seatbelt cannot run on this machine: %v", err)
	}

	temp, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	script := filepath.Join(temp, "script")
	require.NoError(t, os.WriteFile(script, []byte("cat <<X\nfrom-a-here-document\nX\n"), 0o600))

	plan := sandbox.Plan{Read: sandbox.SystemRead(), Write: append(sandbox.SystemWrite(), temp)}
	env := []string{"PATH=/usr/bin:/bin", "TMPDIR=" + temp, "TMPPREFIX=" + filepath.Join(temp, "zsh")}

	for name, argv := range map[string][]string{
		"mktemp_file":   {"/bin/sh", "-c", `f=$(/usr/bin/mktemp) && echo "$f"`},
		"mktemp_folder": {"/bin/sh", "-c", `d=$(/usr/bin/mktemp -d) && echo "$d"`},
		"sh":            {"/bin/sh", script},
		"zsh":           {"/bin/zsh", "-f", script},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()

			code, err := seatbelt.New().Run(ctx, plan, 0, sandbox.Command{Argv: argv, Dir: temp, Env: env, Stdout: &out, Stderr: &out})
			require.NoError(t, err)
			require.Equal(t, 0, code, out.String())

			if name == "sh" || name == "zsh" {
				assert.Equal(t, "from-a-here-document\n", out.String())
			} else {
				assert.Contains(t, out.String(), temp+"/")
			}
		})
	}
}
