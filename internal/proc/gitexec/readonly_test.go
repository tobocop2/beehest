package gitexec_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
)

// heldGit puts a fake git first on PATH. The first call whose arguments hold word leaves a child that keeps the output open. The function returns the file
// with the arguments of each call.
func heldGit(t *testing.T, word string) string {
	t.Helper()

	bin := t.TempDir()
	log := filepath.Join(bin, "calls")
	script := fmt.Sprintf("#!/bin/sh\necho \"$*\" >> '%s'\ncase \"$*\" in *%s*) if mkdir '%s' 2> /dev/null; then sleep 5 & fi ;; esac\n", log, word, filepath.Join(bin, "held"))
	require.NoError(t, exectest.Write(filepath.Join(bin, "git"), script))
	t.Setenv("PATH", strings.Join([]string{bin, "/usr/bin", "/bin"}, string(os.PathListSeparator)))

	return log
}

func TestRunner_RepeatsAMarkedReadWhoseOutputStaysOpenAndNoOtherCall(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	log := heldGit(t, "status")
	read := gitexec.New(t.TempDir(), 0).Run(proc.WithReadOnly(t.Context()), []string{"status"})

	assert.Zero(t, read.ExitCode, read.Stderr)
	assert.Equal(t, 2, strings.Count(calls(t, log), "status"))

	log = heldGit(t, "commit")
	write := gitexec.New(t.TempDir(), 0).Run(t.Context(), []string{"commit"})

	assert.NotZero(t, write.ExitCode)
	assert.NotContains(t, write.Stderr, "WaitDelay", "the text says what happened to git")
	assert.Equal(t, 1, strings.Count(calls(t, log), "commit"), "a call that writes is never repeated")
}

func TestRunner_TheReadOfTheSettingsBeforeAWriteIsRepeatedAndTheWriteRunsOnce(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	log := heldGit(t, "--list")
	write := cloneRunner(t).Run(t.Context(), []string{"commit"})

	assert.Zero(t, write.ExitCode, write.Stderr)
	assert.Equal(t, 2, strings.Count(calls(t, log), "--list"))
	assert.Equal(t, 1, strings.Count(calls(t, log)+"\n", " commit\n"), "the path of the clone in the other calls can hold the word too")
}

func TestReadConfig_IsRepeatedWhenItsOutputStaysOpen(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	log := heldGit(t, "--get")
	read := gitexec.New(t.TempDir(), 0).ReadConfig(t.Context(), "user.name")

	assert.Zero(t, read.ExitCode, read.Stderr)
	assert.Equal(t, 2, strings.Count(calls(t, log), "--get"))
}
