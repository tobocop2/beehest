package cli_test

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
)

const parentReadFile = "def main(item):\n    item_read(of = \"parent\")\n    item_read(of = \"self\")\n"

// cardsRegistry is the registry of the cli tests with one more tracker, "cards", whose items have no parent link.
func cardsRegistry() config.Adapters {
	registered := registry()
	registered.Trackers["cards"] = &config.Entry{NoParents: true}

	return registered
}

func runCheckWorkflowWithCards(t *testing.T, args ...string) (int, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	code := cli.Execute(context.Background(), append([]string{"check", "workflow"}, args...), cli.BuildInfo{Modules: modules(), Registry: cardsRegistry(), Version: "x"}, map[string]string{}, &stdout, &stderr)

	return code, stderr.String()
}

func TestCheckWorkflow_AProjectWithNoParentsNamesAParentRead(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", parentReadFile)
	writeConfig(t, dir, "projects/p.star", "project(tracker = \"cards\")\n")

	code, stderr := runCheckWorkflowWithCards(t, "--config", dir, "--project", "p", filepath.Join(dir, "workflow.star"))

	require.Equal(t, 1, code, stderr)
	assert.Contains(t, stderr, "workflow.star:2:14: item_read reads a parent, and project p uses the tracker \"cards\", which has no parent link between items.")
	assert.NotContains(t, stderr, "workflow.star:3", "the self read is not a row")
	assert.Contains(t, stderr, "1 problem in")
}

func TestCheckWorkflow_TheRefusalOfAParentReadOffersTheTrackersThatHaveParents(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", parentReadFile)
	writeConfig(t, dir, "projects/p.star", "project(tracker = \"cards\")\n")

	code, stderr := runCheckWorkflowWithCards(t, "--config", dir, "--project", "p", filepath.Join(dir, "workflow.star"))

	require.Equal(t, 1, code, stderr)
	assert.Contains(t, stderr, `Remove the call, or use the "beads", "github" or "local" tracker.`, "the check output names the trackers of the registry that have parents, and not the tracker that has none")
}

func TestCheckWorkflow_AProjectWithParentsNamesNoParentRead(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", parentReadFile)
	writeConfig(t, dir, "projects/p.star", "project()\n")

	code, stderr := runCheckWorkflowWithCards(t, "--config", dir, "--project", "p", filepath.Join(dir, "workflow.star"))

	require.Equal(t, 0, code, stderr)
	assert.Empty(t, stderr)
}

func TestRun_AProjectWithNoParentsRefusesAParentReadBeforeAStep(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.cards = true
	opened := false
	rig.engineOf = func() error { opened = true; return nil }
	writeConfig(t, rig.dir, "projects/p.star", "project(tracker = \"cards\")\n")
	dir := t.TempDir()
	writeConfig(t, dir, "parent.star", parentReadFile)

	code, _, stderr := rig.execute(t.Context(), "run", "12", "--workflow", filepath.Join(dir, "parent.star"))

	require.Equal(t, 1, code, stderr)
	assert.Contains(t, stderr, "parent.star:2:14: item_read reads a parent, and project p uses the tracker \"cards\"")
	assert.False(t, opened)
	assert.Empty(t, rig.runner.files)
}
