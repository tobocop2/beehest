package main

import (
	"context"

	"github.com/tobocop2/beehest/internal/ciruns"
	"github.com/tobocop2/beehest/internal/forge"
)

// Runs returns the workflow runs side of the forge of the project. A forge that cannot list and cancel runs is an error that matches forge.ErrNoCapability.
func (p pulls) Runs(ctx context.Context, project string) (ciruns.Runs, error) { //nolint:ireturn // the flow package defines the contract of the runs side
	built, err := p.forgeOf(project)
	if err != nil {
		return nil, err
	}

	return sideOf[forge.Runs](ctx, built.Forge, forge.AbilityRuns)
}
