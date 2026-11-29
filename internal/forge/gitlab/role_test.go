package gitlab_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge/gitlab"
)

func TestRoleRunner_AChildGetsTheRoleTokenTheHostAnEmptyConfigFolderAndNoVariableOfTheEngine(t *testing.T) {
	t.Setenv("GITLAB_TOKEN", "owner-token")
	t.Setenv("SSH_AUTH_SOCK", "/owner/agent")

	runner := gitlab.RoleRunner("role-token", "gitlab.example.com", "/cfg", map[string]string{"PATH": "/usr/bin:/bin", "HOME": "/owner/home"})
	runner.Binary = "env"

	done := runner.Run(t.Context(), nil)
	lines := strings.Split(strings.TrimSpace(done.Stdout), "\n")

	require.Zero(t, done.ExitCode)
	require.Contains(t, lines, "GITLAB_TOKEN=role-token")
	require.Contains(t, lines, "GITLAB_HOST=gitlab.example.com")
	require.Contains(t, lines, "GLAB_CONFIG_DIR=/cfg")
	require.Contains(t, lines, "NO_PROMPT=1")
	require.NotContains(t, done.Stdout, "owner-")
	require.NotContains(t, done.Stdout, "SSH_AUTH_SOCK")
	require.NotContains(t, done.Stdout, "HOME=")
}
