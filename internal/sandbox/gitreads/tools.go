package gitreads

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/bubblewrap"
)

// Tools are what a confined git call of the engine needs: the enforcer of the machine and the git that it starts.
type Tools struct {
	Enforcer sandbox.Enforcer
	Git      GitProgram
}

// lookupLimit bounds the lookup of the enforcer and of git.
const lookupLimit = time.Minute

// EngineTools returns the function that gives the tools of this machine, with the git on the search path paths. It looks them up once, at the first call. The
// enforcer is the one that a step gets by default, or bubblewrap on a machine where only that one runs. The end of the first call does not end the lookup,
// because each later call uses its result.
func EngineTools(paths string) func(ctx context.Context) (Tools, error) {
	var (
		once  sync.Once
		found Tools
		err   error
	)

	return func(ctx context.Context) (Tools, error) {
		once.Do(func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lookupLimit)
			defer cancel()

			found, err = engineTools(ctx, paths, ChooseEnforcer, bubblewrap.New(paths))
		})

		return found, err
	}
}

// engineTools is EngineTools with the choice of the enforcer and the one that takes its place.
func engineTools(ctx context.Context, paths string, choose func(name string) (sandbox.Enforcer, error), other sandbox.Enforcer) (Tools, error) {
	enforcer, err := choose("auto")
	if err != nil {
		if reason := other.Check(); reason != nil {
			return Tools{}, fmt.Errorf("%w; %w", err, reason)
		}

		enforcer = other
	}

	git, err := findGit(ctx, paths)

	return Tools{Enforcer: enforcer, Git: git}, err
}
