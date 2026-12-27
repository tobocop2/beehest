package agent

import (
	"fmt"
	"maps"
	"os"
	"slices"

	"github.com/tobocop2/beehest/internal/model"
)

// modelServerProblem says why the run cannot call the model server of its runner, or returns "" when it can or the runner names none. The note never holds the key.
func modelServerProblem(spec Spec, p Profile) string {
	if spec.Runner.BaseURL != "" && p.ModelServer == nil {
		return fmt.Sprintf("%s takes no address of a model server, so the run does not start. Remove base_url from runner %s.", p.Binary, spec.Runner.Name)
	}

	if name := spec.Runner.APIKeyEnv; name != "" && len(spec.Env[name]) < MinSecretLen {
		return fmt.Sprintf("runner %s takes the key of its model server from the variable %s, which is not set or is shorter than %d characters, so the run does not start. Set it in the environment of beehest.",
			spec.Runner.Name, name, MinSecretLen)
	}

	return ""
}

// ServerSettingsProblem says why a step of the runner with no sandbox does not start with the settings of the CLI in folder, or returns "" when it can or
// the runner names no model server. A folder that is no folder gets "": the start of the step refuses it.
func ServerSettingsProblem(p Profile, runner model.Runner, folder string) string {
	if runner.BaseURL == "" || p.ServerSettings == nil {
		return ""
	}

	if info, err := os.Stat(folder); err != nil || !info.IsDir() {
		return ""
	}

	problem := p.ServerSettings(folder)
	if problem == "" {
		return ""
	}

	return fmt.Sprintf("runner %s: a step with no sandbox does not start. %s", runner.Name, problem)
}

// atModelServer adds to the launch what makes the CLI call the model server of the runner.
func atModelServer(spec Spec, launch Launch) Launch {
	server := spec.Adapter.Profile().ModelServer
	if spec.Runner.BaseURL == "" || server == nil {
		return launch
	}

	args, env := server(spec.Runner.BaseURL, spec.Runner.APIKeyEnv, spec.Env[spec.Runner.APIKeyEnv])
	launch.Args = slices.Concat(launch.Args, args)

	// The variables of the server win over those of the launch.
	merged := map[string]string{}
	maps.Copy(merged, launch.Env)
	maps.Copy(merged, env)
	launch.Env = merged

	return launch
}

// withModelServer opens the port of the model server of the runner to a confined run when the server is on this machine, and makes the CLI call it itself,
// not through the proxy. Any other server changes nothing: the step names its host in its network list.
func withModelServer(c confinement, base string) confinement {
	u, err := model.ParseBaseURL(base)
	if err != nil || !model.LoopbackHost(u.Hostname()) {
		return c
	}

	// ParseBaseURL refused each port that is no number, so portOf does not fail here.
	if port, err := portOf(u); err == nil {
		c.plan.Loopback = append(slices.Clone(c.plan.Loopback), port)
		c.plan.Direct = []string{u.Hostname()}
	}

	return c
}
