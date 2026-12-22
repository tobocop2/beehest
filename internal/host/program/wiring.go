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
	// Checkout makes the checkout of a request that names a commit (see Programs).
	Checkout func(ctx context.Context, project, item, dir, at string) (string, func(), error)
	// Clone returns the folder and the command line of a host job that runs line at the commit at. The project has the cluster of the job as its build host (see Programs).
	Clone func(ctx context.Context, h host.Host, project model.Project, at, line string) (folder, command string, err error)
	// JobEnv is the whole environment of a command or a program gate that runs as a host job on this machine.
	JobEnv []string
	// Host builds the host that the build host of a project names.
	Host func(project model.Project) (host.Host, error)
	// Scope starts a test scope on first use of a command step when agents.reap_leftovers is on. Nil means the probe of the proc package.
	Scope func() error
	// Log returns the logger for the warning of a host with no user scope. Nil means no warning is written.
	Log func() *slog.Logger
}

// New runs command steps in the worktree of the item, or on the host of the project.
func New(cfg config.Config, wiring Wiring) Programs {
	return Programs{
		Trees:   wiring.Trees,
		Disk:    wiring.Disk,
		Sandbox: wiring.Sandbox,

		Checkout: wiring.Checkout,
		Clone:    cloneOf(cfg, wiring),
		Local:    LocalRunner(wiring.Repository, gitexec.NewRepositories(wiring.Repos)),

		Exec: reaperOf(cfg.Agents.ReapLeftovers, wiring),

		Hosts: func(project, cluster string) (host.Host, error) {
			return BuildHostOf(cfg, wiring.Host, project, cluster)
		},

		Declared: func(project, cluster string) (string, error) { return DeclaredHostOf(cfg, project, cluster) },

		Here:   func(project, cluster string) (time.Duration, bool, error) { return HereOf(cfg, project, cluster) },
		JobEnv: wiring.JobEnv,
	}
}

// cloneOf returns the Clone function of the programs: it gives the wiring the project as a run on the cluster sees it. It is nil for a wiring with no Clone.
func cloneOf(cfg config.Config, wiring Wiring) func(ctx context.Context, h host.Host, project, cluster, at, line string) (string, string, error) {
	if wiring.Clone == nil {
		return nil
	}

	return func(ctx context.Context, h host.Host, project, cluster, at, line string) (folder, command string, err error) {
		on, err := OnCluster(cfg.Projects[project].Project, cluster)
		if err != nil {
			return "", "", err
		}

		return wiring.Clone(ctx, h, on, at, line)
	}
}

// reaperOf returns the Exec function of the programs: a command step stops its leftovers when the setting is on and a systemd user scope starts.
// A host where no scope starts keeps the kill of the process group and logs one warning, so that an upgrade does not stop a step that ran before.
// The first step tests the scope, and the answer holds for the process.
func reaperOf(enabled bool, wiring Wiring) func(proc.ExecRunner) proc.Runner {
	reaping := sync.OnceValue(func() bool { return enabled && scopeStarts(wiring) })

	return func(spec proc.ExecRunner) proc.Runner {
		spec.Reap = reaping()

		return spec
	}
}

// scopeStarts tells whether a systemd user scope starts, and logs the warning when it does not.
func scopeStarts(wiring Wiring) bool {
	probe := wiring.Scope
	if probe == nil {
		probe = proc.ProbeScope
	}

	err := probe()
	if err != nil && wiring.Log != nil {
		wiring.Log().Warn("agents.reap_leftovers is on, but no systemd user scope starts, so command steps keep the kill of the process group only", "cause", err)
	}

	return err == nil
}

// LocalRunner returns the runner of a program of a project with the environment of the process. A git call runs with the hooks of the repository off,
// with the git of the project (see worktree.GitOf), and it is local (see gitexec).
func LocalRunner(repository func(project string) bool, found gitexec.Repositories) func(project, binary, dir string, timeout time.Duration) proc.Runner {
	return func(project, binary, dir string, timeout time.Duration) proc.Runner {
		if gitexec.IsGit(binary) {
			return worktree.GitOf(repository, project, found).Runner(dir, timeout)
		}

		return proc.ExecRunner{Binary: binary, Dir: dir, Timeout: timeout, Job: true}
	}
}

// BuildHostOf builds the host of the cluster that a run chose for the project. The adapter gets the project with that cluster as its build host
// and the block of that cluster as its host block. A project with no block, and a run on "local", have no host.
func BuildHostOf(cfg config.Config, build func(model.Project) (host.Host, error), project, cluster string) (host.Host, error) { //nolint:ireturn // the host contract
	found, ok := cfg.Projects[project]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownProject, project)
	}

	on, err := OnCluster(found.Project, cluster)
	if err != nil {
		return nil, err
	}

	return build(on)
}

// OnCluster is the project as a run on the cluster sees it (see model.Project.On). An empty cluster gives the default of the project.
// A project with no host block, and a run on "local", give ErrNoHost. A cluster that the project does not declare is refused.
func OnCluster(project model.Project, cluster string) (model.Project, error) {
	if len(project.HostedClusters()) == 0 {
		return model.Project{}, ErrNoHost
	}

	chosen, err := project.HostFor(cluster)
	if err != nil {
		return model.Project{}, err
	}

	on := project.On(chosen)
	if on.Host == nil || on.Host.Local {
		return model.Project{}, ErrNoHost
	}

	return on, nil
}

// HereOf says whether the cluster that a run chose for the project is this machine, and gives the time that a host job may run here.
// A cluster that the project does not declare is refused.
func HereOf(cfg config.Config, project, cluster string) (limit time.Duration, here bool, err error) {
	chosen, err := DeclaredHostOf(cfg, project, cluster)
	if err != nil || chosen != config.LocalHost {
		return 0, false, err
	}

	return cfg.Projects[project].LocalMaxRun(), true, nil
}

// NoneHostsOf checks that a project declares a cluster whose host block is credentials = "none" and that the clusters of the project pass the credential check.
// A project with no such cluster is refused without a check.
func NoneHostsOf(cfg config.Config, check func(ctx context.Context, project model.Project) error) func(ctx context.Context, project string) error {
	return func(ctx context.Context, project string) error {
		found, ok := cfg.Projects[project]
		if !ok {
			return fmt.Errorf("%w: %q", ErrUnknownProject, project)
		}

		if found.FreeHost() == "" {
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
