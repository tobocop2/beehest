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

func TestPreflight_RefusesWhenAnOtherHookIsConfigured(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		home, work string
		refused    string
	}{
		"hook_in_the_owner_settings":      {home: hookFile, refused: "holds a hook"},
		"hook_in_the_checkout_settings":   {work: hookFile, refused: "holds a hook"},
		"hook_in_both_settings":           {home: hookFile, work: hookFile, refused: "holds a hook"},
		"disabled_list_in_the_owner_file": {home: `{"hooksConfig":{"disabled":["beehest"]}}`, refused: "disabled hooks"},
		"disabled_list_in_the_checkout":   {work: `{"hooksConfig":{"disabled":["beehest"]}}`, refused: "disabled hooks"},
		"owner_file_that_is_not_json":     {home: `{`, refused: "cannot be decoded"},
		"checkout_file_that_is_not_json":  {work: `{`, refused: "cannot be decoded"},
		"owner_file_with_a_null_payload":  {home: `null`, refused: "cannot be decoded"},
		"hooks_of_the_wrong_shape":        {home: `{"hooks":{"BeforeTool":"x"}}`, refused: "cannot be decoded"},
		"settings_with_no_hook":           {home: `{"theme":"dark"}`, work: `{"tools":{"sandbox":false}}`},
		"settings_with_an_empty_event":    {home: `{"hooks":{"BeforeTool":[]}}`},
		"settings_with_an_empty_disabled": {home: `{"hooksConfig":{"disabled":[]}}`},
		"settings_with_hooks_set_to_null": {home: `{"hooks":null}`},
		"no_settings_file":                {},
		"hooks_config_with_enabled_only":  {work: `{"hooksConfig":{"enabled":true}}`},
		"line_comment_before_a_hook":      {home: "// note\n" + hookFile, refused: "holds a hook"},
		"block_comment_inside_a_file":     {home: `{/* note */"hooks":{"BeforeTool":[{}]}}`, refused: "holds a hook"},
		"comment_after_the_last_value":    {home: `{"theme":"dark"} // end`},
		"unterminated_block_comment":      {home: `{"theme":"dark"} /* open`, refused: "cannot be decoded"},
		"slashes_inside_strings":          {home: `{"url":"http://x","q":"a\"//b"}`},
		"unterminated_string":             {home: `{"theme":"dark`, refused: "cannot be decoded"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			home, work := t.TempDir(), t.TempDir()
			writeSettings(t, home, tc.home)
			writeSettings(t, work, tc.work)

			problem := gemini.New().Profile().Preflight(home, work)

			if tc.refused == "" {
				assert.Empty(t, problem)

				return
			}

			assert.Contains(t, problem, tc.refused)
			assert.Contains(t, problem, filepath.Join(".gemini", "settings.json"), "the refusal names the settings file")
		})
	}
}

func TestPreflight_TheRefusalNamesTheFileOfTheFolderThatHoldsTheHook(t *testing.T) {
	t.Parallel()

	home, work := t.TempDir(), t.TempDir()
	writeSettings(t, work, hookFile)

	problem := gemini.New().Profile().Preflight(home, work)

	assert.Contains(t, problem, filepath.Join(work, ".gemini", "settings.json"))
	assert.NotContains(t, problem, home)
}

func TestPreflight_ASettingsPathThatIsAFolderCannotBeRead(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".gemini", "settings.json"), 0o750))

	problem := gemini.New().Profile().Preflight(home, t.TempDir())

	assert.Contains(t, problem, "cannot be read")
}
