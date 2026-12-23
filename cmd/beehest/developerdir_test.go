package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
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
	assert.NotContains(t, fake.plan.Write, box.Developer)
	assert.NotContains(t, fake.plan.Write, "/Applications/Xcode.app")

	assert.Equal(t, box.Developer, lastValue(fake.env, "DEVELOPER_DIR"), "the engine value comes after the request value, so it wins")

	cache := lastValue(fake.env, "xcrun_db")
	assert.Equal(t, "xcrun_db", filepath.Base(cache))
	assert.Contains(t, fake.plan.Write, filepath.Dir(cache), "the cache lies in a folder that the plan already writes")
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

	plan, note := steps.sandboxPlan(t.Context(), req, "", r.work)

	require.Empty(t, note)
	assert.Equal(t, "/dev-tools", plan.Developer)

	without, note := r.f.agents.sandboxPlan(t.Context(), req, "", r.work)

	require.Empty(t, note)

	plan.Developer = ""
	assert.Equal(t, without, plan, "the folder changes no other field of the plan")
	assert.Equal(t, "/dev-tools", steps.readPlan("p", r.home, "", r.work).Developer, "the check of doctor reads the same plan")
}
