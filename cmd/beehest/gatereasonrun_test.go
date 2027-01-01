package main

import (
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// A workflow posts the reason of a red gate, so the reason holds what the command printed and none of the lines that beehest adds, which name paths
// of this machine.
func TestGateReason_ARedSandboxedGateGivesTheOutputOfTheCommandAndNoPathOfThisMachine(t *testing.T) {
	t.Parallel()

	home := realTemp(t)
	toolchain := filepath.Join(home, "toolchain")
	require.NoError(t, os.Mkdir(toolchain, 0o700))

	sandboxed := func(d *flow.Deps) {
		gates, ok := d.Gate.(gateWithState)
		require.True(t, ok)

		box := gates.sandbox
		// A second set of folders on the temporary folder of this test binary would remove the live folders of the gates that other tests run.
		box.Folders = nil
		box.Enforcer = func(string) (sandbox.Enforcer, error) { return &fakeEnforcer{code: 1}, nil }
		box.Home = func() (string, error) { return home, nil }

		box.Projects = maps.Clone(gates.projects)
		found := box.Projects["p"]
		found.BuildHost, found.Sandbox, found.Gate, found.SandboxRead = config.LocalHost, model.SandboxOn, "make check", []string{toolchain}
		box.Projects["p"] = found

		gates.projects, gates.sandbox = box.Projects, box
		d.Gate = gates
	}

	run := newShellRunOn(t, newShellHost(t), `
command(name = "implement", run = ["sh", CANDIDATE, SOURCE])
tested = gate(name = "g")
fail("REASON<%s>REPORT<%s>" % (tested.failure, tested.report))
`, config.Database{}, sandboxed)

	err := run.attempt(t)

	require.ErrorContains(t, err, "The end of its output:\nran>REPORT<", "the output of the command is in the reason, and nothing after it")
	assert.Regexp(t, `REASON<Commit: [0-9a-f]{40}\nCommand: [^\n]*\nThe end of its output:\nran>`, err.Error(), "nothing comes before the output either")
	assert.Contains(t, err.Error(), toolchain, "control: the report names the path that the reason leaves out")
}
