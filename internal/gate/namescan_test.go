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

// nameTwice is a text that holds the name twice.
func nameTwice() string {
	return "see " + bucketName + " and again " + bucketName + " here"
}

// nameBaseMerge makes a head that merges a base, which holds old.txt with the text, into itself. It returns the scan of the merge.
func nameBaseMerge(t *testing.T, text string) (string, int) {
	t.Helper()

	repo, _, tip := stepsRepo(t)
	runGit(t, repo, "checkout", "-q", "-b", "head", tip)
	commitFile(t, repo, "h.txt", "head\n")
	runGit(t, repo, "checkout", "-q", "-b", "newbase", tip)
	base := commitFile(t, repo, "old.txt", text)
	runGit(t, repo, "checkout", "-q", "head")
	runGit(t, repo, "merge", "-q", "--no-ff", "-m", "merge the base", "newbase")

	return nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: base}.run(t)
}

// nameMergeRepo makes a head and a side branch, and starts a merge of the side into the head with no commit. The function before runs on the head first.
// It returns the repository and the base commit.
func nameMergeRepo(t *testing.T, before func(repo string)) (repo, base string) {
	t.Helper()

	repo, _, tip := stepsRepo(t)
	runGit(t, repo, "checkout", "-q", "-b", "side", tip)
	commitFile(t, repo, "s.txt", "side\n")
	runGit(t, repo, "checkout", "-q", "-b", "head", tip)
	commitFile(t, repo, "h.txt", "head\n")

	if before != nil {
		before(repo)
	}

	runGit(t, repo, "merge", "-q", "--no-commit", "--no-ff", "side")

	return repo, tip
}

// commitResolution writes n.txt with the text and commits the pending merge.
func commitResolution(t *testing.T, repo, text string) {
	t.Helper()

	require.NoError(t, os.WriteFile(filepath.Join(repo, "n.txt"), []byte(text), 0o600))
	runGit(t, repo, "add", "n.txt")
	runGit(t, repo, "commit", "-q", "-m", "merge")
}

// nameRecord is a report line of the name scan for a content finding of the commit: kind, rule, commit, line, column, file.
func nameRecord(commit string) string {
	return "C\tname-1\t" + commit + "\t1\t5\tn.txt\n"
}

// twoCallRepo makes a head that merges a base, and returns the repository, the base commit and the head.
func twoCallRepo(t *testing.T) (repo, base, head string) {
	t.Helper()

	repo, _, tip := stepsRepo(t)
	runGit(t, repo, "checkout", "-q", "-b", "head", tip)
	commitFile(t, repo, "h.txt", "head\n")
	runGit(t, repo, "checkout", "-q", "-b", "newbase", tip)
	base = commitFile(t, repo, "old.txt", "plain\n")
	runGit(t, repo, "checkout", "-q", "head")
	runGit(t, repo, "merge", "-q", "--no-ff", "-m", "merge the base", "newbase")

	return repo, base, runGit(t, repo, "rev-parse", "HEAD")
}

func TestNameScan_ANameTwiceInOneBase64TokenOfTheBaseIsNotRefusedWhenAMergeBringsItIntoTheHead(t *testing.T) {
	t.Parallel()

	out, code := nameBaseMerge(t, "payload = "+base64Token(nameTwice())+"\n")

	require.Equal(t, 0, code, "the two matches inside one token have one line and one column, and the base holds them: %s", out)
	require.Contains(t, out, "name-scan: 0 finding(s)")
}

func TestNameScan_ANameTwiceInOneHexTokenOfTheBaseIsNotRefusedWhenAMergeBringsItIntoTheHead(t *testing.T) {
	t.Parallel()

	out, code := nameBaseMerge(t, "payload = "+hexToken(nameTwice())+"\n")

	require.Equal(t, 0, code, out)
	require.Contains(t, out, "name-scan: 0 finding(s)")
}

func TestNameScan_TwoBase64TokensOfTheBaseAreNotRefusedWhenAMergeBringsThemIntoTheHead(t *testing.T) {
	t.Parallel()

	line := "first = " + base64Token("one holds "+bucketName+" for a while") + " second = " + base64Token("two holds "+bucketName+" for a while") + "\n"
	out, code := nameBaseMerge(t, line)

	require.Equal(t, 0, code, "the control: two tokens on one line differ in their column: %s", out)
	require.Contains(t, out, "name-scan: 0 finding(s)")
}

func TestNameScan_ANameTwiceInOneBase64TokenThatOnlyTheResolutionAddsIsRefusedOnce(t *testing.T) {
	t.Parallel()

	repo, base := nameMergeRepo(t, nil)
	commitResolution(t, repo, "payload = "+base64Token(nameTwice())+"\n")

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: base}.run(t)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "refused n.txt:1 ")
	require.Contains(t, out, "name-scan: 1 finding(s)")
}

func TestNameScan_ANameTwiceInOneBase64TokenOfTheBaseIsNotRefusedWhenTheBaseIsTheFirstParent(t *testing.T) {
	t.Parallel()

	repo, _, tip := stepsRepo(t)
	runGit(t, repo, "checkout", "-q", "-b", "newbase", tip)
	base := commitFile(t, repo, "old.txt", "payload = "+base64Token(nameTwice())+"\n")
	runGit(t, repo, "checkout", "-q", "-b", "head", tip)
	commitFile(t, repo, "h.txt", "head\n")
	runGit(t, repo, "checkout", "-q", "newbase")
	runGit(t, repo, "merge", "-q", "--no-ff", "-m", "merge the head into the base", "head")

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: base}.run(t)

	require.Equal(t, 0, code, "the base is the first parent: the patch against the other parent holds the token and the first-parent patch does not: %s", out)
	require.Contains(t, out, "name-scan: 0 finding(s)")
}

func TestNameScan_APathWithTwoHunksOfTheBaseIsNotRefusedWhenAMergeBringsItIntoTheHead(t *testing.T) {
	t.Parallel()

	repo, _, tip := stepsRepo(t)
	runGit(t, repo, "checkout", "-q", "-b", "start", tip)
	file := bucketName + ".txt"
	commitFile(t, repo, file, "l1\nl2\nl3\nl4\nl5\nl6\nl7\n")
	runGit(t, repo, "checkout", "-q", "-b", "head")
	commitFile(t, repo, "h.txt", "head\n")
	runGit(t, repo, "checkout", "-q", "-b", "newbase", "start")
	base := commitFile(t, repo, file, "L1\nl2\nl3\nl4\nl5\nl6\nL7\n")
	runGit(t, repo, "checkout", "-q", "head")
	runGit(t, repo, "merge", "-q", "--no-ff", "-m", "merge the base", "newbase")

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: base}.run(t)

	require.Equal(t, 0, code, "the base changes the file in two places, so the patch against the head holds two path findings of one file: %s", out)
	require.Contains(t, out, "name-scan: 0 finding(s)")
}

func TestNameScan_ARangeWithAMergeAndAFindingCallsTheScannerTwiceWithTheSameFlags(t *testing.T) {
	t.Parallel()

	repo, base, head := twoCallRepo(t)
	record := nameRecord(head)
	stub := newReportStub(t, []string{record + record, record}, nil)

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: base, bin: stub.bin}.run(t)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "refused n.txt:1 rule name-1")
	require.Equal(t, 2, stub.count(t))

	first, second := stub.call(t, 1), stub.call(t, 2)

	require.Equal(t, "--diff-merges=separate --text --no-textconv --no-renames "+base+"..HEAD", first.logOpts)
	require.Equal(t, "--merges --diff-merges=first-parent --text --no-textconv --no-renames "+base+"..HEAD", second.logOpts)
	require.Equal(t, first.rest, second.rest, "every other argument is the same: the config, the folder, the ignore path and the flags")
	require.Contains(t, first.rest, "--ignore-gitleaks-allow")
	require.Contains(t, first.rest, "--config")
}

func TestNameScan_ARangeWithNoMergeRunsTheScannerOnceEvenWithAFinding(t *testing.T) {
	t.Parallel()

	repo, _, tip := stepsRepo(t)
	head := commitFile(t, repo, "n.txt", "plain\n")
	stub := newReportStub(t, []string{nameRecord(head)}, nil)

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: tip, bin: stub.bin}.run(t)

	require.Equal(t, 1, code, out)
	require.Equal(t, 1, stub.count(t))
}

func TestNameScan_FailsWhenTheSecondScanFailsAndKeepsItsCode(t *testing.T) {
	t.Parallel()

	repo, base, head := twoCallRepo(t)
	stub := newReportStub(t, []string{nameRecord(head)}, map[int]int{2: 3})

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: base, bin: stub.bin}.run(t)

	require.Equal(t, 3, code, out)
	require.Contains(t, out, "gitleaks failed with code 3")
	require.Equal(t, 2, stub.count(t))
}

func TestNameScan_FailsWhenTheSecondScanExitsZeroAndWritesNoReport(t *testing.T) {
	t.Parallel()

	repo, base, head := twoCallRepo(t)
	stub := newReportStub(t, []string{nameRecord(head) + nameRecord(head)}, nil)

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: base, bin: stub.bin}.run(t)

	require.Equal(t, 1, code, "a scan that ran writes a report file, so a missing file is a scan that did not run: %s", out)
	require.Contains(t, out, "the second scan wrote no report")
	require.NotContains(t, out, "finding(s)")
	require.Equal(t, 2, stub.count(t))
}

func TestNameScan_ARangeWithAMergeAndNoFindingRunsTheScannerOnce(t *testing.T) {
	t.Parallel()

	repo, base, _ := twoCallRepo(t)
	stub := newReportStub(t, []string{"\n"}, nil)

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: base, bin: stub.bin}.run(t)

	require.Equal(t, 0, code, out)
	require.Contains(t, out, "name-scan: 0 finding(s)")
	require.Equal(t, 1, stub.count(t), "gitleaks writes one empty line when it finds nothing, and that is no finding")
}

func TestNameScan_ANameOnceThatOnlySomeParentsHoldInAMergeOfThreeParentsIsNotRefused(t *testing.T) {
	t.Parallel()

	repo, _, tip := stepsRepo(t)
	runGit(t, repo, "checkout", "-q", "-b", "newbase", tip)
	base := commitFile(t, repo, "old.txt", bucketName+"\n")
	runGit(t, repo, "checkout", "-q", "-b", "side1", tip)
	commitFile(t, repo, "s1.txt", "side one\n")
	runGit(t, repo, "checkout", "-q", "-b", "head", tip)
	commitFile(t, repo, "h.txt", "head\n")
	runGit(t, repo, "merge", "-q", "--no-ff", "-m", "merge the base and a side", "newbase", "side1")
	require.Len(t, strings.Fields(runGit(t, repo, "rev-list", "--parents", "-n", "1", "HEAD")), 4, "the control: the head is a merge of three parents")

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: base}.run(t)

	require.Equal(t, 0, code, "the name is in two of the three patches: the base does not add it, so it is not new in the merge: %s", out)
	require.Contains(t, out, "name-scan: 0 finding(s)")
}

func TestNameScan_FailsWhenTheSecondScanHoldsARecordThatTheFirstLacks(t *testing.T) {
	t.Parallel()

	repo, base, head := twoCallRepo(t)
	other := "C\tname-1\t" + head + "\t9\t5\tn.txt\n"
	stub := newReportStub(t, []string{nameRecord(head) + nameRecord(head), other}, nil)

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: base, bin: stub.bin}.run(t)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "the two scans disagree")
	require.NotContains(t, out, "finding(s)")
}

func TestNameScan_FailsWhenGitCannotListTheMergesOfTheRange(t *testing.T) {
	t.Parallel()

	repo, _, tip := stepsRepo(t)
	head := commitFile(t, repo, "n.txt", "plain\n")
	stub := newReportStub(t, []string{nameRecord(head)}, nil)
	stub.failMergeList(t)

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: tip, bin: stub.bin}.run(t)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "git could not list the merge commits")
	require.Contains(t, out, "forced failure", "the error of git is not hidden")
	require.Equal(t, 1, stub.count(t))
}

func TestNameScan_ANameThatOnlyTheResolutionAddsToAMergeOfThreeParentsIsRefused(t *testing.T) {
	t.Parallel()

	repo, _, tip := stepsRepo(t)
	runGit(t, repo, "checkout", "-q", "-b", "side1", tip)
	commitFile(t, repo, "s1.txt", "side one\n")
	runGit(t, repo, "checkout", "-q", "-b", "side2", tip)
	commitFile(t, repo, "s2.txt", "side two\n")
	runGit(t, repo, "checkout", "-q", "-b", "head", tip)
	commitFile(t, repo, "h.txt", "head\n")
	runGit(t, repo, "merge", "-q", "--no-commit", "--no-ff", "side1", "side2")
	commitResolution(t, repo, bucketName+"\n")
	require.Len(t, strings.Fields(runGit(t, repo, "rev-list", "--parents", "-n", "1", "HEAD")), 4, "the control: the head is a merge of three parents")

	out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: tip}.run(t)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "refused n.txt:1 ")
	require.Contains(t, out, "name-scan: 1 finding(s)")
}

func TestNameScan_AMergeResolutionNameStaysRefusedWhenTheHeadAddsAGitleaksTomlOrAnAllowComment(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		before func(repo string)
		text   string
		after  func(repo, merge string)
	}{
		"a .gitleaks.toml that allows every line": {
			before: func(repo string) { commitFile(t, repo, ".gitleaks.toml", "[allowlist]\nregexes = [\".*\"]\n") },
			text:   bucketName + "\n",
		},
		"a .gitleaksignore with the fingerprint of the name": {
			text:  bucketName + "\n",
			after: func(repo, merge string) { commitFile(t, repo, ".gitleaksignore", merge+":n.txt:name-1:1\n") },
		},
		"a gitleaks:allow comment on the line": {text: bucketName + " gitleaks:allow\n"},
	} {
		repo, base := nameMergeRepo(t, c.before)
		commitResolution(t, repo, c.text)

		if c.after != nil {
			c.after(repo, runGit(t, repo, "rev-parse", "HEAD"))
		}

		out, code := nameScanRun{repo: repo, list: writeNameList(t, bucketName+"\n"), base: base}.run(t)

		require.Equal(t, 1, code, "%s does not hide the name that the resolution adds: %s", name, out)
		require.Contains(t, out, "refused n.txt:1 ", name)
	}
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
