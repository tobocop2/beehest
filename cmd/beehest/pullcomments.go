package main

import (
	"context"
	"fmt"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// Comments reads every conversation comment of the pull request or issue of the project, with the login of each author. A project with no forge is an error.
func (p pulls) Comments(ctx context.Context, project string, number int) ([]model.Comment, error) {
	built, err := p.forgeOf(project)
	if err != nil {
		return nil, err
	}

	return built.Comments(ctx, number)
}

// writerLogin reads the login that the forge posts as, or an empty text for a forge that cannot tell it. The login is an own login: it may not approve.
func writerLogin(ctx context.Context, built forge.Forge) (string, error) {
	reader, ok := built.(loginReader)
	if !ok {
		return "", nil
	}

	return reader.Login(ctx)
}

// Login reads the login that the forge of the project posts as, the account of the engine. A forge that cannot tell it is an error, so no wait reads its comments.
func (p pulls) Login(ctx context.Context, project string) (string, error) {
	built, err := p.forgeOf(project)
	if err != nil {
		return "", err
	}

	reader, ok := built.Forge.(loginReader)
	if !ok {
		return "", fmt.Errorf("project %s: %w", project, errNoLogin)
	}

	return reader.Login(ctx)
}
