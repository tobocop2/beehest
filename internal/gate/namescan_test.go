package gate

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

// The names in these tests are made up. The scan reads them as plain text from a list.
const (
	bucketName = "zorblax-vault"
	clientName = "Quuxel Holdings"
)

// nameScanRun is one run of the name scan: the list argument, the base commit, and the work tree it runs in.
// The folder bin is the first folder of the PATH. When it is empty, the folder of the real gitleaks takes its place.
type nameScanRun struct {
	repo string
	list string
	base string
	bin  string
	// locale is the value of LC_ALL. Empty means C.
	locale string
}

// run starts scripts/name-scan.sh, and returns its combined output and exit code. The locale is C unless the run names another.
func (r nameScanRun) run(t *testing.T) (string, int) {
	t.Helper()

	bin := r.bin
	if bin == "" {
		bin = gitleaksFolder(t)
	}

	locale := r.locale
	if locale == "" {
		locale = "C"
	}

	tmp := t.TempDir()
	step := exec.CommandContext(t.Context(), "sh", projectScript(t, "name-scan.sh"), r.list) //nolint:gosec // the script under test
	step.Dir = r.repo
	step.Env = []string{"PATH=" + bin + string(os.PathListSeparator) + "/usr/bin:/bin", "HOME=" + t.TempDir(), "TMPDIR=" + tmp, "LC_ALL=" + locale, "BEEHEST_BASE_SHA=" + r.base}

	out, err := step.CombinedOutput()

	left, readErr := os.ReadDir(tmp)
	require.NoError(t, readErr)
	require.Empty(t, left, "the step removes its temporary folder")

	if err == nil {
		return string(out), 0
	}

	var exit *exec.ExitError

	require.ErrorAs(t, err, &exit, string(out))

	return string(out), exit.ExitCode()
}

// writeNameList writes a list of names outside the repository and returns its path.
func writeNameList(t *testing.T, text string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "names.txt")
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))

	return path
}

func TestNameScan_ADiffWithAListedNameIsRefusedAtItsFileAndLineAndTheOutputHoldsNoName(t *testing.T) {
	t.Parallel()

	list := writeNameList(t, "# private names\n"+bucketName+"\n\n"+clientName+"\r\n")

	for _, tc := range []struct {
		name, file, text, want string
	}{
		{"a bucket name in line 3", "n.txt", "a\nb\nthe " + bucketName + " bucket\n", "refused n.txt:3 "},
		{"a name in another case", "n.txt", strings.ToUpper(bucketName) + "\n", "refused n.txt:1 "},
		{"a name with a space, last in a list with CRLF line ends", "n.txt", "x\n" + strings.ToLower(clientName) + "\n", "refused n.txt:2 "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			repo, _, tip := stepsRepo(t)
			commitFile(t, repo, tc.file, tc.text)

			out, code := nameScanRun{repo: repo, list: list, base: tip}.run(t)

			require.Equal(t, 1, code, out)
			require.Contains(t, out, tc.want)
			require.Contains(t, out, "name-scan: 1 finding(s)")
			require.NotContains(t, strings.ToLower(out), strings.ToLower(bucketName))
			require.NotContains(t, strings.ToLower(out), strings.ToLower(clientName))
		})
	}
}

func TestNameScan_ANameInAFilePathIsRefusedAndThePathIsWithheld(t *testing.T) {
	t.Parallel()

	repo, _, tip := stepsRepo(t)
	commitFile(t, repo, bucketName+".txt", "fine\n")

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: tip}.run(t)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "(path withheld)")
	require.NotContains(t, out, bucketName)
}

func TestNameScan_ANameInTheContentOfAFileWhoseNameHoldsTheNameWithholdsThePath(t *testing.T) {
	t.Parallel()

	repo, _, tip := stepsRepo(t)
	commitFile(t, repo, bucketName+".txt", bucketName+"\n")

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: tip}.run(t)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "refused line 1 of a file with a withheld path")
	require.NotContains(t, out, bucketName)
}

func TestNameScan_ACleanDiffPassesAndTheDotOfANameIsNotAWildcard(t *testing.T) {
	t.Parallel()

	repo, _, tip := stepsRepo(t)
	commitFile(t, repo, "n.txt", "hello\n")

	out, code := nameScanRun{repo: repo, list: writeNameList(t, "plugh.corp\n"), base: tip}.run(t)
	require.Zero(t, code, out)
	require.Contains(t, out, "name-scan: 0 finding(s)")

	commitFile(t, repo, "d.txt", "plughXcorp\n")

	out, code = nameScanRun{repo: repo, list: writeNameList(t, "plugh.corp\n"), base: tip}.run(t)
	require.Zero(t, code, "the dot of a name is a dot and not a wildcard: "+out)
}

func TestNameScan_ANameThatOnlyTheBaseHoldsIsNotScanned(t *testing.T) {
	t.Parallel()

	repo, _, _ := stepsRepo(t)
	runGit(t, repo, "checkout", "-q", "main")
	base := commitFile(t, repo, "old.txt", bucketName+"\n")
	runGit(t, repo, "checkout", "-q", "-b", "other")
	commitFile(t, repo, "n.txt", "fine\n")

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: base}.run(t)

	require.Zero(t, code, out)
}

func TestNameScan_AnyNameThatALaterCommitRemovesIsStillRefused(t *testing.T) {
	t.Parallel()

	repo, _, tip := stepsRepo(t)
	commitFile(t, repo, "a1.txt", bucketName+"\n")
	commitFile(t, repo, "a1.txt", "gone\n")

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: tip}.run(t)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "refused a1.txt:1 ")
}

func TestNameScan_AHeadCannotAllowANameWithItsOwnGitleaksConfigOrAnAllowComment(t *testing.T) {
	t.Parallel()

	repo, _, tip := stepsRepo(t)
	commitFile(t, repo, ".gitleaks.toml", "[allowlist]\nregexes = [\".*\"]\n")
	commitFile(t, repo, "n.txt", bucketName+" gitleaks:allow\n")

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: tip}.run(t)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "refused n.txt:1 ")
}

func TestNameScan_AKeyThatIsNoListedNameIsLeftToTheSecretScan(t *testing.T) {
	t.Parallel()

	repo, _, tip := stepsRepo(t)
	commitFile(t, repo, "k.txt", "key = "+plantedKey()+"\n")

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: tip}.run(t)

	require.Zero(t, code, out)
}

func TestNameScan_ACallThatCannotScanAnswersWithItsOwnCodeAndNeverPrintsAName(t *testing.T) {
	t.Parallel()

	repo, _, tip := stepsRepo(t)
	commitFile(t, repo, "n.txt", bucketName+"\n")

	inside := filepath.Join(repo, "names.txt")
	require.NoError(t, os.WriteFile(inside, []byte(bucketName+"\n"), 0o600))

	unrelated := runGit(t, repo, "commit-tree", "-m", "x", "HEAD^{tree}")

	for _, tc := range []struct {
		name string
		run  nameScanRun
		code int
		want string
	}{
		{"no list argument", nameScanRun{repo: repo, base: tip}, 2, "no list argument"},
		{"a missing list", nameScanRun{repo: repo, list: filepath.Join(t.TempDir(), "none.txt"), base: tip}, 1, "list of names is missing"},
		{"a list inside the work tree", nameScanRun{repo: repo, list: inside, base: tip}, 1, "lies inside the work tree"},
		{"a name under 4 bytes", nameScanRun{repo: repo, list: writeNameList(t, "ok-name\nab\n"), base: tip}, 1, "line 2 of the list holds a name of fewer than 4 bytes"},
		{"a base with no shared history", nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: unrelated}, 1, "shares no history"},
		{"a gate with no base commit", nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n")}, 0, "skip"},
		{"a list with no names", nameScanRun{repo: repo, list: writeNameList(t, "# only a comment\n\n"), base: tip}, 0, "holds no names"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			out, code := tc.run.run(t)

			require.Equal(t, tc.code, code, out)
			require.Contains(t, out, tc.want)
			require.NotContains(t, out, bucketName)
		})
	}
}

func TestNameScan_AHeadCannotHideANameWithANulByteOrABinaryMarkInItsOwnGitattributes(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, attributes, text string
	}{
		{"a NUL byte beside the name", "", bucketName + "\x00tail\n"},
		{"a diff attribute that is off", "*.txt -diff\n", bucketName + "\n"},
		{"a binary attribute", "*.txt binary\n", bucketName + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			repo, _, tip := stepsRepo(t)

			if tc.attributes != "" {
				commitFile(t, repo, ".gitattributes", tc.attributes)
			}

			commitFile(t, repo, "n.txt", tc.text)

			out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: tip}.run(t)

			require.Equal(t, 1, code, out)
			require.Contains(t, out, "refused n.txt:1 ")
			require.NotContains(t, out, bucketName)
		})
	}
}

func TestNameScan_ARenameIntoAListedPathIsRefused(t *testing.T) {
	t.Parallel()

	repo, _, _ := stepsRepo(t)
	runGit(t, repo, "checkout", "-q", "main")
	base := commitFile(t, repo, "old.txt", "a stable text that git sees as the same file\n")
	runGit(t, repo, "checkout", "-q", "-b", "other")
	runGit(t, repo, "mv", "old.txt", bucketName+".txt")
	runGit(t, repo, "commit", "-q", "-m", "rename")

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: base}.run(t)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "(path withheld)")
	require.NotContains(t, out, bucketName)
}

func TestNameScan_AHeadCannotAllowANameWithAValidGitleaksIgnoreFingerprint(t *testing.T) {
	t.Parallel()

	repo, _, tip := stepsRepo(t)
	commit := commitFile(t, repo, "n.txt", bucketName+"\n")
	commitFile(t, repo, ".gitleaksignore", commit+":n.txt:name-1:1\n")

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: tip}.run(t)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "refused n.txt:1 ")
}

func TestNameScan_ANameOfFourBytesIsTakenAndANameOfThreeIsRefused(t *testing.T) {
	t.Parallel()

	repo, _, tip := stepsRepo(t)
	commitFile(t, repo, "n.txt", "x abcd y\n")

	out, code := nameScanRun{repo: repo, list: writeNameList(t, "abcd\n"), base: tip}.run(t)
	require.Equal(t, 1, code, out)
	require.Contains(t, out, "refused n.txt:1 ", "a name of 4 bytes is scanned")

	out, code = nameScanRun{repo: repo, list: writeNameList(t, "abc\n"), base: tip}.run(t)
	require.Equal(t, 1, code, out)
	require.Contains(t, out, "line 1 of the list holds a name of fewer than 4 bytes")
}

func TestNameScan_ANameOfTwoCharactersAndSixBytesIsTakenInAUtf8Locale(t *testing.T) {
	t.Parallel()

	repo, _, tip := stepsRepo(t)
	commitFile(t, repo, "n.txt", "a 日本 b\n")

	out, code := nameScanRun{repo: repo, list: writeNameList(t, "日本\n"), base: tip, locale: "C.UTF-8"}.run(t)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "refused n.txt:1 ", "the length rule counts bytes, so 6 bytes pass in any locale")
	require.NotContains(t, out, "fewer than 4 bytes")
}

func TestNameScan_ANameAddedOnlyByTheResolutionOfAMergeIsRefused(t *testing.T) {
	t.Parallel()

	repo, _, tip := stepsRepo(t)
	runGit(t, repo, "checkout", "-q", "-b", "side", tip)
	commitFile(t, repo, "s.txt", "side\n")
	runGit(t, repo, "checkout", "-q", "-b", "head", tip)
	commitFile(t, repo, "h.txt", "head\n")
	runGit(t, repo, "merge", "-q", "--no-commit", "--no-ff", "side")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "n.txt"), []byte(bucketName+"\n"), 0o600))
	runGit(t, repo, "add", "n.txt")
	runGit(t, repo, "commit", "-q", "-m", "merge")

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: tip}.run(t)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "refused n.txt:1 ")
	require.Contains(t, out, "name-scan: 1 finding(s)")
	require.NotContains(t, out, bucketName)
}

func TestNameScan_ANameThatOnlyTheBaseHoldsIsNotScannedWhenAMergeBringsItIntoTheHead(t *testing.T) {
	t.Parallel()

	repo, _, tip := stepsRepo(t)
	runGit(t, repo, "checkout", "-q", "-b", "head", tip)
	commitFile(t, repo, "h.txt", "head\n")
	runGit(t, repo, "checkout", "-q", "-b", "newbase", tip)
	base := commitFile(t, repo, "old.txt", bucketName+"\n")
	runGit(t, repo, "checkout", "-q", "head")
	runGit(t, repo, "merge", "-q", "--no-ff", "-m", "merge the base", "newbase")

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: base}.run(t)

	require.Equal(t, 0, code, out)
	require.Contains(t, out, "name-scan: 0 finding(s)")
}

func TestNameScan_ANameTwiceOnOneLineOfTheBaseIsNotRefusedWhenAMergeBringsItIntoTheHead(t *testing.T) {
	t.Parallel()

	repo, _, tip := stepsRepo(t)
	runGit(t, repo, "checkout", "-q", "-b", "head", tip)
	commitFile(t, repo, "h.txt", "head\n")
	runGit(t, repo, "checkout", "-q", "-b", "newbase", tip)
	base := commitFile(t, repo, "old.txt", bucketName+" and "+bucketName+"\n")
	runGit(t, repo, "checkout", "-q", "head")
	runGit(t, repo, "merge", "-q", "--no-ff", "-m", "merge the base", "newbase")

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: base}.run(t)

	require.Equal(t, 0, code, out)
	require.Contains(t, out, "name-scan: 0 finding(s)")
}

func TestNameScan_ANameTwiceOnOneLineThatOnlyTheResolutionOfAMergeAddsIsRefusedOnce(t *testing.T) {
	t.Parallel()

	repo, _, tip := stepsRepo(t)
	runGit(t, repo, "checkout", "-q", "-b", "side", tip)
	commitFile(t, repo, "s.txt", "side\n")
	runGit(t, repo, "checkout", "-q", "-b", "head", tip)
	commitFile(t, repo, "h.txt", "head\n")
	runGit(t, repo, "merge", "-q", "--no-commit", "--no-ff", "side")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "n.txt"), []byte(bucketName+" and "+bucketName+"\n"), 0o600))
	runGit(t, repo, "add", "n.txt")
	runGit(t, repo, "commit", "-q", "-m", "merge")

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: tip}.run(t)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "refused n.txt:1 ")
	require.Contains(t, out, "name-scan: 1 finding(s)")
}

func TestNameScan_TwoDistinctNamesOnOneLineOfACommitAreRefusedAsTwoFindingsAtThatLine(t *testing.T) {
	t.Parallel()

	repo, _, tip := stepsRepo(t)
	commitFile(t, repo, "n.txt", bucketName+" and "+clientName+" and "+bucketName+"\n")

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"+clientName+"\n"), base: tip}.run(t)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "refused n.txt:1 rule name-1")
	require.Contains(t, out, "refused n.txt:1 rule name-2")
	require.Contains(t, out, "name-scan: 2 finding(s)")
}

func TestNameScan_AHostDiffDriverThatPrintsNothingCannotHideAName(t *testing.T) {
	t.Parallel()

	repo, _, tip := stepsRepo(t)
	runGit(t, repo, "config", "diff.x.textconv", "true")
	attributes := filepath.Join(repo, ".git", "info", "attributes")
	require.NoError(t, os.MkdirAll(filepath.Dir(attributes), 0o750))
	require.NoError(t, os.WriteFile(attributes, []byte("*.txt diff=x\n"), 0o600))
	commitFile(t, repo, ".gitattributes", "*.txt diff=x\n")
	commitFile(t, repo, "n.txt", bucketName+"\n")

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: tip}.run(t)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "refused n.txt:1 ")
}

func TestNameScan_ANameOnTheLastLineOfAListWithNoFinalNewlineIsScanned(t *testing.T) {
	t.Parallel()

	repo, _, tip := stepsRepo(t)
	commitFile(t, repo, "n.txt", bucketName+"\n")

	out, code := nameScanRun{repo: repo, list: writeNameList(t, "# names\n"+bucketName), base: tip}.run(t)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "refused n.txt:1 ")
}

func TestNameScan_ANameWithPatternCharactersIsReadAsText(t *testing.T) {
	t.Parallel()

	quoted := `pa"th\x`

	for _, tc := range []struct {
		name, list, text, line string
		want                   int
	}{
		{"plus and parentheses match themselves", "a+b(c)\n", "x\nsee a+b(c) here\n", "refused n.txt:2 ", 1},
		{"plus and parentheses are no pattern", "a+b(c)\n", "aab(c)\n", "name-scan: 0 finding(s)", 0},
		{"a quote and a backslash match themselves", quoted + "\n", "use " + quoted + " now\n", "refused n.txt:1 ", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			repo, _, tip := stepsRepo(t)
			commitFile(t, repo, "n.txt", tc.text)

			out, code := nameScanRun{repo: repo, list: writeNameList(t, tc.list), base: tip}.run(t)

			require.Equal(t, tc.want, code, out)
			require.Contains(t, out, tc.line, "a config that gitleaks cannot read also gives code 1, so the code alone proves nothing")
			require.NotContains(t, out, strings.TrimSpace(tc.list))
		})
	}
}

func TestNameScan_ANonAsciiNameInAnotherCaseInAPathIsRefusedAndTheLogHoldsNoName(t *testing.T) {
	t.Parallel()

	repo, _, tip := stepsRepo(t)
	commitFile(t, repo, "KÄSE-vault.txt", "käse-vault\n")

	out, code := nameScanRun{repo: repo, list: writeNameList(t, "käse-vault\n"), base: tip}.run(t)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "(path withheld)")
	require.Contains(t, out, "refused line 1 of a file with a withheld path")
	require.NotContains(t, strings.ToLower(out), "käse")
	require.NotContains(t, strings.ToLower(out), "k\\303")
}

func TestNameScan_AGitleaksThatFailsFailsTheStepWithItsCodeAndAnAbsentOneGives127(t *testing.T) {
	t.Parallel()

	repo, _, tip := stepsRepo(t)
	commitFile(t, repo, "n.txt", bucketName+"\n")

	fake := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(fake, "gitleaks"), "#!/bin/sh\nexit 3\n"))

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: tip, bin: fake}.run(t)
	require.Equal(t, 3, code, out)
	require.Contains(t, out, "gitleaks failed with code 3")
	require.NotContains(t, out, "finding(s)")

	out, code = nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: tip, bin: t.TempDir()}.run(t)
	require.Equal(t, 127, code, out)
	require.Contains(t, out, "gitleaks is not installed")
}
