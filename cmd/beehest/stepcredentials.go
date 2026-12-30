package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/credential"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
)

// errSharedToken is returned for a step credential that gives the rights of the engine or of the owner.
var errSharedToken = errors.New("the token is also the token of the engine or your own login. Make a token that can do only what the step needs")

// loadStepTokens reads each credential that a step can ask for, and runs the start probe on the tokens. A config with none leaves them empty.
func (w *writers) loadStepTokens(ctx context.Context, cfg config.Config, opts flow.Options) error {
	found := map[string]map[string]string{}

	for _, project := range slices.Sorted(maps.Keys(cfg.Projects)) {
		tokens, err := w.projectStepTokens(ctx, cfg.Projects[project].Credentials, opts)
		if err != nil {
			return fmt.Errorf("project %s: %w", project, err)
		}

		found[project] = tokens
	}

	w.steps = found

	return nil
}

// projectStepTokens reads the step credentials of one project, by their name.
func (w *writers) projectStepTokens(ctx context.Context, declared map[model.Role]model.Credential, opts flow.Options) (map[string]string, error) {
	tokens := map[string]string{}

	for _, name := range slices.Sorted(maps.Keys(declared)) {
		if name.Engine() {
			continue
		}

		token, err := w.readStepToken(ctx, declared[name], opts)
		if err != nil {
			return nil, fmt.Errorf("the credential %s: %w", name, err)
		}

		tokens[string(name)] = token
	}

	return tokens, nil
}

// readStepToken reads one token for a step. It refuses a token that the output of a step could show, and a token that has the rights of the engine or of the owner.
func (w *writers) readStepToken(ctx context.Context, declared model.Credential, opts flow.Options) (string, error) {
	token, err := credential.Load(ctx, declared, opts.Env)
	if err != nil {
		return "", err
	}

	if len(token) < agent.MinSecretLen {
		return "", fmt.Errorf("the token has fewer than %d characters, so beehest cannot remove it from the output of a step. Use the token of the forge", agent.MinSecretLen)
	}

	if w.engineHolds(token) || w.owner.holds(token) {
		return "", errSharedToken
	}

	return token, probe(nil, opts.Env, token)
}

// engineHolds reports whether token is the writer or the tracker token of any project.
func (w *writers) engineHolds(token string) bool {
	for _, role := range w.byProject {
		if role.token == token {
			return true
		}
	}

	return slices.Contains(slices.Collect(maps.Values(w.trackers)), token)
}

// holds reports whether token is a login of the owner that the engine read. The engine reads one for a project with no writer.
func (o *ownerTokens) holds(token string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()

	return slices.Contains(slices.Collect(maps.Values(o.byHost)), token)
}

// stepToken returns the token of a credential that a step of the project asks for.
func (w *writers) stepToken(project, name string) (string, error) {
	if token, found := w.steps[project][name]; found {
		return token, nil
	}

	return "", fmt.Errorf("the project %s has no credential %q. Add credentials = {%q: credential(file = ..., ci_locked = True)} to its project file", project, name, name)
}
