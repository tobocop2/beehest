package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// fallbackShell is the shell of a run whose SHELL is not one that an agent CLI starts.
const fallbackShell = "sh"

// AskShell runs a script the way the CLI of a run that the runner confines (Profile.Confine) starts a command: with its shell, in the folder of the spec, under
// the enforcer, the read paths and the environment of the run. It has no token, no network and no write path but a run folder of its own, as each question
// of AskerOf. A script that could not start has the SetupErr of the result set.
func AskShell(ctx context.Context, spec Spec, script string, limit time.Duration) model.CommandResult {
	p := spec.Adapter.Profile()

	runDir, err := os.MkdirTemp("", queryDirPrefix) // mode 0700
	if err != nil {
		return unstarted(err)
	}

	defer os.RemoveAll(runDir)

	spec = askedIn(spec, runDir)
	launch := launchOf(spec, runDir)

	words, problem := commandWords(launch.Prefix, spec.Env["PATH"], p.Binary)
	if problem != "" {
		return unstarted(errors.New(problem))
	}

	c, _ := confinedBy(spec, p, words[0], runDir)
	env := envFor(spec, p, launch.Env, loginOf(spec, p))

	return askConfined(ctx, c, runDir, Question{Program: shellOf(p, spec.Env["SHELL"]), Args: []string{"-c", script}, Dir: spec.Dir, Env: env, Timeout: limit})
}

// askedIn returns the spec for a question in the run folder runDir: its plan has that folder as the temporary one, and it has no token.
func askedIn(spec Spec, runDir string) Spec {
	box := *spec.Sandbox
	box.Temp = runDir
	spec.Sandbox, spec.Token = &box, ""

	return spec
}

func unstarted(err error) model.CommandResult {
	return model.CommandResult{ExitCode: proc.ExitCapFailed, SetupErr: err}
}

// shellOf returns the shell that the CLI starts commands with: the one of the profile, else the SHELL of the owner when a CLI starts it.
func shellOf(p Profile, owner string) string {
	switch {
	case p.Shell != "":
		return p.Shell
	case slices.Contains([]string{"bash", "zsh", "sh"}, filepath.Base(owner)):
		return owner
	}

	return fallbackShell
}
