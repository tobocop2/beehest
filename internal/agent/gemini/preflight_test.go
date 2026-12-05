package gemini_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent/gemini"
)

const hookFile = `{"hooks":{"BeforeTool":[{"matcher":".*","hooks":[{"type":"command","command":"x"}]}]}}`

// writeSettings writes content as the settings file under dir, or no file for empty content.
func writeSettings(t *testing.T, dir, content string) {
	t.Helper()

	if content == "" {
		return
	}

	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".gemini"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".gemini", "settings.json"), []byte(content), 0o600))
}

func TestPreflight_RefusesAWorkFolderWhoseSettingsHoldAHookOrTouchHooksConfig(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		work    string
		refused string
	}{
		"hook_in_the_checkout_settings":   {work: hookFile, refused: "holds a hook"},
		"hooks_turned_off":                {work: `{"hooksConfig":{"enabled":false}}`, refused: "sets hooksConfig"},
		"hooks_turned_on":                 {work: `{"hooksConfig":{"enabled":true}}`, refused: "sets hooksConfig"},
		"disabled_list":                   {work: `{"hooksConfig":{"disabled":["beehest"]}}`, refused: "sets hooksConfig"},
		"empty_hooks_config":              {work: `{"hooksConfig":{}}`, refused: "sets hooksConfig"},
		"hooks_config_next_to_a_theme":    {work: `{"theme":"dark","hooksConfig":{"enabled":false}}`, refused: "sets hooksConfig"},
		"checkout_file_that_is_not_json":  {work: `{`, refused: "cannot be decoded"},
		"checkout_file_with_null_payload": {work: `null`, refused: "cannot be decoded"},
		"hooks_of_the_wrong_shape":        {work: `{"hooks":{"BeforeTool":"x"}}`, refused: "cannot be decoded"},
		"line_comment_before_a_hook":      {work: "// note\n" + hookFile, refused: "holds a hook"},
		"block_comment_inside_a_file":     {work: `{/* note */"hooks":{"BeforeTool":[{}]}}`, refused: "holds a hook"},
		"comment_around_hooks_config":     {work: `{/* off */"hooksConfig":{"enabled":false}}`, refused: "sets hooksConfig"},
		"unterminated_block_comment":      {work: `{"theme":"dark"} /* open`, refused: "cannot be decoded"},
		"unterminated_string":             {work: `{"theme":"dark`, refused: "cannot be decoded"},
		"settings_with_no_hook":           {work: `{"tools":{"sandbox":false}}`},
		"settings_with_an_empty_event":    {work: `{"hooks":{"BeforeTool":[]}}`},
		"settings_with_hooks_set_to_null": {work: `{"hooks":null}`},
		"no_settings_file":                {},
		"comment_after_the_last_value":    {work: `{"theme":"dark"} // end`},
		"slashes_inside_strings":          {work: `{"url":"http://x","q":"a\"//b"}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			work := t.TempDir()
			writeSettings(t, work, tc.work)

			problem := gemini.New().Profile().Preflight(t.TempDir(), work)

			if tc.refused == "" {
				assert.Empty(t, problem)

				return
			}

			assert.Contains(t, problem, tc.refused)
			assert.Contains(t, problem, filepath.Join(work, ".gemini", "settings.json"), "the refusal names the settings file of the work folder")
		})
	}
}

func TestPreflight_TheSettingsOfTheOwnerConfigHomeAreNotReadBecauseAGuardedRunHasItsOwnConfigFolder(t *testing.T) {
	t.Parallel()

	for name, content := range map[string]string{
		"a_hook":                 hookFile,
		"hooks_turned_off":       `{"hooksConfig":{"enabled":false}}`,
		"a_file_that_is_no_json": `{`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			home := t.TempDir()
			writeSettings(t, home, content)

			assert.Empty(t, gemini.New().Profile().Preflight(home, t.TempDir()))
		})
	}
}

func TestPreflight_ASettingsPathThatIsAFolderCannotBeRead(t *testing.T) {
	t.Parallel()

	work := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(work, ".gemini", "settings.json"), 0o750))

	problem := gemini.New().Profile().Preflight(t.TempDir(), work)

	assert.Contains(t, problem, "cannot be read")
}
