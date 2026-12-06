package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/gemini"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
)

// fakeVersionCLI prints the text of the file "version" beside it for --version, after it writes the file that the file "versionwrite" names, as a CLI that fills its home folder.
const fakeVersionCLI = `#!/bin/sh
here=$(dirname "$0")
if [ "$1" = "--version" ]; then
  if [ -e "$here/versionwrite" ]; then echo wrote > "$(cat "$here/versionwrite")" 2>/dev/null; fi
  cat "$here/version"
  exit 0
fi
cat > /dev/null
`

func TestRealEnforcer_AVersionCallOfGeminiAndOpenCodeCannotWriteTheHomeFolder(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	cases := []struct {
		name    string
		kind    model.Agent
		adapter agent.Adapter
	}{
		{"gemini", gemini.Name, gemini.New()},
		{"opencode", opencode.Name, opencode.New()},
	}

	for _, c := range cases { //nolint:paralleltest // t.Setenv changes PATH for the process
		t.Run(c.name, func(t *testing.T) {
			enforcer, err := gitreads.ChooseEnforcer("")
			if err == nil {
				err = enforcer.Check()
			}

			if err != nil {
				t.Skip("no enforcer runs this CLI on this machine: " + err.Error())
			}

			records, home, config := t.TempDir(), t.TempDir(), t.TempDir()
			work, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)

			program := filepath.Join(records, c.name)
			require.NoError(t, exectest.Write(program, fakeVersionCLI))
			require.NoError(t, os.WriteFile(filepath.Join(records, "version"), []byte(c.adapter.Profile().SupportedFrom+"\n"), 0o600))
			t.Setenv("PATH", records+":/bin:/usr/bin")

			spec := agent.Spec{
				Adapter: c.adapter, Runner: model.Runner{Name: "main", Agent: c.kind, ConfigDir: config}, Dir: work, Prompt: "do the step\n", ConfigFolder: config,
				Env:     map[string]string{"PATH": records + ":/bin:/usr/bin", "HOME": home, "LC_ALL": "C"},
				Sandbox: &agent.SandboxPlan{Work: work, GitDirs: []string{t.TempDir()}}, Timeout: time.Minute,
			}

			// The positive control: the fake CLI writes under HOME when nothing confines it.
			control := filepath.Join(home, "written-by-the-control")
			require.NoError(t, os.WriteFile(filepath.Join(records, "versionwrite"), []byte(control), 0o600))
			require.NoError(t, exec.CommandContext(t.Context(), program, "--version").Run()) //nolint:gosec // the fake CLI that this test installed
			require.FileExists(t, control, "the fake CLI writes the home folder when it is not confined")

			confinedWrite := filepath.Join(home, "written-by-the-version-call")
			require.NoError(t, os.WriteFile(filepath.Join(records, "versionwrite"), []byte(confinedWrite), 0o600))
			spec.Enforcer = enforcer

			got := agent.Runner{}.Run(context.Background(), spec)

			require.NotEqual(t, agent.OutcomeNotStarted, got.Outcome, "the version call ran under the enforcer and its output was read: "+got.Note)
			assert.NoFileExists(t, confinedWrite, "the version call under the enforcer cannot write the home folder")
		})
	}
}
