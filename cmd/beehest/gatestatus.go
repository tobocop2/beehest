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

// writerSide is the forge of a project and its statuses side.
type writerSide struct {
	built    opened
	statuses forge.Statuses
}

// writerStatuses returns the forge of a project and its statuses side. ok is false when the project posts no status: it has no writer role, or its forge cannot post or read statuses.
func (g gateStatusReads) writerStatuses(ctx context.Context, project string) (writerSide, bool, error) {
	found, err := g.pulls.projectOf(project)
	if err != nil || !found.HasWriter() {
		return writerSide{}, false, err
	}

	built, err := g.pulls.forgeOf(project)
	if err != nil {
		return writerSide{}, false, err
	}

	reads, err := sideOf[forge.Statuses](ctx, built.Forge, forge.AbilityStatuses)
	if errors.Is(err, forge.ErrNoCapability) {
		return writerSide{}, false, nil
	}

	if err != nil {
		return writerSide{}, false, err
	}

	return writerSide{built: built, statuses: reads}, true, nil
}

// sideOfProject returns what the gate status of a project needs: the statuses of its forge and the login of the account that posts as the writer role.
// ok is false when the project posts no status: it has no writer role, or its forge cannot post or read statuses, or cannot tell its login.
func (g gateStatusReads) sideOfProject(ctx context.Context, project string) (statusSide, bool, error) {
	side, ok, err := g.writerStatuses(ctx, project)
	if err != nil || !ok {
		return statusSide{}, false, err
	}

	who, held := side.built.Forge.(loginReader)
	if !held {
		return statusSide{}, false, nil
	}

	login, err := who.Login(ctx)
	if err != nil {
		return statusSide{}, false, fmt.Errorf("read the login that posts the gate status of project %s: %w", project, err)
	}

	return statusSide{statuses: side.statuses, login: login}, true, nil
}

// statusSide is the statuses of the forge of a project and the login that its writer role posts as.
type statusSide struct {
	statuses forge.Statuses
	login    string
}

// GatePassed says whether the newest beehest/gate status of the commit that the writer role of the project posted is a success with the digest of the gate key.
// A status of any other account is not read as a pass, and neither is one with another digest or none.
func (g gateStatusReads) GatePassed(ctx context.Context, project, sha, digest string) (bool, error) {
	side, ok, err := g.sideOfProject(ctx, project)
	if err != nil || !ok || digest == "" {
		return false, err
	}

	status, found, _, err := side.writerStatus(ctx, sha, model.ContextGate)
	if err != nil {
		return false, fmt.Errorf("read the gate status of %s on project %s: %w", sha, project, err)
	}

	return found && status.State == model.StatusSuccess && model.DigestOfGateStatus(status.Description) == digest, nil
}

// writerStatus reads the statuses of a context on a commit and returns the newest one that the writer account posted.
// found is false when the writer posted none. newest is true when that status is also the newest of any account.
func (s statusSide) writerStatus(ctx context.Context, sha, name string) (status model.PostedStatus, found, newest bool, err error) {
	posted, err := s.statuses.ReadStatuses(ctx, sha, name)
	if err != nil {
		return model.PostedStatus{}, false, false, err
	}

	for i, candidate := range posted {
		if strings.EqualFold(candidate.Creator, s.login) {
			return candidate, true, i == 0, nil
		}
	}

	return model.PostedStatus{}, false, false, nil
}

// PostPassed sets the success status of a gate that passed on the commit, with the digest of the gate key in its description.
func (g gateStatusReads) PostPassed(ctx context.Context, project, sha, digest string) error {
	poster, ok, err := g.writerStatuses(ctx, project)
	if err != nil || !ok {
		return err
	}

	status := model.CommitStatus{SHA: sha, Context: model.ContextGate, State: model.StatusSuccess, Description: model.GatePassedDescription(digest)}
	if err = poster.statuses.PostStatus(ctx, status); err != nil {
		return fmt.Errorf("post the gate status on %s of project %s: %w", sha, project, err)
	}

	return nil
}
