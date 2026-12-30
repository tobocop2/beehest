package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
)

// notesHome is writerHome with a second credential, notes, whose file holds token.
func notesHome(t *testing.T, token string) (config.Config, flow.Options) {
	t.Helper()

	cfg, opts := writerHome(t)
	file := filepath.Join(opts.Env["HOME"], ".config", "beehest", "credentials", "notes.token")
	require.NoError(t, os.WriteFile(file, []byte(token+"\n"), 0o600))
	cfg.Projects["p"].Credentials["notes"] = model.Credential{File: file, CILocked: true}

	return cfg, opts
}

func TestStepCredentials_AStepGetsTheTokenOfItsNameAndOfItsProjectOnly(t *testing.T) {
	t.Parallel()

	cfg, opts := notesHome(t, "step-token-value")
	roles := &writers{}
	require.NoError(t, roles.start(t.Context(), cfg, opts))

	token, err := roles.stepToken("p", "notes")
	require.NoError(t, err)
	assert.Equal(t, "step-token-value", token)

	for _, at := range [][2]string{{"p", "writer"}, {"p", "other"}, {"q", "notes"}} {
		_, err = roles.stepToken(at[0], at[1])
		require.ErrorContains(t, err, "has no credential", "%v", at)
	}
}

func TestStepCredentials_ATokenThatIsTheWritersOrTheOwnersOrTooShortStopsTheStart(t *testing.T) {
	t.Parallel()

	cfg, opts := notesHome(t, writerToken)
	require.ErrorContains(t, (&writers{}).start(t.Context(), cfg, opts), "project p: the credential notes: the token is also the token of the engine or your own login")

	cfg, opts = notesHome(t, writerToken)
	other := config.Project{}
	other.Credentials = map[model.Role]model.Credential{"notes": cfg.Projects["p"].Credentials["notes"]}
	delete(cfg.Projects["p"].Credentials, "notes")
	cfg.Projects["q"] = other
	require.ErrorContains(t, (&writers{}).start(t.Context(), cfg, opts), "project q: the credential notes: the token is also the token of the engine", "the writer of another project counts too")

	cfg, opts = notesHome(t, "owner-login-value")
	owned := &writers{}
	owned.owner.byHost = map[string]string{"example.org": "owner-login-value"}
	require.ErrorContains(t, owned.start(t.Context(), cfg, opts), "your own login")

	cfg, opts = notesHome(t, "short")
	require.ErrorContains(t, (&writers{}).start(t.Context(), cfg, opts), "fewer than 8 characters")
}

func TestStepCredentials_ALooseTokenFileStopsTheStart(t *testing.T) {
	t.Parallel()

	cfg, opts := notesHome(t, "step-token-value")
	require.NoError(t, os.Chmod(cfg.Projects["p"].Credentials["notes"].File, 0o644)) //nolint:gosec // the test makes a loose file, which the loader refuses

	require.ErrorContains(t, (&writers{}).start(t.Context(), cfg, opts), "want 600")
}
