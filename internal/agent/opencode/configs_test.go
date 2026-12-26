package opencode_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/agent/opencode"
)

func TestProfile_ConfigsNamesEachConfigFileThatOpenCodeCanRead(t *testing.T) {
	t.Parallel()

	configs := opencode.New().Profile().Configs
	got := configs(map[string]string{"HOME": "/h"}, "/runner", "/work")

	for _, file := range []string{
		"/runner/opencode/auth.json", "/runner/opencode/opencode.json", "/h/.config/opencode/opencode.json", "/h/.config/opencode/opencode.jsonc",
		"/h/.config/opencode/config.json", "/h/.opencode/opencode.json", "/work/opencode.json", "/work/.opencode/opencode.json",
	} {
		assert.Contains(t, got, file)
	}

	assert.Contains(t, configs(map[string]string{"HOME": "/h", "XDG_CONFIG_HOME": "/x"}, "", ""), "/x/opencode/opencode.json")
	assert.Empty(t, configs(nil, "", ""))
}
