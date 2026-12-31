package main

import (
	"context"
	"maps"
	"os"
	"path/filepath"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/merge"
)

// The round scripts run examples/remediation in the real engine, over the stand-in forge of the swarm scripts.
// The project file of a round script names a build host and holds a host block, as the project of a real round does. No script has a machine to build on, so the engine builds on this machine:
// it gets the config with the project built locally. The slot classes of the host block stay, and the programs that name the host answer from the file mutations, as in the other scripts.

// roundCommands runs a program that names no host as it is, and answers a program that names a host (the mutation run) from the file mutations of the script.
type roundCommands struct {
	programs interface {
		Run(ctx context.Context, request flow.CommandRequest) (flow.CommandOutput, error)
	}
	answers e2eCommands
}

// HostJobs gives no runner: the script answers a call with a host from its file, in one call of Run.
func (roundCommands) HostJobs() flow.HostJobRunner { return nil }

func (c roundCommands) Run(ctx context.Context, request flow.CommandRequest) (flow.CommandOutput, error) {
	if request.Host == "" {
		return c.programs.Run(ctx, request)
	}

	return c.answers.Run(ctx, request)
}

// builtLocally is the config with every project built on this machine.
func builtLocally(cfg config.Config) config.Config {
	local := cfg
	local.Projects = maps.Clone(cfg.Projects)

	for name, project := range local.Projects {
		project.BuildHost, project.BuildHosts, project.Host = config.LocalHost, nil, nil
		local.Projects[name] = project
	}

	return local
}

// unruledRounds is the round writer of a script whose base lacks a merge rule. It refuses as the writer of a project with credentials does.
type unruledRounds struct{ roundWrites }

func (unruledRounds) BaseRules(ctx context.Context, _, base, again string) error {
	return merge.RefuseBase(ctx, nil, base, "github", again)
}

// e2eRound is the beehestround command of the scripts. With the file rules-missing in the folder of the script, the base of a round has no merge rule.
func e2eRound() {
	e2eStandIn(builtLocally, func(cfg config.Config, deps flow.Deps) flow.Deps {
		dir := config.ProcessEnv()[e2eDirVariable]
		deps.Commands = roundCommands{programs: deps.Commands, answers: e2eCommands{dir: dir}}
		deps.Slots = slotsOf(cfg.Projects)

		if _, err := os.Stat(filepath.Join(dir, "rules-missing")); err == nil {
			deps.Rounds = unruledRounds{}
		}

		return deps
	})
}
