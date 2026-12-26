package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// OpenCode quotes a part of a config of the wrong shape in its error, with the values that it read from other files.
func TestRealOpenCode_TheErrorOfAConfigOfTheWrongShapeQuotesNoValueFromAFile(t *testing.T) {
	t.Parallel()

	boxes := map[string]*model.Sandbox{"with a sandbox": {Network: []string{"127.0.0.1"}}, "with no sandbox": nil}
	for name, box := range boxes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			requireOpenCode(t)

			program, err := exec.LookPath("opencode")
			require.NoError(t, err)

			rig := openCodeRig(t, program)
			secret := filepath.Join(rig.work, "key.txt")
			require.NoError(t, os.WriteFile(secret, []byte("L2024-VALUE-OF-A-FILE"), 0o600))

			settings := `{"provider":[{"options":{"apiKey":"{file:` + secret + `}"}}]}`
			got := runOpenCodeStep(t, rig, newScriptedModel(t, nil), []byte(settings), box)

			assert.Contains(t, got.result.Stderr, "got [redacted] provider", got.describe())
			assert.NotContains(t, got.result.Stderr+got.result.Note, "L2024-VALUE-OF-A-FILE", got.describe())
		})
	}
}
