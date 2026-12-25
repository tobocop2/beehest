package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent/codex"
	"github.com/tobocop2/beehest/internal/agent/gemini"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/fstree"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec/gitexectest"
	"github.com/tobocop2/beehest/internal/sandbox/gaterun"
)

// A gate plan reads the developer folder, its bundle and the preferences file, and the command env wins over the request env.
func TestGateSandbox_ADeveloperFolderIsReadOnlyInThePlanAndAnEnvInTheRequestCannotChangeIt(t *testing.T) {
	t.Parallel()

	fake := &fakeEnforcer{}
	box := sandboxFor(t, fake, nil)
	box.Developer = "/Applications/Xcode.app/Contents/Developer"
	dir := t.TempDir()

	_, code := box.Run(t.Context(), "p", dir, []string{"true"}, []string{"DEVELOPER_DIR=/elsewhere", "xcrun_db=/elsewhere/db"}, 0)
	require.Zero(t, code)

	assert.Equal(t, box.Developer, fake.plan.Developer)
	assert.Subset(t, fake.plan.Read, []string{box.Developer, "/Applications/Xcode.app", "/Library/Preferences/com.apple.dt.Xcode.plist"})
	assert.NotContains(t, fake.plan.Write, planned(box.Developer))
	assert.NotContains(t, fake.plan.Write, "/Applications/Xcode.app")

	assert.Equal(t, box.Developer, lastValue(fake.env, "DEVELOPER_DIR"), "the engine value comes after the request value, so it wins")

	cache := lastValue(fake.env, "xcrun_db")
	assert.Equal(t, "xcrun_db", filepath.Base(cache))
	assert.Contains(t, fake.plan.Write, planned(filepath.Dir(cache)), "the cache lies in a folder that the plan already writes")
}

// lastValue returns the value of the last pair of env that sets name: the one that a started process sees.
func lastValue(env []string, name string) string {
	var value string

	for _, pair := range env {
		if v, ok := strings.CutPrefix(pair, name+"="); ok {
			value = v
		}
	}

	return value
}

// A gate on a machine with no developer folder adds no developer path and no env.
func TestGateSandbox_NoDeveloperFolderAddsNothingToThePlanOrTheEnv(t *testing.T) {
	t.Parallel()

	fake := &fakeEnforcer{}
	box := sandboxFor(t, fake, nil)

	_, code := box.Run(t.Context(), "p", t.TempDir(), []string{"true"}, []string{"A=1"}, 0)
	require.Zero(t, code)

	assert.Empty(t, fake.plan.Developer)
	assert.NotContains(t, fake.plan.Read, "/Library/Preferences/com.apple.dt.Xcode.plist")

	for _, pair := range fake.env {
		assert.NotContains(t, pair, "DEVELOPER_DIR")
		assert.NotContains(t, pair, "xcrun_db")
	}
}

// The plan of a step names the folder that the gate sandbox has, so one lookup at start serves both.
func TestSandboxPlan_NamesTheDeveloperFolderOfTheGateSandbox(t *testing.T) {
	t.Parallel()

	r := newSandboxRig(t)
	req := request()
	req.Sandbox = &model.Sandbox{}

	steps := checkedAgents(r.f.agents, adapters{}, gaterun.Sandbox{Developer: "/dev-tools"})

	plan, note := steps.sandboxPlan(t.Context(), req, loginPlaces{}, r.work)

	require.Empty(t, note)
	assert.Equal(t, "/dev-tools", plan.Developer)

	without, note := r.f.agents.sandboxPlan(t.Context(), req, loginPlaces{}, r.work)

	require.Empty(t, note)

	plan.Developer = ""
	assert.Equal(t, without, plan, "the folder changes no other field of the plan")
	assert.Equal(t, "/dev-tools", steps.readPlan("p", r.home, loginPlaces{}, r.work).Developer, "the check of doctor reads the same plan")
}

// homeAt returns the function that finds the home folder at path.
func homeAt(path string) func() (string, error) {
	return func() (string, error) { return path, nil }
}

func TestDeveloperFolder_TheFoldersOfXcodeAndTheCommandLineToolsPassTheCheckAtStart(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	// The default config folder of Gemini is the home folder.
	cfg := config.Config{Runners: []model.Runner{{Name: "g", Agent: gemini.Name}}}

	for _, folder := range []string{
		"", "/Applications/Xcode.app/Contents/Developer", "/Library/Developer/CommandLineTools", filepath.Join(home, "Applications/Xcode.app/Contents/Developer"),
	} {
		got, err := newAdapters(nil, nil, nil).checkedFolder(folder, cfg, homeAt(home), "")

		require.NoError(t, err, folder)
		assert.Equal(t, folder, got)
	}
}

func TestDeveloperFolder_TheCheckAtStartRefusesAFolderThatNoSandboxMayRead(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	home := filepath.Join(root, "home")
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".ssh"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "tools.app", "Developer"), 0o700))

	toHome, toKeys := filepath.Join(root, "to-home"), filepath.Join(root, "to-keys")
	require.NoError(t, os.Symlink(home, toHome))
	require.NoError(t, os.Symlink(filepath.Join(home, ".ssh"), toKeys))

	table := newAdapters(nil, nil, nil)
	project := config.Project{}
	project.SandboxDeny = []string{"/srv/keys", filepath.Join(root, "tools.app", "secrets")}
	cfg := config.Config{Projects: map[string]config.Project{"p": project}, Runners: []model.Runner{{Name: "own", Agent: codex.Name, ConfigDir: "/srv/login"}, {Name: "default", Agent: codex.Name}}}

	for name, test := range map[string]struct{ folder, fault string }{
		"the home folder":                  {home, "is or holds the home folder"},
		"a folder above the home folder":   {root, "is or holds the home folder"},
		"a link to the home folder":        {toHome, "is or holds the home folder"},
		"a credential path":                {filepath.Join(home, ".ssh"), "overlaps the credential path"},
		"a link to a credential path":      {toKeys, "overlaps the credential path"},
		"a folder that holds sandbox_deny": {"/srv", "overlaps the credential path"},
		"the config folder of a runner":    {"/srv/login/dev", "overlaps the credential path /srv/login"},
		"the default config folder":        {filepath.Join(home, ".codex"), "overlaps the credential path"},
		"the folder of the agent socket":   {"/run/agent", "overlaps the credential path /run/agent/socket"},
		"a bundle that holds sandbox_deny": {filepath.Join(root, "tools.app", "Developer"), "overlaps the credential path"},
		"a folder with the name of a .env": {"/srv/.env/dev", "reaches .env"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := table.checkedFolder(test.folder, cfg, homeAt(home), "/run/agent/socket")

			assert.Empty(t, got)
			require.ErrorIs(t, err, errDeveloperFolder)
			require.ErrorContains(t, err, test.fault)
			require.ErrorContains(t, err, "DEVELOPER_DIR")
			require.ErrorContains(t, err, "xcode-select")
		})
	}
}

func TestDeveloperFolder_TheCheckAtStartNeedsTheHomeFolder(t *testing.T) {
	t.Parallel()

	got, err := adapters{}.checkedFolder("/dev-tools", config.Config{}, func() (string, error) { return "", errors.New("no HOME") }, "")

	assert.Empty(t, got)
	require.ErrorContains(t, err, "no HOME")
}

// Doctor gives the text that a run gives, and no other finding, because no run starts.
func TestDeveloperFolder_DoctorNamesAFolderThatFailsTheCheckAtStart(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	_, refused := adapters{}.checkedFolder(home, config.Config{}, homeAt(home), "")
	require.Error(t, refused)

	cfg := config.Config{Projects: map[string]config.Project{"p": remoteProject("yq")}}
	found := doctorFindings(t.Context(), cfg, tableWith(&proberHost{}, nil), "", refused)

	require.Len(t, found, 1)
	assert.Equal(t, refused, found[0].Err)
}

// The gate sandbox takes the folder that the start of the engine checked.
func TestDeveloperFolder_TheGateSandboxTakesTheFolderOfTheStart(t *testing.T) {
	t.Parallel()

	table := newAdapters(nil, nil, nil)
	table.developer = "/dev-tools"

	box, _, _ := commandsOf(config.Config{}, newWorktrees(nil, flow.Options{StateDir: t.TempDir()}, table.forge, table.writers, gitexectest.Guard()), &fstree.Folders{}, table)

	assert.Equal(t, "/dev-tools", box.Developer)
}
