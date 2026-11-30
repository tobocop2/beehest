package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// gateStatusReads reads the beehest/gate status of a commit from the forge of a project, for the reuse of a gate.
type gateStatusReads struct {
	pulls pulls
}

// GatePassed says whether the newest beehest/gate status of the commit that the writer role of the project posted is a success.
// A status of any other account is not read as a pass. A project with no writer role posts no status, and a forge that cannot read statuses or tell its login has none to trust: both give false.
func (g gateStatusReads) GatePassed(ctx context.Context, project, sha string) (bool, error) {
	found, err := g.pulls.projectOf(project)
	if err != nil {
		return false, err
	}

	if !found.HasWriter() {
		return false, nil
	}

	built, err := g.pulls.forgeOf(project)
	if err != nil {
		return false, err
	}

	reads, err := sideOf[forge.Statuses](ctx, built.Forge, forge.AbilityStatuses)
	if errors.Is(err, forge.ErrNoCapability) {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	who, ok := built.Forge.(loginReader)
	if !ok {
		return false, nil
	}

	login, err := who.Login(ctx)
	if err != nil {
		return false, fmt.Errorf("read the login that posts the gate status of project %s: %w", project, err)
	}

	posted, err := reads.ReadStatuses(ctx, sha, model.ContextGate)
	if err != nil {
		return false, fmt.Errorf("read the gate status of %s on project %s: %w", sha, project, err)
	}

	for _, status := range posted {
		if strings.EqualFold(status.Creator, login) {
			return status.State == model.StatusSuccess, nil
		}
	}

	return false, nil
}
