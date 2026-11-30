package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
)

// The plan records the developer folder, so the enforcer knows that a shim of Apple may run.
func TestPlanOf_RecordsTheDeveloperFolder(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "/d", planOf(nil, "/w", "/t", nil, nil, false, "/d").Developer)
	assert.Empty(t, planOf(nil, "/w", "/t", nil, nil, false, "").Developer)
}

// A gate plan reads the developer folder, its bundle and the preferences file, and the command env wins over the request env.
func TestGateSandbox_ADeveloperFolderIsReadOnlyInThePlanAndAnEnvInTheRequestCannotChangeIt(t *testing.T) {
	t.Parallel()

	fake := &fakeEnforcer{}
	box := sandboxFor(t, fake, nil)
	box.developer = "/Applications/Xcode.app/Contents/Developer"
	dir := t.TempDir()

	_, code := box.run(t.Context(), "p", dir, []string{"true"}, []string{"DEVELOPER_DIR=/elsewhere", "xcrun_db=/elsewhere/db"}, 0)
	require.Zero(t, code)

	assert.Equal(t, box.developer, fake.plan.Developer)
	assert.Subset(t, fake.plan.Read, gitreads.DeveloperReads(box.developer))
	assert.NotContains(t, fake.plan.Write, box.developer)
	assert.NotContains(t, fake.plan.Write, "/Applications/Xcode.app")

	assert.Equal(t, box.developer, lastValue(fake.env, "DEVELOPER_DIR"), "the engine value comes after the request value, so it wins")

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

	_, code := box.run(t.Context(), "p", t.TempDir(), []string{"true"}, []string{"A=1"}, 0)
	require.Zero(t, code)

	assert.Empty(t, fake.plan.Developer)
	assert.NotContains(t, fake.plan.Read, "/Library/Preferences/com.apple.dt.Xcode.plist")

	for _, pair := range fake.env {
		assert.NotContains(t, pair, "DEVELOPER_DIR")
		assert.NotContains(t, pair, "xcrun_db")
	}
}
