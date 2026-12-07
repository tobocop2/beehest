package opencode

import (
	"context"
	"time"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/proc"
)

// queryTimeout bounds each call that asks OpenCode whether it holds a session: the version call and the export call.
const queryTimeout = 10 * time.Second

// HoldsBy returns the hook that asks the OpenCode program named binary, with the export command of its version, whether the login folder holds the session.
// The program is found on the PATH of env and runs with the same environment as a run of the step (agent.LoginEnv), so it reads the store that the run wrote.
// Both calls go through the Asker of the step, so a step with a sandbox asks OpenCode under the enforcer of the step and a step with none asks it as it is.
// Each call stops after queryTimeout, and no caller can choose another limit, because a zero limit would mean no limit. Exit code 0 is yes. A program that does
// not start, a version that cannot be read, a call that times out and any other exit code are no, so the start that follows a lost run begins again with the note.
func HoldsBy(binary string) func(ctx context.Context, ask agent.Asker, env map[string]string, configDir, dir, session string) bool {
	return func(ctx context.Context, ask agent.Asker, env map[string]string, configDir, dir, session string) bool {
		program, err := proc.LookPath(binary, env["PATH"])
		if err != nil {
			return false
		}

		run := ask.Runner(agent.Question{Program: program, Dir: dir, Timeout: queryTimeout, Env: agent.LoginEnv(env, Adapter{}.Profile(), configDir)})
		args, ok := exportArgs(ctx, run, session)

		return ok && run.Run(ctx, args).ExitCode == 0
	}
}

// exportArgs returns the arguments of the export command of the version that the program prints, and whether the version could be read.
func exportArgs(ctx context.Context, run proc.Runner, session string) ([]string, bool) {
	out := run.Run(ctx, []string{"--version"})
	if out.ExitCode != 0 {
		return nil, false
	}

	reaches, readable := agent.VersionReaches(out.Stdout, privateServerFrom)
	if !readable {
		return nil, false
	}

	if reaches {
		return []string{"session", "export", session, "--standalone"}, true
	}

	return []string{"export", session}, true
}
