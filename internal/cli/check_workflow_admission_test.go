package cli_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// admissionProject is a project that builds on an ssh host. Each key of the host block is added after the two required ones, and starts with ", ".
func admissionProject(keys string) string {
	return "project(repo = \"o/n\", tracker = \"github\", forge = \"github\", claims = \"beads\", beads = beads(prefix = \"p\"), base_branch = \"main\", gate = \"make check\", test_report = \"r.xml\", sandbox = \"off\", " +
		"build_host = \"gpu\", host = host(provider = \"ssh\", disk_floor_gb = 50" + keys + "))\n"
}

func TestCheckWorkflow_ListsTheAdmissionKeys(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", "def main(item):\n    pass\n")
	writeConfig(t, dir, "projects/far.star", admissionProject(`, max_memory_pressure = 20, target_load = 1.5, slot_memory = {"default": "2G"}`))

	code, stdout, stderr := runCheckWorkflow(t, "--config", dir, "--project", "far", filepath.Join(dir, "workflow.star"))

	require.Equal(t, 0, code, "a note changes no exit code")
	require.Empty(t, stdout)
	require.Equal(t, "note: project far sets these admission keys on its host: max_memory_pressure = 20, target_load = 1.5, slot_memory = {\"default\": \"2G\"} (the keys are read, but a run does not use them yet)\n", stderr)
}

func TestCheckWorkflow_AHostWithNoAdmissionKeyPrintsNoNote(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", "def main(item):\n    pass\n")
	writeConfig(t, dir, "projects/far.star", admissionProject(""))

	code, _, stderr := runCheckWorkflow(t, "--config", dir, "--project", "far", filepath.Join(dir, "workflow.star"))

	require.Equal(t, 0, code)
	require.Empty(t, stderr)
}

func TestDryRun_ShowsTheAdmissionKeysOfTheHost(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", "def main(item):\n    pass\n")
	writeConfig(t, dir, "projects/far.star", admissionProject(", target_load = 1.5"))
	writeConfig(t, dir, "projects/plain.star", admissionProject(""))

	_, stdout, stderr := runDry(t, map[string]string{}, "--config", dir, "--project", "far", "--item", "12", filepath.Join(dir, "workflow.star"))
	require.Contains(t, stdout, "host admission keys (read, but a run does not use them yet): target_load = 1.5\n")
	require.Equal(t, 1, strings.Count(stdout+stderr, "target_load"), "the dry run shows the keys once, not in a note as well")

	_, stdout, _ = runDry(t, map[string]string{}, "--config", dir, "--project", "plain", "--item", "12", filepath.Join(dir, "workflow.star"))
	require.NotContains(t, stdout, "host admission keys")
}
