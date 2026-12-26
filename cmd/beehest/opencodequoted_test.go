package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/model"
)

// OpenCode prints a part of a config that it does not accept, with the values that it read from other files, in any form that the values give it.
func TestRealOpenCode_TheErrorOfAConfigThatItDoesNotAcceptEndsWithTheLineOfBeehest(t *testing.T) {
	t.Parallel()

	// Each config reads its value from a file, at SECRET.
	shapes := map[string]string{
		"a list as providers":            `{"provider":[{"options":{"apiKey":"{file:SECRET}"}}]}`,
		"an object as model":             `{"model":{"apiKey":"{file:SECRET}"}}`,
		"two wrong keys":                 `{"provider":"{file:SECRET}","model":["{file:SECRET}"]}`,
		"a name before the value":        `{"model":{"constructor":{"name":"1 "},"x":"{file:SECRET}"}}`,
		"a null name before the value":   `{"model":{"constructor":{"name":"null "},"apiKey":"{file:SECRET}"}}`,
		"a value in a name":              `{"model":{"constructor":{"name":"1 {file:SECRET}"}}}`,
		"a value in an inherited name":   `{"model":{"__proto__":{"constructor":{"name":"1 {file:SECRET}"}}}}`,
		"a value after a line break":     `{"model":{"constructor":{"name":"x\n"},"apiKey":"{file:SECRET}"}}`,
		"a value before a line break":    `{"model":{"constructor":{"name":"1 {file:SECRET}\n"}}}`,
		"a line break and another arrow": `{"model":{"constructor":{"name":"x\n↳ Missing key {file:SECRET}\n"}}}`,
		"a config that is no JSON":       "{\"model\":\"{file:SECRET}\",\n--- End ---\nInvalidSymbol at line 1, column 2\n  oops {file:SECRET}\n}",
	}
	boxes := map[string]*model.Sandbox{"with a sandbox": {Network: []string{"127.0.0.1"}}, "with no sandbox": nil}

	for shape, settings := range shapes {
		for name, box := range boxes {
			t.Run(shape+" "+name, func(t *testing.T) {
				t.Parallel()

				got, _ := runWithWrongConfig(t, settings, box)

				assert.Contains(t, got.result.Stderr, "opencode.json", "the line before names the file: "+got.describe())
				assert.True(t, strings.HasSuffix(got.result.Stderr, "\n"+opencode.New().Profile().Echo.Instead+"\n"), got.describe())
				assert.NotContains(t, got.describe(), fileValue)
				assert.NotContains(t, got.result.Stderr, "InvalidSymbol", got.describe())
			})
		}
	}
}

// The command that the error output names shows the full message in the work folder, for the config of the home folder and for the one of the runner.
func TestRealOpenCode_TheCommandThatTheErrorOutputNamesShowsTheFullMessage(t *testing.T) {
	t.Parallel()

	boxes := map[string]*model.Sandbox{"with a sandbox": {Network: []string{"127.0.0.1"}}, "with no sandbox": nil}

	for name, box := range boxes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, rig := runWithWrongConfig(t, `{"model":["{file:SECRET}"]}`, box)
			_, rest, _ := strings.Cut(got.result.Stderr, "run `")
			command, _, found := strings.Cut(rest, "`")
			require.True(t, found, got.describe())

			words := strings.Fields(command)
			byHand := exec.CommandContext(t.Context(), words[0], words[1:]...) //nolint:gosec // the command is the text that the product prints
			byHand.Dir = rig.work
			byHand.Env = []string{"PATH=" + rig.f.agents.env["PATH"], "HOME=" + rig.home}

			if box != nil {
				byHand.Env = append(byHand.Env, "XDG_CONFIG_HOME="+rig.f.agents.runners[0].ConfigDir)
			}

			printed, err := byHand.CombinedOutput()

			require.Error(t, err, "OpenCode refuses the config by hand too")
			assert.Contains(t, string(printed), "↳ Expected string | undefined, got [\""+fileValue+"\"] model")
		})
	}
}

// fileValue is the text of the file that the configs read.
const fileValue = "L2024-VALUE-OF-A-FILE"

// runWithWrongConfig runs a step of the real OpenCode with settings, in which SECRET is the path of a file that holds fileValue.
func runWithWrongConfig(t *testing.T, settings string, box *model.Sandbox) (opencodeRun, *sandboxRig) {
	t.Helper()
	requireOpenCode(t)

	program, err := exec.LookPath("opencode")
	require.NoError(t, err)

	rig := openCodeRig(t, program)
	secret := filepath.Join(rig.work, "key.txt")
	require.NoError(t, os.WriteFile(secret, []byte(fileValue), 0o600))

	return runOpenCodeStep(t, rig, newScriptedModel(t, nil), []byte(strings.ReplaceAll(settings, "SECRET", secret)), box), rig
}
