package config_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
)

func TestConfig_CleanupCommandRefusals(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ text, words string }{
		"empty":        {clusterProject + ", host = " + sshCall(`, cleanup_command = ""`), "`host.cleanup_command` must not be empty"},
		"only spaces":  {clusterProject + ", host = " + sshCall(`, cleanup_command = " \n "`), "`host.cleanup_command` must not be empty"},
		"not a text":   {clusterProject + ", host = " + sshCall(`, cleanup_command = 3`), `for parameter "cleanup_command": got int, want string`},
		"slurm":        {clusterProject + `, host = host(provider = "slurm", disk_floor_gb = 50, cleanup_command = "x")`, "`host.cleanup_command` is not allowed for provider \"slurm\": only the providers ssh take it. Remove the key."},
		"skypilot":     {clusterProject + ", host = " + hostCall(`, cleanup_command = "x"`), "`host.cleanup_command` is not allowed for provider \"skypilot\": only the providers ssh take it. Remove the key."},
		"empty, slurm": {clusterProject + `, host = host(provider = "slurm", disk_floor_gb = 50, cleanup_command = "")`, "`host.cleanup_command` is not allowed for provider \"slurm\""},
		"local":        {hostProject + `,build_host = "local", host = host(disk_floor_gb = 50, cleanup_command = "x")`, "`host.cleanup_command` is not allowed for the build host \"local\""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, problems := loadProjectText(t, call(test.text))

			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], config.ErrRefused)
			require.ErrorContains(t, problems[0], test.words)
		})
	}
}

func TestConfig_ACleanupCommandReachesTheHostAsItIsWrittenAndNoKeyMeansNone(t *testing.T) {
	t.Parallel()

	project, problems := loadProjectText(t, call(clusterProject+", host = "+sshCall(`, cleanup_command = "go clean -cache; echo \"$HOME\""`)))
	require.Empty(t, problems)
	require.Equal(t, `go clean -cache; echo "$HOME"`, project.Host.CleanupCommand)

	project, problems = loadProjectText(t, call(clusterProject+", host = "+sshCall("")))
	require.Empty(t, problems)
	require.Empty(t, project.Host.CleanupCommand)
}
