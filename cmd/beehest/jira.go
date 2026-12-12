package main

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/credential"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec/reach"
	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/store/beads"
	"github.com/tobocop2/beehest/internal/store/jira"
)

// jiraTracker is the entry of the Jira tracker. A check reads the block and the credential and makes no call. The token is read at the start of the engine.
func jiraTracker(roles *writers) trackerAdapter {
	return trackerAdapter{
		registration: registration{Entry: config.Entry{Block: blockOf(jira.Block()), Claim: config.BlockClaim(jira.BlockName, jira.BlockProject)}},
		build: func(_ context.Context, project model.Project) (store.Tracker, error) {
			built, err := newJira(roles, project)
			if err != nil {
				return nil, err
			}

			return built, nil
		},
		check: func(_ context.Context, project model.Project) error { return checkJira(project) },
	}
}

// checkJira says why the Jira tracker of the project cannot be built: a key of the block that is not valid, or no tracker credential.
func checkJira(project model.Project) error {
	set, err := jira.ParseBlock(project.Blocks[jira.BlockName])
	if err != nil {
		return fmt.Errorf("project %s: %w", project.Name, err)
	}

	if prefix, held := project.Blocks[beads.BlockName].Text(beads.BlockPrefix); held && strings.EqualFold(prefix, set.Project) {
		return fmt.Errorf("project %s: the Jira project key %q is also the beads prefix, so a Jira item reads as a beads item. Use a different key or prefix", project.Name, set.Project)
	}

	if _, declared := project.Credentials[model.RoleTracker]; !declared {
		return fmt.Errorf("project %s: the Jira tracker needs the token of its account. Add credentials = {\"tracker\": credential(file = ...)}", project.Name)
	}

	return nil
}

// newJira builds the Jira store of a project from its block and the tracker token that the engine loaded at start.
func newJira(roles *writers, project model.Project) (*jira.Store, error) {
	set, err := jira.ParseBlock(project.Blocks[jira.BlockName])
	if err != nil {
		return nil, fmt.Errorf("project %s: %w", project.Name, err)
	}

	token, found := roles.trackerToken(project.Name)
	if !found {
		return nil, fmt.Errorf("project %s: %w", project.Name, reach.ErrNotLoaded)
	}

	return jira.New(set, token)
}

// loadTrackerTokens reads the tracker credential of each project that declares one and runs the start probe on the tokens. A config with none leaves the tokens empty.
func (w *writers) loadTrackerTokens(ctx context.Context, cfg config.Config, opts flow.Options) error {
	found, err := readTrackerTokens(ctx, cfg, opts.Env)
	if err != nil || len(found) == 0 {
		return err
	}

	if err := probe(nil, opts.Env, slices.Collect(maps.Values(found))...); err != nil {
		return err
	}

	w.trackers = found

	return nil
}

// readTrackerTokens returns the tracker token of each project that declares the tracker credential, by project name.
func readTrackerTokens(ctx context.Context, cfg config.Config, env map[string]string) (map[string]string, error) {
	found := map[string]string{}

	for _, name := range slices.Sorted(maps.Keys(cfg.Projects)) {
		declared, held := cfg.Projects[name].Credentials[model.RoleTracker]
		if !held {
			continue
		}

		token, err := credential.Load(ctx, declared, env)
		if err != nil {
			return nil, fmt.Errorf("project %s: the tracker credential: %w", name, err)
		}

		found[name] = token
	}

	return found, nil
}

// trackerToken returns the tracker token of a project. A nil writers holds none.
func (w *writers) trackerToken(project string) (string, bool) {
	if w == nil {
		return "", false
	}

	token, found := w.trackers[project]

	return token, found
}
