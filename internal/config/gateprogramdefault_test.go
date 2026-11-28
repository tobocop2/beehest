package config_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	// forgeBase is a project with a forge and a test report and no gate, so a test names the gate.
	forgeBase = `repo = "o/n", tracker = "github", forge = "github", base_branch = "main", test_report = "r.xml"`
	// ownerList is a gate_program of the owner that holds no default name.
	ownerList = `gate_program = ["scripts/"]`
)

// loadedProgram loads the project with the arguments and returns its gate program.
func loadedProgram(t *testing.T, args string) []string {
	t.Helper()

	project, problems := loadProjectText(t, call(args))
	require.Empty(t, problems, args)

	return project.GateProgram
}

func secretScanNames() []string {
	return []string{".gitleaks.json", ".gitleaks.toml", ".gitleaksignore"}
}

func makeNames() []string { return []string{"GNUmakefile", "makefile", "Makefile"} }

func golangciNames() []string {
	return []string{
		".golangci.json", ".golangci.toml", ".golangci.yaml", ".golangci.yml", ".golangci.properties", ".golangci.props",
		".golangci.prop", ".golangci.hcl", ".golangci.tfvars", ".golangci.dotenv", ".golangci.env", ".golangci.ini",
	}
}

func TestGateProgramDefault_GitleaksNames(t *testing.T) {
	t.Parallel()

	for _, args := range []string{forgeBase + `, gate = "make check"`, forgeBase + `, gate = "go test ./..."`, localProject} {
		require.Subset(t, loadedProgram(t, args+", "+ownerList), secretScanNames(), args)
	}
}

func TestGateProgramDefault_EveryNameIsAddedForAnyCommandForm(t *testing.T) {
	t.Parallel()

	every := slices.Concat(secretScanNames(), makeNames(), golangciNames())
	want := append(slices.Clone(every), "scripts/")
	slices.Sort(want)

	gates := []string{
		`gate = "ksh -c 'make check'"`, `gate = "mise exec -- make check"`, `gate = "nix develop -c make check"`, `gate = "uv run make check"`,
		`gate = "docker run img make check"`, `gate = "fish -c 'make check'"`, `gate = "direnv exec . make check"`, `gate = "bash scripts/gate.sh"`,
		`gate = "make check"`, `gate = "go test ./..."`, `gate = "X=1"`, `gate = "> out"`, `gate = "$MAKE check"`, `gate = "make ("`,
		`gate = "go test ./...", test_command = "ksh -c lint"`, `gate = "go test ./...", gate_steps = {"all": "mise exec -- make all"}`,
	}

	require.Len(t, every, 18)

	for _, gate := range gates {
		require.Equal(t, want, loadedProgram(t, forgeBase+", "+ownerList+", "+gate), gate)
	}
}

func TestGateProgramDefault_OwnerListAdds(t *testing.T) {
	t.Parallel()

	program := loadedProgram(t, forgeBase+`, gate = "make check", gate_program = ["scripts/", "Makefile", "extra.cfg"]`)

	want := append(slices.Concat(secretScanNames(), makeNames(), golangciNames()), "scripts/", "extra.cfg")
	slices.Sort(want)

	require.Equal(t, want, program)
}

func TestGateProgramDefault_ADefaultNameThatTestPathsMatchesIsRefusedAndNamesBoth(t *testing.T) {
	t.Parallel()

	for _, gate := range []string{`golangci-lint run`, `go test ./...`} {
		_, problems := loadProjectText(t, call(forgeBase+`, test_paths = ["*.yml"], gate = "`+gate+`", gate_program = ["tools/gate.cfg"]`))

		require.Len(t, problems, 1, gate)
		require.Contains(t, problems[0].Error(), `".golangci.yml"`, gate)
		require.Contains(t, problems[0].Error(), `"*.yml"`, gate)
	}

	require.NotEmpty(t, loadedProgram(t, forgeBase+`, test_paths = ["*.md"], gate = "make check", gate_program = ["tools/gate.cfg"]`), "no default name ends in .md")
}

func TestGateProgramDefault_AnOwnerFolderThatNamesADefaultFileIsRefused(t *testing.T) {
	t.Parallel()

	_, problems := loadProjectText(t, call(forgeBase+`, gate = "make check", gate_program = ["Makefile/"]`))

	require.Len(t, problems, 1)
	require.Contains(t, problems[0].Error(), `the file "Makefile"`)
	require.Contains(t, problems[0].Error(), `entry "Makefile/" names it as a directory`)
}

func TestGateProgramDefault_EmptyOwnerListGivesNoDefault(t *testing.T) {
	t.Parallel()

	for _, args := range []string{forgeBase + `, gate = "make check"`, forgeBase + `, gate = "golangci-lint run"`, localProject} {
		require.Empty(t, loadedProgram(t, args), args)
		require.Empty(t, loadedProgram(t, args+", gate_program = []"), args)
	}
}

func TestGateProgramDefault_NoBase(t *testing.T) {
	t.Parallel()

	require.Empty(t, loadedProgram(t, `gate = "make check", test_report = "r.xml"`))
	require.Empty(t, loadedProgram(t, ``))
}
