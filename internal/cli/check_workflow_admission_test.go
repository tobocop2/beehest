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
	require.Equal(t, "note: project far sets these admission keys on its host: max_memory_pressure = 20, target_load = 1.5, slot_memory = {\"default\": \"2G\"}\n", stderr)
}

func TestCheckWorkflow_ListsTheAdmissionKeysOfEachClusterWhenTheDefaultIsLocal(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", "def main(item):\n    pass\n")
	writeConfig(t, dir, "projects/far.star", "project(repo = \"o/n\", tracker = \"github\", forge = \"github\", claims = \"beads\", beads = beads(prefix = \"p\"), base_branch = \"main\", gate = \"make check\", test_report = \"r.xml\", sandbox = \"off\", "+
		"build_host = [\"local\", \"gpu\", \"box\"], host = {\"gpu\": host(provider = \"ssh\", disk_floor_gb = 50, target_load = 1.5), \"box\": host(provider = \"ssh\", disk_floor_gb = 50)})\n")

	code, stdout, stderr := runCheckWorkflow(t, "--config", dir, "--project", "far", filepath.Join(dir, "workflow.star"))

	require.Equal(t, 0, code, "a note changes no exit code")
	require.Empty(t, stdout)
	require.Equal(t, "note: project far sets these admission keys on its host: gpu: target_load = 1.5\n", stderr, "the cluster with keys is named, and box has none")
}

func TestCheckWorkflow_ListsTheKeysOfEachHostOfAListWithLimits(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", "def main(item):\n    pass\n")
	writeConfig(t, dir, "projects/far.star", strings.Replace(admissionProject(`, target_load = 1.5, limits = {"small": {"target_load": 0.5}}`), `build_host = "gpu"`, `build_host = ["big", "small"]`, 1))

	code, stdout, stderr := runCheckWorkflow(t, "--config", dir, "--project", "far", filepath.Join(dir, "workflow.star"))

	require.Equal(t, 0, code, "a note changes no exit code")
	require.Empty(t, stdout)
	require.Equal(t, "note: project far sets these admission keys on its host: big: target_load = 1.5; small: target_load = 0.5\n", stderr)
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
	require.Contains(t, stdout, "host admission keys: target_load = 1.5\n")
	require.Equal(t, 1, strings.Count(stdout+stderr, "target_load"), "the dry run shows the keys once, not in a note as well")

	_, stdout, _ = runDry(t, map[string]string{}, "--config", dir, "--project", "plain", "--item", "12", filepath.Join(dir, "workflow.star"))
	require.NotContains(t, stdout, "host admission keys")
}
