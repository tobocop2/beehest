package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

// A config outside the work folder is closed to a sandboxed step. It must neither stop the step nor reach it.
func TestRealOpenCode_AConfigOutsideTheWorkFolderDoesNotStopASandboxedStep(t *testing.T) {
	t.Parallel()

	spots := map[string]func(rig *sandboxRig) string{
		"in the parent of the work folder": func(rig *sandboxRig) string { return filepath.Join(filepath.Dir(rig.work), "opencode.json") },
		"in the .opencode folder of the home folder": func(rig *sandboxRig) string {
			return filepath.Join(rig.home, ".opencode", "opencode.json")
		},
	}

	for name, spot := range spots {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			requireOpenCode(t)

			program, err := exec.LookPath("opencode")
			require.NoError(t, err)

			rig := openCodeRig(t, program)
			outside := spot(rig)
			require.NoError(t, os.MkdirAll(filepath.Dir(outside), 0o700))
			require.NoError(t, os.WriteFile(outside, []byte(`{"username":"L2028-OUTSIDE"}`), 0o600))

			scripted := newScriptedModel(t, []modelStep{{tool: "bash", args: map[string]string{"command": "cat " + outside, "description": "read"}}, {say: "done"}})
			got := runOpenCodeStep(t, rig, scripted, providerConfig(t, scripted.url(), openRules()), &model.Sandbox{Network: []string{"127.0.0.1"}})

			require.Equal(t, agent.OutcomeExited, got.result.Outcome, got.describe())
			require.Len(t, got.tools, 1, got.describe())
			assert.NotContains(t, got.requests, "L2028-OUTSIDE", "the file stays closed: "+got.describe())
		})
	}
}

// A work folder that is reached through a link, as each folder below /var is on macOS, is the work folder of the step and no outside folder.
func TestRealOpenCode_AStepWithALinkedWorkFolderReadsItWithTheDefaultRules(t *testing.T) {
	t.Parallel()
	requireOpenCode(t)

	program, err := exec.LookPath("opencode")
	require.NoError(t, err)

	rig := openCodeRig(t, program)
	parent := filepath.Dir(rig.work)
	linked := filepath.Join(t.TempDir(), "linked")
	require.NoError(t, os.Symlink(parent, linked))
	link := filepath.Join(linked, filepath.Base(rig.work))
	require.NoError(t, os.WriteFile(filepath.Join(rig.work, "README.txt"), []byte(grantedText+"\n"), 0o600))
	rig.work, rig.f.agents.trees = link, treeAt(link)

	readme := filepath.Join(link, "README.txt")
	scripted := newScriptedModel(t, []modelStep{
		{tool: "read", args: map[string]string{"filePath": readme}},
		{tool: "bash", args: map[string]string{"command": "cat " + readme, "description": "read"}},
		{say: "done"},
	})
	got := runOpenCodeStep(t, rig, scripted, providerConfig(t, scripted.url(), nil), &model.Sandbox{Network: []string{"127.0.0.1"}})

	require.Equal(t, agent.OutcomeExited, got.result.Outcome, got.describe())
	require.Len(t, got.tools, 2, got.describe())
	assert.Contains(t, got.tools[0], grantedText, got.describe())
	assert.Contains(t, got.tools[1], grantedText, got.describe())
}
