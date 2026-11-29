package gitlab

import (
	"github.com/tobocop2/beehest/internal/credential"
	"github.com/tobocop2/beehest/internal/proc"
)

// RoleRunner returns a runner for glab that runs as the holder of token on host. Its environment is the network names of base and four variables: GITLAB_TOKEN, GITLAB_HOST,
// an own GLAB_CONFIG_DIR (configDir, an empty folder that the caller made) and NO_PROMPT=1. No other variable of the engine reaches glab, so it never reads the login of the owner.
func RoleRunner(token, host, configDir string, base map[string]string) proc.ExecRunner {
	runner := proc.NewExecRunner(Tool, "")
	runner.Only = credential.RoleEnv(base, "GITLAB_TOKEN="+token, "GITLAB_HOST="+host, "GLAB_CONFIG_DIR="+configDir, "NO_PROMPT=1")

	return runner
}
