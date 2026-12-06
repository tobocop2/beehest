package program

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

var (
	// ErrUnknownProject is the error of a project that the config does not hold.
	ErrUnknownProject = errors.New("the config has no project of this name")
	// ErrNoNoneHost is the error of a project that declares no build host with credentials = "none".
	ErrNoNoneHost = errors.New(`the project declares no build host with credentials = "none"`)
)

// Wiring is what New needs of the engine.
type Wiring struct {
	Trees Trees
	// Repos is the folder of the clones of the projects. Repository tells whether a project has a git repository.
	Repos      string
	Repository func(project string) bool
	// Disk is the disk floor that a program on this machine meets before it starts.
	Disk    func(ctx context.Context, project string) error
	Sandbox Sandbox
	// Host builds the host that the build host of a project names.
	Host func(project model.Project) (host.Host, error)
	// Scope starts a test scope on first use of a command step when agents.reap_leftovers is on. Nil means the probe of the proc package.
	Scope func(ctx context.Context) error
}

// New runs command steps in the worktree of the item, or on the host of the project.
func New(cfg config.Config, wiring Wiring) Programs {
	reaping := sync.OnceValue(func() bool { return reapAvailable(cfg.Agents.ReapLeftovers, wiring.Scope) })

	return Programs{
		Trees:   wiring.Trees,
		Disk:    wiring.Disk,
		Sandbox: wiring.Sandbox,

		Local: LocalRunner(wiring.Repository, gitexec.NewRepositories(wiring.Repos)),

		Exec: func(spec proc.ExecRunner) proc.Runner {
			spec.Reap = reaping()

			return spec
		},

		Hosts: func(project, cluster string) (host.Host, error) {
			return BuildHostOf(cfg, wiring.Host, project, cluster)
		},

		Declared: func(project, cluster string) (string, error) { return DeclaredHostOf(cfg, project, cluster) },
	}
}

// reapAvailable tells whether a command step stops its leftovers: the setting is on and a systemd user scope starts.
// A host where no scope starts keeps the kill of the process group and logs one warning, so that an upgrade does not stop a step that ran before.
func reapAvailable(enabled bool, probe func(context.Context) error) bool {
	if !enabled {
		return false
	}

	if probe == nil {
		probe = proc.ProbeScope
	}

	if err := probe(context.Background()); err != nil {
		slog.Warn("agents.reap_leftovers is on, but no systemd user scope starts, so command steps keep the kill of the process group only", "cause", err)

		return false
	}

	return true
}

// LocalRunner returns the runner of a program of a project with the environment of the process. A git call runs with the hooks of the repository off,
// with the git of the project (see worktree.GitOf), and it is local (see gitexec).
func LocalRunner(repository func(project string) bool, found gitexec.Repositories) func(project, binary, dir string, timeout time.Duration) proc.Runner {
	return func(project, binary, dir string, timeout time.Duration) proc.Runner {
		if gitexec.IsGit(binary) {
			return worktree.GitOf(repository, project, found).Runner(dir, timeout)
		}

		return proc.ExecRunner{Binary: binary, Dir: dir, Timeout: timeout}
	}
}

// BuildHostOf builds the host of the cluster that a run chose for the project. The adapter gets the project with that cluster as its build host.
func BuildHostOf(cfg config.Config, build func(model.Project) (host.Host, error), project, cluster string) (host.Host, error) { //nolint:ireturn // the host contract
	found, ok := cfg.Projects[project]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownProject, project)
	}

	if found.Host == nil {
		return nil, ErrNoHost
	}

	chosen, err := found.HostFor(cluster)
	if err != nil {
		return nil, err
	}

	found.BuildHost = chosen

	return build(found.Project)
}

// NoneHostsOf checks that a project declares its build host credentials = "none" and that every cluster of the project passes the credential check.
// A project with no host block, or with a host that does not declare the key, is refused without a check.
func NoneHostsOf(cfg config.Config, check func(ctx context.Context, project model.Project) error) func(ctx context.Context, project string) error {
	return func(ctx context.Context, project string) error {
		found, ok := cfg.Projects[project]
		if !ok {
			return fmt.Errorf("%w: %q", ErrUnknownProject, project)
		}

		if found.Host == nil || found.Host.Credentials != model.HostCredentialsNone {
			return ErrNoNoneHost
		}

		return check(ctx, found.Project)
	}
}

// DeclaredHostOf gives the cluster a run chose for the project, or refuses a cluster that the project file does not declare.
func DeclaredHostOf(cfg config.Config, project, cluster string) (string, error) {
	found, ok := cfg.Projects[project]
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrUnknownProject, project)
	}

	return found.HostFor(cluster)
}
