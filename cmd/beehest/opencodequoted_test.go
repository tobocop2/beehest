package main

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/model"
)

// OpenCode 1.x prints a part of a config that it does not accept, with the values that it read from other files, in any form that the values give it, so the error
// output of the result ends with a line of beehest in its place. OpenCode 2.x prints no part of a config: it skips what it does not accept.
func TestRealOpenCode_TheErrorOfAConfigThatItDoesNotAcceptShowsNoValueOfAFile(t *testing.T) {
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

				got, rig, oc := runWithWrongConfig(t, settings, box)

				assert.NotContains(t, got.describe(), fileValue)
				assert.NotContains(t, got.result.Stderr, "InvalidSymbol", got.describe())

				if oc.two {
					assertConfigSkipped(t, got, rig, box)

					return
				}

				assert.Contains(t, got.result.Stderr, "opencode.json", "the line before names the file: "+got.describe())
				assert.True(t, strings.HasSuffix(got.result.Stderr, "\n"+opencode.New().Profile().Echo.Instead+"\n"), got.describe())
			})
		}
	}
}

// assertConfigSkipped checks a run of OpenCode 2.x on a config that it does not accept: the error output is empty, and the step has no provider, so it does not
// start under a sandbox, and ends with no model without one. The log of OpenCode, which a run with no sandbox leaves, says that it skipped the config.
func assertConfigSkipped(t *testing.T, got opencodeRun, rig *sandboxRig, box *model.Sandbox) {
	t.Helper()

	assert.Empty(t, got.result.Stderr, "OpenCode 2.x prints nothing of the config: "+got.describe())

	if box != nil {
		assert.Equal(t, agent.OutcomeNotStarted, got.result.Outcome, got.describe())
		assert.Contains(t, got.result.Note, "OpenCode names no provider host for the model fake/fake-model", got.describe())
		assert.Contains(t, got.result.Note, "a part of its config that it does not accept", "the note names the cause: "+got.describe())

		return
	}

	assert.Equal(t, agent.OutcomeExited, got.result.Outcome, got.describe())
	assert.Contains(t, got.result.Note, "Model unavailable: fake/fake-model", got.describe())

	var logs strings.Builder

	require.NoError(t, filepath.WalkDir(rig.home, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || entry.Name() != "opencode.log" {
			return err
		}

		raw, err := os.ReadFile(path) //nolint:gosec // G304: a file below the home folder of this test
		logs.Write(raw)

		return err
	}))

	assert.Contains(t, logs.String(), "kind=invalid", "OpenCode says in its log that it skipped the config")
	assert.NotContains(t, logs.String(), fileValue, "the log holds no value of a file")
}

// The command that the error output of 1.x names shows the full message in the work folder, for the config of the home folder and for the one of the runner.
// OpenCode 2.x has no such message: the same command reads the file and shows that it kept nothing of it.
func TestRealOpenCode_TheConfigCommandShowsWhatOpenCodeSaysOfAConfigThatItDoesNotAccept(t *testing.T) {
	t.Parallel()

	boxes := map[string]*model.Sandbox{"with a sandbox": {Network: []string{"127.0.0.1"}}, "with no sandbox": nil}

	for name, box := range boxes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, rig, oc := runWithWrongConfig(t, `{"model":["{file:SECRET}"]}`, box)

			// 2.x names no command. --standalone keeps the command from a background service of OpenCode, which would outlive the test.
			words := []string{"opencode", "debug", "config", "--standalone"}
			if !oc.two {
				_, rest, _ := strings.Cut(got.result.Stderr, "run `")
				command, _, found := strings.Cut(rest, "`")
				require.True(t, found, got.describe())

				words = strings.Fields(command)
			}

			byHand := exec.CommandContext(t.Context(), words[0], words[1:]...) //nolint:gosec // the command is the text that the product prints
			byHand.Dir = rig.work
			byHand.Env = []string{"PATH=" + rig.f.agents.env["PATH"], "HOME=" + rig.home}

			if box != nil {
				byHand.Env = append(byHand.Env, "XDG_CONFIG_HOME="+rig.f.agents.runners[0].ConfigDir)
			}

			printed, err := byHand.CombinedOutput()

			if oc.two {
				require.NoError(t, err, string(printed))
				assert.Contains(t, string(printed), "opencode.json", "the command reads the file")
				assert.Contains(t, string(printed), `"info": {}`, "OpenCode kept nothing of the file")
				assert.NotContains(t, string(printed), fileValue)

				return
			}

			require.Error(t, err, "OpenCode refuses the config by hand too")
			assert.Contains(t, string(printed), "↳ Expected string | undefined, got [\""+fileValue+"\"] model")
		})
	}
}

// fileValue is the text of the file that the configs read.
const fileValue = "L2024-VALUE-OF-A-FILE"

// runWithWrongConfig runs a step of the real OpenCode with settings, in which SECRET is the path of a file that holds fileValue.
func runWithWrongConfig(t *testing.T, settings string, box *model.Sandbox) (opencodeRun, *sandboxRig, openCode) {
	t.Helper()
	oc := requireOpenCode(t)

	program, err := exec.LookPath("opencode")
	require.NoError(t, err)

	rig := openCodeRig(t, program)
	secret := filepath.Join(rig.work, "key.txt")
	require.NoError(t, os.WriteFile(secret, []byte(fileValue), 0o600))

	return runOpenCodeStep(t, rig, newScriptedModel(t, nil), []byte(strings.ReplaceAll(settings, "SECRET", secret)), box), rig, oc
}
