//go:build linux

package proc_test

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc"
)

func TestExecRunner_AStepInAScopeKeepsTheDollarSignsOfItsWordsAndVariables(t *testing.T) {
	t.Parallel()
	requireCap(t)

	runner := proc.ExecRunner{Binary: "sh", Dir: t.TempDir(), Timeout: time.Minute, Reap: true, Only: []string{"B=$HOME ${X} $$"}}
	done := runner.Run(t.Context(), []string{"-c", `A=ok; printf '[%s][%s][%s][%s]' "${A}" "$B" "$1" "$2"`, "sh", "$HOME", "%h $$"})

	require.NoError(t, done.SetupErr)
	assert.Equal(t, "[ok][$HOME ${X} $$][$HOME][%h $$]", done.Stdout)
	assert.Empty(t, done.Stderr)
}

func TestScope_ACommandKeepsTheDollarSignsOfItsWords(t *testing.T) {
	t.Parallel()
	requireCap(t)

	cmd := exec.CommandContext(t.Context(), "printf", "%s", "${HOME} $$")

	var out strings.Builder

	cmd.Stdout = &out

	require.NoError(t, proc.Scope(t.Context(), cmd, proc.NewUnit()))
	require.NoError(t, cmd.Run())
	assert.Equal(t, "${HOME} $$", out.String())
}

// The stand-in answers the check of the scope as a systemd-run that expands the words of a command, or as one that does not.
// It prints the words of the command as it got them, so a doubled $ stays visible.
func TestExecRunner_TheWordsOfAStepAreEscapedOnlyForASystemdRunThatExpandsThem(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		answer, want string
	}{
		"it expands":         {answer: "$", want: "<$$HOME><$$$${X}>"},
		"it does not expand": {answer: "$$", want: "<$HOME><$${X}>"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := filepath.Join(t.TempDir(), "systemd-run")
			require.NoError(t, exectest.Write(fake, "#!/bin/sh\nwhile [ \"$1\" != -- ]; do shift; done\nshift\n[ \"$3\" = '$$' ] && { printf %s '"+test.answer+"'; exit 0; }\nprintf '<%s>' \"$@\"\n"))

			runner := proc.WithScopeTools(proc.ExecRunner{Binary: "printf", Dir: t.TempDir(), Reap: true}, fake, "true", "p2x-fake-")
			done := runner.Run(t.Context(), []string{"$HOME", "$${X}"})

			require.NoError(t, done.SetupErr)
			assert.True(t, strings.HasSuffix(done.Stdout, test.want), "the words end with %s: %s", test.want, done.Stdout)
		})
	}
}
