package codex_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/agent/codex"
)

func TestModelServer_PointsCodexAtTheServerAndKeepsTheKeyOutOfTheArguments(t *testing.T) {
	t.Parallel()

	server := codex.New().Profile().ModelServer

	args, env := server("http://127.0.0.1:4000/v1", "MODEL_SERVER_KEY", "the-key-value")

	assert.Equal(t, `-c model_provider="beehest" -c model_providers.beehest.name="beehest" -c model_providers.beehest.base_url="http://127.0.0.1:4000/v1"`+
		` -c model_providers.beehest.wire_api="responses" -c model_providers.beehest.env_key="MODEL_SERVER_KEY"`, strings.Join(args, " "))
	assert.Equal(t, map[string]string{"MODEL_SERVER_KEY": "the-key-value"}, env)

	args, env = server("http://127.0.0.1:4000/v1", "", "")

	assert.NotContains(t, strings.Join(args, " "), "env_key")
	assert.Empty(t, env)
}
