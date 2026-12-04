package codex_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent/codex"
)

func TestPreflight_RefusesAConfigFolderWhoseHooksFileHoldsAHookOrCannotBeRead(t *testing.T) {
	t.Parallel()

	const handler = `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"x"}]}]}}`

	cases := map[string]struct {
		content string // "" with dir set to true writes a folder in place of the file
		folder  bool
		refused string
	}{
		"holds_a_handler":                {content: handler, refused: "holds a hook that beehest did not write"},
		"holds_a_handler_of_a_later_one": {content: `{"hooks":{"A":[{"hooks":[]}],"B":[{"hooks":[{"type":"command"}]}]}}`, refused: "holds a hook"},
		"is_not_json":                    {content: "not json", refused: "cannot be decoded"},
		"is_null":                        {content: "null", refused: "cannot be decoded"},
		"is_empty":                       {content: "", refused: "cannot be decoded"},
		"is_a_folder":                    {folder: true, refused: "cannot be read"},
		"has_an_event_with_no_group":     {content: `{"hooks":{"PreToolUse":[]}}`},
		"has_a_group_with_no_handler":    {content: `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[]}]}}`, refused: "holds a hook"},
		"case_variant_of_group_hooks":    {content: `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"x"}],"hooKs":[]}]}}`, refused: "holds a hook"},
		"capitals_null_group_hooks":      {content: `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"x"}],"HOOKS":null}]}}`, refused: "holds a hook"},
		"case_variant_of_top_hooks":      {content: `{"HOOKS":{"PreToolUse":[{"hooks":[{"type":"command","command":"x"}]}]}}`, refused: "holds a hook"},
		"has_no_hooks":                   {content: `{"hooks":{}}`},
		"has_no_hooks_key":               {content: `{}`},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			path := filepath.Join(dir, "hooks.json")

			if c.folder {
				require.NoError(t, os.Mkdir(path, 0o700))
			} else {
				require.NoError(t, os.WriteFile(path, []byte(c.content), 0o600))
			}

			got := codex.New().Profile().Preflight(dir, t.TempDir())

			if c.refused == "" {
				assert.Empty(t, got)

				return
			}

			assert.Contains(t, got, path)
			assert.Contains(t, got, c.refused)
		})
	}
}

func TestPreflight_IgnoresAHooksFileInTheWorkFolder(t *testing.T) {
	t.Parallel()

	const handler = `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"x"}]}]}}`

	work := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(work, "hooks.json"), []byte(handler), 0o600))

	assert.Empty(t, codex.New().Profile().Preflight(t.TempDir(), work), "Codex reads its hooks from the config folder only")
}

func TestPreflight_StartsWhenTheConfigFolderHasNoHooksFile(t *testing.T) {
	t.Parallel()

	assert.Empty(t, codex.New().Profile().Preflight(t.TempDir(), t.TempDir()))
}
