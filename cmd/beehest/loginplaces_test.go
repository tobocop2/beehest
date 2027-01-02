package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/agent/codex"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/model"
)

// Each row makes a login below home, with the login file at file, and returns the places below home that the deny list has on top of the ones of credentialPaths.
func TestLoginPlaces_TheDenyListHoldsTheRealPlaceOfEachLinkOfTheLogin(t *testing.T) {
	t.Parallel()

	rows := map[string]func(t *testing.T, home, file string) []string{
		"no link": func(t *testing.T, _, file string) []string {
			t.Helper()
			put(t, file, plantedLogin)

			return nil
		},
		"no login yet": func(*testing.T, string, string) []string { return nil },
		"a link to a file": func(t *testing.T, home, file string) []string {
			t.Helper()
			put(t, filepath.Join(home, "vault", "login.json"), plantedLogin)
			linkTo(t, filepath.Join(home, "vault", "login.json"), file)

			return []string{"vault/login.json"}
		},
		"a chain of links": func(t *testing.T, home, file string) []string {
			t.Helper()
			put(t, filepath.Join(home, "vault", "login.json"), plantedLogin)
			linkTo(t, filepath.Join("..", "vault", "login.json"), filepath.Join(home, "hop", "login.json"))
			linkTo(t, filepath.Join(home, "hop", "login.json"), file)

			return []string{"vault/login.json"}
		},
		"a link to a folder": func(t *testing.T, home, file string) []string {
			t.Helper()
			put(t, filepath.Join(home, "vault", filepath.Base(file)), plantedLogin)
			linkTo(t, filepath.Join(home, "vault"), filepath.Dir(file))

			return []string{"vault"}
		},
		"a link in a linked folder": func(t *testing.T, home, file string) []string {
			t.Helper()
			put(t, filepath.Join(home, "vault", "login.json"), plantedLogin)
			linkTo(t, filepath.Join(home, "vault", "login.json"), filepath.Join(home, "dots", filepath.Base(file)))
			linkTo(t, filepath.Join(home, "dots"), filepath.Dir(file))

			return []string{"dots", "vault/login.json"}
		},
		"a link with no target": func(t *testing.T, home, file string) []string {
			t.Helper()
			linkTo(t, filepath.Join(home, "vault", "gone.json"), file)

			return nil
		},
		"a loop of links": func(t *testing.T, _, file string) []string {
			t.Helper()
			linkTo(t, file+".b", file)
			linkTo(t, file, file+".b")

			return nil
		},
		"a link to the home folder": func(t *testing.T, home, file string) []string {
			t.Helper()
			linkTo(t, home, file)

			return nil
		},
	}

	for name, tc := range loginAgents() {
		for row, plant := range rows {
			t.Run(name+"/"+row, func(t *testing.T) {
				t.Parallel()

				home, login := t.TempDir(), loginPlacesOf("main", tc.adapter, "~/"+tc.config)
				extra := []string{"~/more"}
				real, err := filepath.EvalSymlinks(home)
				require.NoError(t, err)

				want := credentialPaths(home, login.folder, extra)
				for _, place := range plant(t, home, filepath.Join(home, tc.file)) {
					want = append(want, filepath.Join(real, place))
				}

				slices.Sort(want)
				assert.Equal(t, slices.Compact(want), login.closed(home, extra))
			})
		}
	}
}

func TestLoginPlaces_ALinkAboveTheLoginFolderAddsItsRealPlace(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	put(t, filepath.Join(home, "disk", "share", "opencode", "auth.json"), plantedLogin)
	linkTo(t, filepath.Join(home, "disk"), filepath.Join(home, ".local"))

	real, err := filepath.EvalSymlinks(home)
	require.NoError(t, err)

	share := filepath.Join(home, ".local", "share")
	assert.Equal(t, []loginLink{{"main", share, filepath.Join(real, "disk", "share")}, {"main", filepath.Join(share, "opencode"), filepath.Join(real, "disk", "share", "opencode")}},
		loginPlacesOf("main", opencode.New(), "~/.local/share").linked(home))
}

func TestLoginPlaces_ASandboxReadPathIsRefusedForTheFolderOfTheLoginFilesAndNotForItsNeighbours(t *testing.T) {
	t.Parallel()

	home := t.TempDir()

	for _, tc := range []struct {
		adapter      agent.Adapter
		config, read string
		refused      bool
	}{
		{codex.New(), "~/logins/two", "logins", true},
		{codex.New(), "~/logins/two", "logins/two/sub", true},
		{codex.New(), "~/logins/two", "logins/three", false},
		{opencode.New(), "~/.local/share", ".local/share/opencode", true},
		{opencode.New(), "~/.local/share", ".local/share", true},
		{opencode.New(), "~/.local/share", ".local/share/uv", false},
		{codex.New(), "~", "sdk", false},
	} {
		note := loginPlacesOf("other", tc.adapter, tc.config).readNote(nil, "", []string{filepath.Join(home, tc.read)}, home, nil)

		assert.Equal(t, tc.refused, note != "", "config_dir %s and sandbox_read %s: %s", tc.config, tc.read, note)
	}
}

func TestLoginPlaces_ALoginFolderOutsideTheHomeFolderAddsTheTargetsOfItsLinks(t *testing.T) {
	t.Parallel()

	home, other := t.TempDir(), t.TempDir()
	put(t, filepath.Join(other, "vault", "login.json"), plantedLogin)
	require.NoError(t, os.Mkdir(filepath.Join(other, "login"), 0o700))

	login := loginPlacesOf("main", codex.New(), filepath.Join(other, "login")+"/")
	assert.Empty(t, login.linked(home), "a folder with no link adds nothing, also below a folder of the system that is a link")

	linkTo(t, filepath.Join(other, "vault", "login.json"), filepath.Join(other, "login", "auth.json"))

	real, err := filepath.EvalSymlinks(filepath.Join(other, "vault", "login.json"))
	require.NoError(t, err)
	assert.Equal(t, []loginLink{{"main", filepath.Join(other, "login", "auth.json"), real}}, login.linked(home))
}

func TestSandboxPlan_AStepWhoseLoginLinksIntoItsWorkFolderDoesNotStart(t *testing.T) {
	t.Parallel()

	r := newSandboxRig(t)
	put(t, filepath.Join(r.work, "login.json"), plantedLogin)
	linkTo(t, filepath.Join(r.work, "login.json"), filepath.Join(r.home, "login", "auth.json"))

	r.f.agents.adapter = func(model.Agent) agent.Adapter { return claude.New(nil) }
	req := request()
	req.Sandbox = &model.Sandbox{}

	got, err := r.f.agents.Run(t.Context(), req)

	require.NoError(t, err)
	assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
	assert.Contains(t, got.Note, "A link of the login of runner main, "+filepath.Join(r.home, "login", "auth.json")+", leads to ")
	assert.Contains(t, got.Note, "which overlaps the work folder "+r.work)
}

func TestSandboxPlan_AnOutputFileInTheFolderThatALinkOfTheLoginNamesIsRefused(t *testing.T) {
	t.Parallel()

	r := newSandboxRig(t)
	put(t, filepath.Join(r.home, "vault", "login.json"), plantedLogin)
	linkTo(t, filepath.Join(r.home, "vault"), filepath.Join(r.home, "login", "more"))

	req := request()
	req.Sandbox, req.Outputs = &model.Sandbox{}, []string{"verdict"}
	login := loginPlacesOf("main", claude.New(nil), filepath.Join(r.home, "login"))

	req.OutputFile = filepath.Join(r.home, "vault", "output.json")
	assert.Contains(t, r.f.agents.outputNote(req, login), "because a link of the login of runner main leads there: "+filepath.Join(r.home, "login", "more")+". The step did not start.")

	req.OutputFile = filepath.Join(r.home, "state", "output.json")
	assert.Empty(t, r.f.agents.outputNote(req, login))
}
