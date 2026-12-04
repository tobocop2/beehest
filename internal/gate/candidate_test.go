package gate

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
)

// runCandidate runs the job of a candidate head in a real shell, with a stub gitleaks that exits with scan. A negative scan runs the real gitleaks, which the PATH
// finds in its own folder. It returns the log of the job. The job exits with the exit code of its steps, and the tests read the log, so the exit status is not the result.
func runCandidate(t *testing.T, project model.Project, repo, head string, scan int) string {
	t.Helper()

	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	require.NoError(t, os.MkdirAll(bin, 0o750))

	if scan < 0 {
		bin = gitleaksFolder(t)
	} else {
		require.NoError(t, exectest.Write(filepath.Join(bin, "gitleaks"), fmt.Sprintf("#!/bin/sh\nexit %d\n", scan)))
	}

	baseTip, err := exec.CommandContext(t.Context(), "git", "-C", repo, "rev-parse", "main").Output() //nolint:gosec // test helper
	require.NoError(t, err)

	command := hostCommand(project, nil, repo, head, root+"/beehest-gate-demo-"+head, "main", strings.TrimSpace(string(baseTip)))
	job := exec.CommandContext(t.Context(), "sh", "-c", command) //nolint:gosec // the job text under test
	job.Env = []string{"PATH=" + bin + string(os.PathListSeparator) + "/usr/bin:/bin", "HOME=" + t.TempDir()}

	out, err := job.CombinedOutput()
	if err != nil {
		var exit *exec.ExitError

		require.ErrorAs(t, err, &exit, string(out))
	}

	return string(out)
}

// gitleaksFolder is the folder of the real gitleaks. A machine that has none fails the test when CI is set, and skips it anywhere else.
func gitleaksFolder(t *testing.T) string {
	t.Helper()

	found, err := exec.LookPath("gitleaks")
	if err != nil {
		if config.ProcessEnv()["CI"] != "" {
			t.Fatal("gitleaks is not installed and CI is set. The planted-key test never skips in CI. Run make setup")
		}

		t.Skip("gitleaks is not installed. Run make setup")
	}

	return filepath.Dir(found)
}

// plantedKey is a key shape that gitleaks reads as a cloud access key. The parts join at run time, so no file of the repository holds the whole key.
func plantedKey() string {
	return "AKI" + "A" + "XQJZ5MNP" + "W3LK7RTV"
}

// commitFile commits a file with the text on the branch that is checked out, and returns the new head.
func commitFile(t *testing.T, repo, name, text string) string {
	t.Helper()

	require.NoError(t, os.WriteFile(filepath.Join(repo, name), []byte(text), 0o600))

	for _, args := range [][]string{{"add", name}, {"commit", "-q", "-m", "add " + name}} {
		out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput() //nolint:gosec // test helper
		require.NoError(t, err, string(out))
	}

	out, err := exec.CommandContext(t.Context(), "git", "-C", repo, "rev-parse", "HEAD").Output() //nolint:gosec // test helper
	require.NoError(t, err)

	return strings.TrimSpace(string(out))
}

// secretCode is the exit code of the secret scan that the log of a candidate job gives, or -2 when the log has no single marker line for it.
func secretCode(log string) int {
	code := singleCode(readMarkers(log)[stepSecrets])
	if code == nil {
		return -2
	}

	return *code
}

func TestCandidate_AFailedSecretScanLeavesTheStepsRunningAndGivesItsCode(t *testing.T) {
	t.Parallel()

	repo, head, _ := stepsRepo(t)
	project := stepList(model.GateSpec{Name: "alpha", Command: "echo A-OUT"}, model.GateSpec{Name: "beta", Command: "echo B-OUT"})

	log := runCandidate(t, project, repo, head, 1)

	require.Equal(t, 1, secretCode(log))
	require.Equal(t, []Status{StatusPass, StatusPass}, []Status{stepMarkerResults(log, project)[0].Status, stepMarkerResults(log, project)[1].Status})
}

func TestCandidate_ACleanScanGivesCodeZero(t *testing.T) {
	t.Parallel()

	repo, head, _ := stepsRepo(t)

	require.Zero(t, secretCode(runCandidate(t, stepList(model.GateSpec{Name: "alpha", Command: "true"}), repo, head, 0)))
}

func TestCandidate_AStepThatPrintsTheSecretMarkerLeavesTheScanUnread(t *testing.T) {
	t.Parallel()

	repo, head, _ := stepsRepo(t)
	project := stepList(model.GateSpec{Name: "alpha", Command: "echo " + stepMarker + " " + stepSecrets + " rc=0"})

	require.Equal(t, -2, secretCode(runCandidate(t, project, repo, head, 1)), "a line that a step prints cannot stand for the scan")
}

func TestCandidate_TheJobExitsWithTheExitOfTheSteps(t *testing.T) {
	t.Parallel()

	project := model.Project{Name: "demo", Gate: "false"}
	command := hostCommand(project, nil, "/nowhere", "abc", "/tmp/beehest-gate-demo-abc", "main", "0123456789abcdef0123456789abcdef01234567")

	require.Contains(t, command, `[ "$headrc" -eq 0 ]`)
	require.Contains(t, command, stepMarker+" "+stepHeadGate+" rc=$headrc")
	require.Contains(t, command, stepMarker+" "+stepSecrets+" rc=$secretrc")
}

func TestCandidate_ASecretScanFailsAPlantedKeyInTheCandidateDiffAndPassesACleanOne(t *testing.T) {
	t.Parallel()

	gitleaksFolder(t)

	project := stepList(model.GateSpec{Name: "alpha", Command: "true"})

	cleanRepo, _, _ := stepsRepo(t)
	cleanHead := commitFile(t, cleanRepo, "notes.env", "greeting = hello\n")

	plantedRepo, _, _ := stepsRepo(t)
	plantedHead := commitFile(t, plantedRepo, "settings.env", "aws_access_key_id = "+plantedKey()+"\n")

	require.Zero(t, secretCode(runCandidate(t, project, cleanRepo, cleanHead, -1)), "the control: a diff with no key passes the scan")
	require.Equal(t, 1, secretCode(runCandidate(t, project, plantedRepo, plantedHead, -1)), "the planted key in the diff fails the scan")
}
