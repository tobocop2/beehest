package opencode_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/agent/opencode"
)

func TestProfile_ConfigsNamesEachConfigFileThatOpenCodeCanRead(t *testing.T) {
	t.Parallel()

	profile := opencode.New().Profile()
	got := profile.Configs(map[string]string{"HOME": "/h"}, "/runner")

	for _, file := range []string{
		"/runner/opencode/auth.json", "/runner/opencode/opencode.json", "/h/.config/opencode/opencode.json",
		"/h/.config/opencode/opencode.jsonc", "/h/.config/opencode/config.json", "/h/.opencode/opencode.json",
	} {
		assert.Contains(t, got, file)
	}

	assert.Contains(t, profile.Configs(map[string]string{"HOME": "/h", "XDG_CONFIG_HOME": "/x"}, ""), "/x/opencode/opencode.json")
	assert.Empty(t, profile.Configs(nil, ""))
	assert.Equal(t, []string{"opencode.json", "opencode.jsonc", ".opencode/opencode.json", ".opencode/opencode.jsonc"}, profile.WorkConfigs)
}

func TestProfile_EchoKeepsOnlyTheLineThatNamesTheErrorOfAConfig(t *testing.T) {
	t.Parallel()

	echo := opencode.New().Profile().Echo

	assert.Equal(t, "--- JSONC Input ---", echo.Begin)
	assert.Equal(t, "--- End ---", echo.End)
	assert.True(t, echo.Keep.MatchString("InvalidSymbol at line 4, column 3"))
	assert.False(t, echo.Keep.MatchString("   Line 4:   oops"))
}
