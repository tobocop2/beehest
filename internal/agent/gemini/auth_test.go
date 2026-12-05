package gemini_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/gemini"
)

// carried runs the CarryLogin of the profile over the launch of a guard and the shared folder, and returns the settings text of the launch after it, with the reason that the run does not start.
func carried(t *testing.T, shared string) (string, string, agent.Launch) {
	t.Helper()

	launch := gemini.New().Guard("beehest check command --agent gemini", t.TempDir(), nil, nil)

	files, problem := gemini.New().Profile().CarryLogin(shared, launch.LoginFiles)

	return files[launchSettingsPath], problem, launch
}

func TestCarryLogin_TheAuthTypeOfTheOwnerReachesTheSettingsOfTheGuard(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		owner string
		want  string
	}{
		"oauth":                  {owner: `{"security":{"auth":{"selectedType":"oauth-personal"}}}`, want: "oauth-personal"},
		"api_key":                {owner: `{"security":{"auth":{"selectedType":"gemini-api-key"}}}`, want: "gemini-api-key"},
		"comments_in_the_file":   {owner: "// owner\n" + `{/* x */"security":{"auth":{"selectedType":"vertex-ai"}}}`, want: "vertex-ai"},
		"next_to_other_settings": {owner: `{"theme":"dark","security":{"auth":{"selectedType":"oauth-personal","enforcedType":"x"}},"hooksConfig":{"enabled":false}}`, want: "oauth-personal"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			shared := t.TempDir()
			writeSettings(t, shared, tc.owner)

			text, problem, launch := carried(t, shared)

			require.Empty(t, problem)

			var got struct {
				Security struct {
					Auth map[string]string `json:"auth"`
				} `json:"security"`
				HooksConfig struct {
					Enabled bool `json:"enabled"`
				} `json:"hooksConfig"`
				Theme string `json:"theme"`
			}

			require.NoError(t, json.Unmarshal([]byte(text), &got))
			assert.Equal(t, map[string]string{"selectedType": tc.want}, got.Security.Auth, "only the selected type is carried: not the enforced type")
			assert.True(t, got.HooksConfig.Enabled, "the hooks of the guard stay on, whatever the owner file says")
			assert.Empty(t, got.Theme, "no other setting of the owner is carried")
			assert.Equal(t, hookOf(t, launch), hookOfText(t, text), "the hook of the guard is the same")
		})
	}
}

func TestCarryLogin_ASharedFolderThatNamesNoAuthTypeLeavesTheSettingsOfTheGuardAsTheyAre(t *testing.T) {
	t.Parallel()

	for name, owner := range map[string]string{
		"no_file":                "",
		"no_security":            `{"theme":"dark"}`,
		"security_with_no_auth":  `{"security":{}}`,
		"auth_with_no_type":      `{"security":{"auth":{"enforcedType":"x"}}}`,
		"a_type_that_is_empty":   `{"security":{"auth":{"selectedType":""}}}`,
		"hook_only_in_the_owner": hookFile,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			shared := t.TempDir()
			writeSettings(t, shared, owner)

			text, problem, launch := carried(t, shared)

			assert.Empty(t, problem)
			assert.Equal(t, launch.LoginFiles[launchSettingsPath], text)
		})
	}
}

func TestCarryLogin_ARunnerWithNoConfigFolderOrALaunchWithNoSettingsFileCarriesNothing(t *testing.T) {
	t.Parallel()

	text, problem, launch := carried(t, "")

	assert.Empty(t, problem)
	assert.Equal(t, launch.LoginFiles[launchSettingsPath], text)

	shared := t.TempDir()
	writeSettings(t, shared, `{"security":{"auth":{"selectedType":"oauth-personal"}}}`)

	files, problem := gemini.New().Profile().CarryLogin(shared, map[string]string{"other": "x"})

	assert.Empty(t, problem)
	assert.Equal(t, map[string]string{"other": "x"}, files)
}

func TestCarryLogin_AnOwnerFileThatCannotBeReadOrDecodedStopsTheStepAndNamesTheFile(t *testing.T) {
	t.Parallel()

	unreadable := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(unreadable, ".gemini", "settings.json"), 0o750))

	notJSON := t.TempDir()
	writeSettings(t, notJSON, `{`)

	wrongShape := t.TempDir()
	writeSettings(t, wrongShape, `{"security":"none"}`)

	for name, tc := range map[string]struct{ shared, why string }{
		"a_folder_in_place_of_the_file":     {shared: unreadable, why: "cannot be read"},
		"a_file_that_is_not_json":           {shared: notJSON, why: "cannot be decoded"},
		"json_whose_security_is_not_an_obj": {shared: wrongShape, why: "cannot be decoded"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, problem, _ := carried(t, tc.shared)

			assert.Contains(t, problem, tc.why)
			assert.Contains(t, problem, filepath.Join(tc.shared, ".gemini", "settings.json"))
		})
	}
}

// hookOfText returns the command of the one BeforeTool hook in a settings text.
func hookOfText(t *testing.T, text string) string {
	t.Helper()

	return hookOf(t, agent.Launch{LoginFiles: map[string]string{launchSettingsPath: text}})
}

func TestCarryLogin_ALaunchSettingsTextThatIsNotJSONStopsTheStepAndSaysSo(t *testing.T) {
	t.Parallel()

	shared := t.TempDir()
	writeSettings(t, shared, `{"security":{"auth":{"selectedType":"vertex-ai"}}}`)

	files := map[string]string{launchSettingsPath: "not json"}

	got, problem := gemini.New().Profile().CarryLogin(shared, files)

	assert.Contains(t, problem, "cannot be decoded")
	assert.Equal(t, files, got, "the files stay as they were")
}

func TestCarryLogin_TheCarriedTextIsTheTextOfTheGuardWithOnlyTheSecurityPartAdded(t *testing.T) {
	t.Parallel()

	shared := t.TempDir()
	writeSettings(t, shared, `{"security":{"auth":{"selectedType":"vertex-ai"}}}`)

	launch := gemini.New().Guard("beehest check command --agent gemini", t.TempDir(), nil, nil)
	before := launch.LoginFiles[launchSettingsPath]
	require.Equal(t, byte('}'), before[len(before)-1])

	text, problem, _ := carried(t, shared)

	require.Empty(t, problem)
	assert.Equal(t, before[:len(before)-1]+`,"security":{"auth":{"selectedType":"vertex-ai"}}}`, text)
}
