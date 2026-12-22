package agent_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/agent"
)

func TestShellEnv_HoldsTheAllowlistAndTheGitVariablesOfASandboxedRun(t *testing.T) {
	t.Parallel()

	base := map[string]string{"PATH": "/bin", "HTTPS_PROXY": "http://proxy", "SSH_AUTH_SOCK": "/tmp/agent.sock", "GIT_CONFIG_GLOBAL": "/home/me/.gitconfig"}

	env := agent.ShellEnv(base, agent.SandboxPlan{})

	assert.Equal(t, "/bin", env["PATH"])
	assert.Equal(t, "/dev/null", env["GIT_CONFIG_GLOBAL"])
	assert.Equal(t, "1", env["GIT_CONFIG_NOSYSTEM"])
	assert.NotContains(t, env, "HTTPS_PROXY")
	assert.NotContains(t, env, "SSH_AUTH_SOCK")
}
