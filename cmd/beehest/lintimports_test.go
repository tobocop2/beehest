package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
)

const dbosModule = "github.com/dbos-inc/dbos-transact-golang"

// goFolders lists the folders of the repository that hold a Go package, by their path from the root.
func goFolders(t *testing.T) []string {
	t.Helper()

	root, err := filepath.EvalSymlinks(flowRepoPath(t))
	require.NoError(t, err)

	list := exec.CommandContext(t.Context(), "go", "list", "-e", "-f", "{{.Dir}}", "./...")
	list.Dir = root

	out, err := list.Output()
	require.NoError(t, err)

	folders := strings.Fields(string(out))
	for i, folder := range folders {
		folders[i], err = filepath.Rel(root, folder)
		require.NoError(t, err)
	}

	return folders
}

// lintProbes makes a module of the name of this repository in a temporary folder, so that a stopped test leaves nothing in the tree. Each folder holds one
// file that imports DBOS, and a stand-in takes the place of the DBOS module. It lints the module with the lint configuration of the repository.
func lintProbes(t *testing.T, folders []string) string {
	t.Helper()

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	files := map[string]string{
		".golangci.yml":     mustReadFlow(t, flowRepoPath(t, ".golangci.yml")),
		"go.mod":            "module github.com/tobocop2/beehest\n\ngo 1.27\n\nrequire " + dbosModule + " v0.0.0\n\nreplace " + dbosModule + " => ./standin\n",
		"standin/go.mod":    "module " + dbosModule + "\n\ngo 1.27\n",
		"standin/dbos/a.go": "package dbos\n",
	}
	for _, folder := range folders {
		files[filepath.Join(folder, "probe.go")] = "package probe\n\nimport _ \"" + dbosModule + "/dbos\"\n"
	}

	for name, text := range files {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o700))
		putText(t, filepath.Join(root, name), text)
	}

	// The probe line breaks other import rules too, and each list must show its own report.
	lint := exec.CommandContext(t.Context(), "golangci-lint", "run", "--enable-only", "depguard", "--allow-parallel-runners",
		"--uniq-by-line=false", "--max-same-issues", "0", "--max-issues-per-linter", "0", "./...")
	lint.Dir = root
	lint.Env = append(lint.Environ(), "GOLANGCI_LINT_CACHE="+t.TempDir(), "GOFLAGS=", "GOWORK=off")

	out, err := lint.CombinedOutput()

	var exit *exec.ExitError

	require.ErrorAs(t, err, &exit, "the lint of the probes finds the imports: %s", out)

	return string(out)
}

func TestLint_ADBOSImportIsRefusedInEachFolderOutsideTheFlowPackage(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("golangci-lint"); err != nil {
		if config.ProcessEnv()["CI"] != "" {
			t.Fatal("golangci-lint is not installed and CI is set. This test never skips in CI. Run make golangci-lint-install")
		}

		t.Skip("golangci-lint is not installed. Run make setup")
	}

	folders := goFolders(t)
	out := lintProbes(t, folders)

	var refused []string
	for _, match := range regexp.MustCompile(`(?m)^(\S+)/probe\.go:.* from list 'dbos-only-in-flow'`).FindAllStringSubmatch(out, -1) {
		refused = append(refused, match[1])
	}

	want := slices.DeleteFunc(slices.Clone(folders), func(folder string) bool {
		return folder == "internal/flow" || strings.HasPrefix(folder, "internal/flow/")
	})

	require.Less(t, len(want), len(folders), "the flow package is a folder of the repository")
	assert.ElementsMatch(t, want, refused, out)
}
