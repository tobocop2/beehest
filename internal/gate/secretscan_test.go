package gate

import (
	"encoding/base64"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
)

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

// runGit runs git in the repository and returns its trimmed output.
func runGit(t *testing.T, repo string, args ...string) string {
	t.Helper()

	out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput() //nolint:gosec // test helper
	require.NoError(t, err, string(out))

	return strings.TrimSpace(string(out))
}

// commitFile commits a file with the text on the branch that is checked out, and returns the new head.
func commitFile(t *testing.T, repo, name, text string) string {
	t.Helper()

	require.NoError(t, os.WriteFile(filepath.Join(repo, name), []byte(text), 0o600))
	runGit(t, repo, "add", name)
	runGit(t, repo, "commit", "-q", "-m", "add "+name)

	return runGit(t, repo, "rev-parse", "HEAD")
}

// scanRepo makes a repository whose main holds a file and the files of onMain, and checks out a new branch. It returns the repository and the tip of main.
func scanRepo(t *testing.T, onMain map[string]string) (repo, tip string) {
	t.Helper()

	repo = t.TempDir()
	runGit(t, repo, "init", "-q", "-b", "main")
	commitFile(t, repo, "a.txt", "one\n")

	for name, text := range onMain {
		commitFile(t, repo, name, text)
	}

	tip = runGit(t, repo, "rev-parse", "HEAD")
	runGit(t, repo, "checkout", "-q", "-b", "feature")

	return repo, tip
}

// scannerStub is a gitleaks that records each call and its arguments, and exits with a code of its own.
type scannerStub struct {
	bin, calls, args string
}

// newScannerStub writes a gitleaks into a folder of its own. It appends a line to the calls file, and each argument as a line to the args file, then exits with rc.
func newScannerStub(t *testing.T, rc int) scannerStub {
	t.Helper()

	root := t.TempDir()
	stub := scannerStub{bin: filepath.Join(root, "bin"), calls: filepath.Join(root, "calls"), args: filepath.Join(root, "args")}

	require.NoError(t, os.MkdirAll(stub.bin, 0o750))

	text := "#!/bin/sh\necho x >> " + model.ShellQuote(stub.calls) + "\nfor a in \"$@\"; do echo \"$a\"; done >> " + model.ShellQuote(stub.args) + "\nexit " + strconv.Itoa(rc) + "\n"
	require.NoError(t, exectest.Write(filepath.Join(stub.bin, "gitleaks"), text))

	return stub
}

// count is how many times the stub ran.
func (s scannerStub) count(t *testing.T) int {
	t.Helper()

	return strings.Count(readOrEmpty(t, s.calls), "x")
}

// argv is the arguments of every call, one on each line.
func (s scannerStub) argv(t *testing.T) []string {
	t.Helper()

	text := strings.TrimSuffix(readOrEmpty(t, s.args), "\n")
	if text == "" {
		return nil
	}

	return strings.Split(text, "\n")
}

// readOrEmpty reads a file of the test. A file that does not exist is an empty text.
func readOrEmpty(t *testing.T, path string) string {
	t.Helper()

	text, err := os.ReadFile(path) //nolint:gosec // a file of the test
	if err != nil {
		require.ErrorIs(t, err, os.ErrNotExist)
	}

	return string(text)
}

// probeJob runs the job text of a gate in a real shell, with the stub first on the PATH. It returns the log and the exit code of the job.
func probeJob(t *testing.T, stub scannerStub, project model.Project, repo, head, base, baseSHA string) (log string, code int) {
	t.Helper()

	exectest.RequireFlock(t)

	root := t.TempDir()
	command := hostCommand(project, nil, jobSource{from: repo, cloneURL: repo}, head, root+"/beehest-gate-demo-"+head, base, baseSHA)
	job := exec.CommandContext(t.Context(), "sh", "-c", command) //nolint:gosec // the job text under test
	job.Env = []string{jobPath(stub.bin, "/usr/bin", "/bin"), "HOME=" + t.TempDir()}

	out, err := job.CombinedOutput()
	if err != nil {
		var exit *exec.ExitError

		require.ErrorAs(t, err, &exit, string(out))

		return string(out), exit.ExitCode()
	}

	return string(out), 0
}

// scanScript runs scripts/secret-scan.sh in the repository, with the base commit and the PATH. It returns the output and the exit code.
func scanScript(t *testing.T, repo, baseSHA, path string) (string, int) {
	t.Helper()

	step := exec.CommandContext(t.Context(), "sh", projectScript(t, "secret-scan.sh")) //nolint:gosec // the script under test
	step.Dir = repo
	tmp := t.TempDir()
	step.Env = scriptEnv(t, "BEEHEST_BASE_SHA="+baseSHA, "PATH="+path, "TMPDIR="+tmp)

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

func TestGate_AProjectWithNoScanStepRunsNoScan(t *testing.T) {
	t.Parallel()

	repo, head, tip := stepsRepo(t)
	project := stepList(model.GateSpec{Name: "alpha", Command: "true"})

	for label, c := range map[string]struct{ base, sha string }{"a candidate head": {"main", tip}, "a landing gate": {"", ""}} {
		stub := newScannerStub(t, 1)
		log, code := probeJob(t, stub, project, repo, head, c.base, c.sha)

		require.Zero(t, stub.count(t), "%s: the engine never calls the scanner", label)
		require.Zero(t, code, "%s: a scanner that would fail does not fail the job. Log: %s", label, log)
		require.NotContains(t, log, stepMarker+" secret-scan", label)
	}
}

func TestGate_AStepThatCallsTheScannerReachesTheStubOfTheProbe(t *testing.T) {
	t.Parallel()

	repo, head, tip := stepsRepo(t)
	stub := newScannerStub(t, 1)
	project := stepList(model.GateSpec{Name: "alpha", Command: "gitleaks version"})

	_, code := probeJob(t, stub, project, repo, head, "main", tip)

	require.Equal(t, 1, stub.count(t), "the control: a call of the project reaches the stub, so a zero count above is a real zero")
	require.Equal(t, 1, code, "the control: the step takes the code of the scanner")
}

func TestGate_AProjectThatListsAScanStepRunsItWithTheBaseCommitAndAFailedScanFailsTheGate(t *testing.T) {
	t.Parallel()

	repo, head, tip := stepsRepo(t)
	stub := newScannerStub(t, 0)

	for _, c := range []struct {
		name string
		rc   int
		want Status
		exit int
	}{{"a clean scan", 0, StatusPass, 0}, {"a failed scan", 3, StatusFail, 1}} {
		project := stepList(
			model.GateSpec{Name: "alpha", Command: "true"},
			model.GateSpec{Name: "secret-scan", Command: `echo "scan base=[$BEEHEST_BASE_SHA]"; exit ` + strconv.Itoa(c.rc)},
		)

		log, code := probeJob(t, stub, project, repo, head, "main", tip)
		steps := stepMarkerResults(log[max(0, len(log)-logTailSize):], project)

		require.Len(t, steps, 2, c.name)
		require.Equal(t, c.want, steps[1].Status, "%s: %s", c.name, log)
		require.Equal(t, c.rc, steps[1].RC, c.name)
		require.Contains(t, steps[1].Output, "scan base=["+tip+"]", "%s: the step gets the base commit", c.name)
		require.Equal(t, c.exit, code, "%s: a failed step fails the job", c.name)
		require.Zero(t, stub.count(t), "%s: the engine adds no scanner call of its own", c.name)
	}
}

func TestSecretScanScript_FailsAPlantedKeyInTheCandidateDiffAndPassesACleanOne(t *testing.T) {
	t.Parallel()

	path := gitleaksFolder(t) + ":/usr/bin:/bin"
	key := "aws_access_key_id = " + plantedKey() + "\n"

	cleanRepo, cleanTip := scanRepo(t, nil)
	commitFile(t, cleanRepo, "notes.env", "greeting = hello\n")

	plantedRepo, plantedTip := scanRepo(t, nil)
	commitFile(t, plantedRepo, "settings.env", key)

	baseKeyRepo, baseKeyTip := scanRepo(t, map[string]string{"old.env": key})
	commitFile(t, baseKeyRepo, "notes.env", "greeting = hello\n")

	removedRepo, removedTip := scanRepo(t, nil)
	commitFile(t, removedRepo, "settings.env", key)
	runGit(t, removedRepo, "rm", "-q", "settings.env")
	runGit(t, removedRepo, "commit", "-q", "-m", "remove the key")

	_, code := scanScript(t, cleanRepo, cleanTip, path)
	require.Zero(t, code, "the control: a diff with no key passes")

	_, code = scanScript(t, baseKeyRepo, baseKeyTip, path)
	require.Zero(t, code, "a key that only the base history holds is not in the diff of the candidate")

	out, code := scanScript(t, plantedRepo, plantedTip, path)
	require.Equal(t, 1, code, "the planted key in the diff fails the scan: %s", out)

	out, code = scanScript(t, removedRepo, removedTip, path)
	require.Equal(t, 1, code, "a key that a later commit of the branch removes is still in the history of the candidate: %s", out)
}

func TestSecretScanScript_AnEmptyBaseRunsNoScannerAndExitsZero(t *testing.T) {
	t.Parallel()

	repo, _ := scanRepo(t, nil)
	commitFile(t, repo, "settings.env", "aws_access_key_id = "+plantedKey()+"\n")

	stub := newScannerStub(t, 1)
	out, code := scanScript(t, repo, "", stub.bin+":/usr/bin:/bin")

	require.Zero(t, code, out)
	require.Zero(t, stub.count(t), "a sync head, a landing gate and a local gate have no base, so no scan")
}

func TestSecretScanScript_ABaseWithNoSharedHistoryFailsAndRunsNoScanner(t *testing.T) {
	t.Parallel()

	repo, tip := scanRepo(t, nil)
	runGit(t, repo, "checkout", "-q", "--orphan", "unrelated")
	runGit(t, repo, "rm", "-q", "-rf", ".")
	commitFile(t, repo, "other.txt", "unrelated history\n")

	stub := newScannerStub(t, 0)
	out, code := scanScript(t, repo, tip, stub.bin+":/usr/bin:/bin")

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "shares no history")
	require.Zero(t, stub.count(t), "the scan never runs when no commit range names what the head adds")
}

func TestSecretScanScript_RunsTheScannerOverTheCommitsAfterTheMergeBase(t *testing.T) {
	t.Parallel()

	repo, tip := scanRepo(t, nil)
	commitFile(t, repo, "notes.env", "greeting = hello\n")

	stub := newScannerStub(t, 0)
	out, code := scanScript(t, repo, tip, stub.bin+":/usr/bin:/bin")

	require.Zero(t, code, out)
	require.Equal(t, 1, stub.count(t))
	tmpFolder := regexp.MustCompile(`^/.*/secret-scan\.[A-Za-z0-9]+/`)
	argv := stub.argv(t)

	for i, a := range argv {
		argv[i] = tmpFolder.ReplaceAllString(a, "<tmp>/")
	}

	require.Equal(t, []string{
		"git", "--no-banner", "--gitleaks-ignore-path", "<tmp>/empty", "--ignore-gitleaks-allow", "--exit-code", "0", "--redact=100",
		"--report-format", "template", "--report-template", "<tmp>/template.tpl", "--report-path", "<tmp>/report.txt",
		"--log-opts=--diff-merges=separate --text " + tip + "..HEAD", "<tmp>/empty",
	}, argv)
}

func TestSecretScanScript_FailsAPlantedKeyBesideANulByte(t *testing.T) {
	t.Parallel()

	path := gitleaksFolder(t) + ":/usr/bin:/bin"
	repo, tip := scanRepo(t, nil)
	commitFile(t, repo, "leak.txt", "aws_access_key_id = "+plantedKey()+"\x00tail\n")

	out, code := scanScript(t, repo, tip, path)
	require.Equal(t, 1, code, "a NUL byte beside the key does not hide it: %s", out)
	require.Contains(t, out, "refused leak.txt:1 ")
}

func TestSecretScanScript_FailsAPlantedKeyThatTheHeadAllowsWithItsOwnIgnoreFileConfigOrComment(t *testing.T) {
	t.Parallel()

	path := gitleaksFolder(t) + ":/usr/bin:/bin"
	key := "aws_access_key_id = " + plantedKey()

	ignoreRepo, ignoreTip := scanRepo(t, nil)
	commit := commitFile(t, ignoreRepo, "leak.txt", key+"\n")
	commitFile(t, ignoreRepo, ".gitleaksignore", commit+":leak.txt:aws-access-token:1\n")

	configRepo, configTip := scanRepo(t, nil)
	commitFile(t, configRepo, ".gitleaks.toml", "[allowlist]\nregexes = [\".*\"]\n")
	commitFile(t, configRepo, "leak.txt", key+"\n")

	commentRepo, commentTip := scanRepo(t, nil)
	commitFile(t, commentRepo, "leak.txt", key+" gitleaks:allow\n")

	for name, c := range map[string]struct{ repo, tip string }{
		"a .gitleaksignore with the fingerprint of the key": {ignoreRepo, ignoreTip},
		"a .gitleaks.toml that allows every line":           {configRepo, configTip},
		"a gitleaks:allow comment on the line":              {commentRepo, commentTip},
	} {
		out, code := scanScript(t, c.repo, c.tip, path)
		require.Equal(t, 1, code, "%s does not hide the key: %s", name, out)
		require.Contains(t, out, "refused leak.txt:1 ")
	}
}

func TestSecretScanScript_FailsAPlantedKeyThatAGitattributesFileOfTheHeadHides(t *testing.T) {
	t.Parallel()

	path := gitleaksFolder(t) + ":/usr/bin:/bin"
	key := "aws_access_key_id = " + plantedKey() + "\n"

	for _, c := range []struct {
		name, attributes, attributesAt, keyAt string
	}{
		{"a root file that marks every file -diff", "* -diff\n", ".gitattributes", "leak.txt"},
		{"a root file that marks *.txt binary", "*.txt binary\n", ".gitattributes", "leak.txt"},
		{"a nested file in a folder nobody lists", "* -diff\n", "sub/.gitattributes", "sub/leak.txt"},
		{"a nested binary mark for the key file", "*.env binary\n", "deep/er/.gitattributes", "deep/er/leak.env"},
	} {
		repo, tip := scanRepo(t, nil)

		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(repo, c.attributesAt)), 0o750))
		commitFile(t, repo, c.attributesAt, c.attributes)
		commitFile(t, repo, c.keyAt, key)

		out, code := scanScript(t, repo, tip, path)
		require.Equal(t, 1, code, "%s: the planted key fails the scan: %s", c.name, out)
	}

	clean, cleanTip := scanRepo(t, nil)
	commitFile(t, clean, ".gitattributes", "* -diff\n")
	commitFile(t, clean, "notes.env", "greeting = hello\n")

	out, code := scanScript(t, clean, cleanTip, path)
	require.Zero(t, code, "the control: the same attribute file with no key passes: %s", out)
}

func TestSecretScanScript_PassesAKeyThatTheBaseAlreadyHoldsWhenTheHeadMergesTheBaseIntoItself(t *testing.T) {
	t.Parallel()

	path := gitleaksFolder(t) + ":/usr/bin:/bin"

	repo, _ := scanRepo(t, nil)
	runGit(t, repo, "checkout", "-q", "main")
	tip := commitFile(t, repo, "oldleak.env", "aws_access_key_id = "+plantedKey()+"\n")
	runGit(t, repo, "checkout", "-q", "feature")
	commitFile(t, repo, "feature.txt", "feature\n")

	out, code := scanScript(t, repo, tip, path)
	require.Zero(t, code, "the control: before the merge, the key that only the base holds is not scanned: %s", out)

	runGit(t, repo, "merge", "-q", "--no-ff", "-m", "merge the base into the head", "main")

	out, code = scanScript(t, repo, tip, path)
	require.Zero(t, code, "the merge brings no new key: the key is in the base, so the diff against the feature parent holds it and the diff against the base parent does not: %s", out)
	require.Contains(t, out, "0 finding(s)")
}

func TestSecretScanScript_FailsOnlyTheKeyThatTheResolutionAddsToAMergeOfTheBase(t *testing.T) {
	t.Parallel()

	path := gitleaksFolder(t) + ":/usr/bin:/bin"

	repo, _ := scanRepo(t, nil)
	runGit(t, repo, "checkout", "-q", "main")
	tip := commitFile(t, repo, "oldleak.env", "aws_access_key_id = "+plantedKey()+"\n")
	runGit(t, repo, "checkout", "-q", "feature")
	commitFile(t, repo, "feature.txt", "feature\n")
	runGit(t, repo, "merge", "-q", "--no-commit", "--no-ff", "main")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "resolved.env"), []byte("aws_access_key_id = AKI"+"AQWXRTHBKMCDNPZ2L\n"), 0o600))
	runGit(t, repo, "add", "resolved.env")
	runGit(t, repo, "commit", "-q", "-m", "merge the base with a resolution")

	out, code := scanScript(t, repo, tip, path)
	require.Equal(t, 1, code, "the key that only the resolution adds fails the step: %s", out)
	require.Contains(t, out, "resolved.env:1", "the step names the file of the new key")
	require.NotContains(t, out, "oldleak.env", "the key that the base already holds is not a finding")
	require.NotContains(t, out, "QWXRTHBKMCDNPZ2L", "the step never prints the key")
	require.Contains(t, out, "1 finding(s)")
}

func TestSecretScanScript_FailsAPlantedKeyThatOnlyAMergeCommitHolds(t *testing.T) {
	t.Parallel()

	path := gitleaksFolder(t) + ":/usr/bin:/bin"

	repo, tip := scanRepo(t, nil)
	runGit(t, repo, "checkout", "-q", "-b", "side")
	commitFile(t, repo, "side.txt", "side\n")
	runGit(t, repo, "checkout", "-q", "feature")
	commitFile(t, repo, "feature.txt", "feature\n")
	runGit(t, repo, "merge", "-q", "--no-commit", "--no-ff", "-s", "ours", "side")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "resolved.env"), []byte("aws_access_key_id = "+plantedKey()+"\n"), 0o600))
	runGit(t, repo, "add", "resolved.env")
	runGit(t, repo, "commit", "-q", "-m", "merge side with a resolution")

	out, code := scanScript(t, repo, tip, path)
	require.Equal(t, 1, code, "a key that only the merge commit holds fails the scan: %s", out)

	cleanRepo, cleanTip := scanRepo(t, nil)
	runGit(t, cleanRepo, "checkout", "-q", "-b", "side")
	commitFile(t, cleanRepo, "side.txt", "side\n")
	runGit(t, cleanRepo, "checkout", "-q", "feature")
	commitFile(t, cleanRepo, "feature.txt", "feature\n")
	runGit(t, cleanRepo, "merge", "-q", "--no-ff", "-m", "merge side", "side")

	out, code = scanScript(t, cleanRepo, cleanTip, path)
	require.Zero(t, code, "the control: a merge with no key passes: %s", out)
}

// secondKey is a second key shape that gitleaks reads as a cloud access key.
func secondKey() string {
	return "AKI" + "AQWXRTHBKMCDNPZ2L"
}

// baseHoldingFile makes a repository whose main commits the file with the text after the branch point, and a feature branch with one commit. It returns the repository and the tip of main.
func baseHoldingFile(t *testing.T, name, text string) (repo, tip string) {
	t.Helper()

	repo, _ = scanRepo(t, nil)
	runGit(t, repo, "checkout", "-q", "main")
	tip = commitFile(t, repo, name, text)
	runGit(t, repo, "checkout", "-q", "feature")

	return repo, tip
}

func TestSecretScanScript_PassesTwoKeysOnOneLineThatTheBaseHoldsWhenTheHeadMergesTheBaseIntoItself(t *testing.T) {
	t.Parallel()

	path := gitleaksFolder(t) + ":/usr/bin:/bin"

	repo, tip := baseHoldingFile(t, "old.env", "a = "+plantedKey()+" b = "+secondKey()+"\n")
	commitFile(t, repo, "feature.txt", "feature\n")
	runGit(t, repo, "merge", "-q", "--no-ff", "-m", "merge the base into the head", "main")

	out, code := scanScript(t, repo, tip, path)
	require.Zero(t, code, "two matches on one line of the base are the base's own findings: %s", out)
	require.Contains(t, out, "0 finding(s)")
}

func TestSecretScanScript_RefusesTwoKeysOnOneLineThatOnlyTheResolutionAddsAsOneFinding(t *testing.T) {
	t.Parallel()

	path := gitleaksFolder(t) + ":/usr/bin:/bin"

	repo, tip := baseHoldingFile(t, "old.env", "greeting = hello\n")
	commitFile(t, repo, "feature.txt", "feature\n")
	runGit(t, repo, "merge", "-q", "--no-commit", "--no-ff", "main")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "resolved.env"), []byte("a = "+plantedKey()+" b = "+secondKey()+"\n"), 0o600))
	runGit(t, repo, "add", "resolved.env")
	runGit(t, repo, "commit", "-q", "-m", "merge the base with a resolution")

	out, code := scanScript(t, repo, tip, path)
	require.Equal(t, 1, code, "two keys that only the resolution adds fail the step: %s", out)
	require.Contains(t, out, "resolved.env:1")
	require.Contains(t, out, "1 finding(s)", "the two matches of one line are one finding")
}

func TestSecretScanScript_RefusesTheKeyThatTheHeadAddedBeforeMergingTheBaseAndNotTheKeyOfTheBase(t *testing.T) {
	t.Parallel()

	path := gitleaksFolder(t) + ":/usr/bin:/bin"

	repo, tip := baseHoldingFile(t, "old.env", "aws_access_key_id = "+plantedKey()+"\n")
	commitFile(t, repo, "mine.env", "aws_access_key_id = "+secondKey()+"\n")
	runGit(t, repo, "merge", "-q", "--no-ff", "-m", "merge the base into the head", "main")

	out, code := scanScript(t, repo, tip, path)
	require.Equal(t, 1, code, "the key of the head fails the step: %s", out)
	require.Contains(t, out, "mine.env:1")
	require.NotContains(t, out, "old.env")
	require.Contains(t, out, "1 finding(s)", "the finding is counted at the commit of the head, once")
}

func TestSecretScanScript_ExitsWithTheCodeOfTheScanner(t *testing.T) {
	t.Parallel()

	repo, tip := scanRepo(t, nil)
	commitFile(t, repo, "notes.env", "greeting = hello\n")

	for _, rc := range []int{0, 1, 2} {
		out, code := scanScript(t, repo, tip, newScannerStub(t, rc).bin+":/usr/bin:/bin")

		require.Equal(t, rc, code, out)
	}
}

func TestSecretScanScript_FailsWhenTheScannerIsNotInstalled(t *testing.T) {
	t.Parallel()

	for _, folder := range []string{"/usr/bin", "/bin"} {
		require.NoFileExists(t, filepath.Join(folder, "gitleaks"), "the control: the path of this test holds no scanner")
	}

	repo, tip := scanRepo(t, nil)
	commitFile(t, repo, "notes.env", "greeting = hello\n")

	out, code := scanScript(t, repo, tip, "/usr/bin:/bin")

	require.Equal(t, 127, code, out)
}

// reportStub is a gitleaks that writes the report of the call that it gets, and records the arguments of each call. A call with no report writes none.
type reportStub struct {
	root, bin string
}

// newReportStub writes a gitleaks into a folder of its own. Call n writes reports[n-1] to its report path, and exits with codes[n] (0 when absent).
func newReportStub(t *testing.T, reports []string, codes map[int]int) reportStub {
	t.Helper()

	root := t.TempDir()
	stub := reportStub{root: root, bin: filepath.Join(root, "bin")}

	require.NoError(t, os.MkdirAll(stub.bin, 0o750))

	for i, report := range reports {
		require.NoError(t, os.WriteFile(filepath.Join(root, "report."+strconv.Itoa(i+1)), []byte(report), 0o600))
	}

	for call, code := range codes {
		require.NoError(t, os.WriteFile(filepath.Join(root, "rc."+strconv.Itoa(call)), []byte(strconv.Itoa(code)), 0o600))
	}

	text := "#!/bin/sh\ndir=" + model.ShellQuote(root) + "\n" +
		"echo x >> \"$dir/calls\"\n" +
		"n=$(wc -l < \"$dir/calls\" | tr -d ' ')\n" +
		"for a in \"$@\"; do echo \"$a\"; done > \"$dir/args.$n\"\n" +
		"report=\nprev=\n" +
		"for a in \"$@\"; do\n\t[ \"$prev\" = --report-path ] && report=$a\n\tprev=$a\ndone\n" +
		"[ -f \"$dir/report.$n\" ] && cat \"$dir/report.$n\" > \"$report\"\n" +
		"[ -f \"$dir/rc.$n\" ] && exit \"$(cat \"$dir/rc.$n\")\"\n" +
		"exit 0\n"
	require.NoError(t, exectest.Write(filepath.Join(stub.bin, "gitleaks"), text))

	return stub
}

// failMergeList puts a git in front of the real one. It fails when it is asked for the merge commits of a range, and runs every other command in the real git.
func (s reportStub) failMergeList(t *testing.T) {
	t.Helper()

	realGit, err := exec.LookPath("git")
	require.NoError(t, err)

	text := "#!/bin/sh\nif [ \"$1\" = rev-list ] && [ \"$2\" = --merges ]; then\n\techo 'fatal: forced failure' >&2\n\texit 128\nfi\nexec " + model.ShellQuote(realGit) + " \"$@\"\n"
	require.NoError(t, exectest.Write(filepath.Join(s.bin, "git"), text))
}

// count is how many times the stub ran.
func (s reportStub) count(t *testing.T) int {
	t.Helper()

	return strings.Count(readOrEmpty(t, filepath.Join(s.root, "calls")), "x")
}

// stubCall is the arguments of one call. The log options and the report path are apart, and the temporary folder of the script is named <tmp>.
type stubCall struct {
	logOpts string
	rest    []string
}

// call reads the arguments of call n.
func (s reportStub) call(t *testing.T, n int) stubCall {
	t.Helper()

	lines := strings.Split(strings.TrimSuffix(readOrEmpty(t, filepath.Join(s.root, "args."+strconv.Itoa(n))), "\n"), "\n")
	tmpFolder := regexp.MustCompile(`^/.*/(secret|name)-scan\.[A-Za-z0-9]+/`)
	got := stubCall{}

	for i, a := range lines {
		switch {
		case strings.HasPrefix(a, "--log-opts="):
			got.logOpts = strings.TrimPrefix(a, "--log-opts=")
		case i > 0 && lines[i-1] == "--report-path":
			got.rest = append(got.rest, "<report>")
		default:
			got.rest = append(got.rest, tmpFolder.ReplaceAllString(a, "<tmp>/"))
		}
	}

	return got
}

// mergeRecord is a report line of the secret scan for a finding of the commit: rule, commit, line, column, file.
func mergeRecord(commit string) string {
	return "aws-access-token\t" + commit + "\t1\t5\tn.env\n"
}

// base64Token and hexToken encode the text as one token on a line that the scanners decode.
func base64Token(text string) string {
	return base64.StdEncoding.EncodeToString([]byte(text))
}

func hexToken(text string) string {
	return hex.EncodeToString([]byte(text))
}

// keyTwice is a text that holds the planted key twice.
func keyTwice() string {
	return "a = " + plantedKey() + " b = " + plantedKey()
}

// baseMerge makes a head that merges the base, which holds the file old.env with the text, into itself. The base is the second parent unless baseFirst is set. It returns the scan of the merge.
func baseMerge(t *testing.T, text string, baseFirst bool) (string, int) {
	t.Helper()

	path := gitleaksFolder(t) + ":/usr/bin:/bin"
	repo, tip := baseHoldingFile(t, "old.env", text)
	commitFile(t, repo, "feature.txt", "feature\n")

	if baseFirst {
		runGit(t, repo, "checkout", "-q", "main")
		runGit(t, repo, "merge", "-q", "--no-ff", "-m", "merge the head into the base", "feature")
	} else {
		runGit(t, repo, "merge", "-q", "--no-ff", "-m", "merge the base into the head", "main")
	}

	return scanScript(t, repo, tip, path)
}

// resolutionMerge makes a head that merges the base and adds the file resolved.env with the text in the resolution. It returns the scan of the merge.
func resolutionMerge(t *testing.T, text string) (string, int) {
	t.Helper()

	path := gitleaksFolder(t) + ":/usr/bin:/bin"
	repo, tip := baseHoldingFile(t, "old.env", "greeting = hello\n")
	commitFile(t, repo, "feature.txt", "feature\n")
	runGit(t, repo, "merge", "-q", "--no-commit", "--no-ff", "main")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "resolved.env"), []byte(text), 0o600))
	runGit(t, repo, "add", "resolved.env")
	runGit(t, repo, "commit", "-q", "-m", "merge the base with a resolution")

	return scanScript(t, repo, tip, path)
}

func TestSecretScanScript_PassesAKeyTwiceInOneBase64TokenThatTheBaseHoldsWhenTheHeadMergesTheBaseIntoItself(t *testing.T) {
	t.Parallel()

	out, code := baseMerge(t, "payload = "+base64Token(keyTwice())+"\n", false)

	require.Zero(t, code, "the two matches inside one token have one line and one column, and they are the base's own findings: %s", out)
	require.Contains(t, out, "0 finding(s)")
}

func TestSecretScanScript_PassesAKeyTwiceInOneHexTokenThatTheBaseHoldsWhenTheHeadMergesTheBaseIntoItself(t *testing.T) {
	t.Parallel()

	out, code := baseMerge(t, "payload = "+hexToken(keyTwice())+"\n", false)

	require.Zero(t, code, out)
	require.Contains(t, out, "0 finding(s)")
}

func TestSecretScanScript_PassesTwoBase64TokensThatTheBaseHoldsWhenTheHeadMergesTheBaseIntoItself(t *testing.T) {
	t.Parallel()

	line := "first = " + base64Token("a = "+plantedKey()+" and more text") + " second = " + base64Token("b = "+secondKey()+" and more text") + "\n"
	out, code := baseMerge(t, line, false)

	require.Zero(t, code, "the control: two tokens on one line differ in their column, and the base holds both: %s", out)
	require.Contains(t, out, "0 finding(s)")
}

func TestSecretScanScript_RefusesAKeyTwiceInOneBase64TokenThatOnlyTheResolutionAddsAsOneFinding(t *testing.T) {
	t.Parallel()

	out, code := resolutionMerge(t, "payload = "+base64Token(keyTwice())+"\n")

	require.Equal(t, 1, code, "a token that only the resolution adds is in every patch: %s", out)
	require.Contains(t, out, "resolved.env:1")
	require.Contains(t, out, "1 finding(s)", "the two matches of one token are one finding")
}

func TestSecretScanScript_PassesAKeyTwiceInOneBase64TokenWhenTheBaseIsTheFirstParent(t *testing.T) {
	t.Parallel()

	out, code := baseMerge(t, "payload = "+base64Token(keyTwice())+"\n", true)

	require.Zero(t, code, "the base is the first parent, so the patch against the other parent holds the token and the first-parent patch does not: %s", out)
	require.Contains(t, out, "0 finding(s)")
}

func TestSecretScanScript_ARangeWithAMergeAndAFindingCallsTheScannerTwiceWithTheSameFlags(t *testing.T) {
	t.Parallel()

	repo, tip := baseHoldingFile(t, "old.env", "greeting = hello\n")
	commitFile(t, repo, "feature.txt", "feature\n")
	runGit(t, repo, "merge", "-q", "--no-ff", "-m", "merge the base", "main")
	head := runGit(t, repo, "rev-parse", "HEAD")

	record := mergeRecord(head)
	stub := newReportStub(t, []string{record + record, record}, nil)
	out, code := scanScript(t, repo, tip, stub.bin+":/usr/bin:/bin")

	require.Equal(t, 1, code, "the record is in the first patch once and in the other patch once: %s", out)
	require.Contains(t, out, "refused n.env:1 rule aws-access-token in commit "+head[:12])
	require.Equal(t, 2, stub.count(t))

	first, second := stub.call(t, 1), stub.call(t, 2)

	require.Equal(t, "--diff-merges=separate --text "+tip+"..HEAD", first.logOpts)
	require.Equal(t, "--merges --diff-merges=first-parent --text "+tip+"..HEAD", second.logOpts)
	require.Equal(t, first.rest, second.rest, "every other argument is the same: the folder, the ignore path and the flags")
	require.Contains(t, first.rest, "--ignore-gitleaks-allow")
}

func TestSecretScanScript_ARangeWithNoMergeRunsTheScannerOnceEvenWithAFinding(t *testing.T) {
	t.Parallel()

	repo, tip := scanRepo(t, nil)
	head := commitFile(t, repo, "n.env", "greeting = hello\n")

	stub := newReportStub(t, []string{mergeRecord(head)}, nil)
	out, code := scanScript(t, repo, tip, stub.bin+":/usr/bin:/bin")

	require.Equal(t, 1, code, "a commit with one parent keeps its record: %s", out)
	require.Equal(t, 1, stub.count(t), "the range holds no merge, so no second scan")
}

func TestSecretScanScript_FailsWhenTheSecondScanFailsAndKeepsItsCode(t *testing.T) {
	t.Parallel()

	repo, tip := baseHoldingFile(t, "old.env", "greeting = hello\n")
	commitFile(t, repo, "feature.txt", "feature\n")
	runGit(t, repo, "merge", "-q", "--no-ff", "-m", "merge the base", "main")

	record := mergeRecord(runGit(t, repo, "rev-parse", "HEAD"))
	stub := newReportStub(t, []string{record + record}, map[int]int{2: 3})
	out, code := scanScript(t, repo, tip, stub.bin+":/usr/bin:/bin")

	require.Equal(t, 3, code, out)
	require.Contains(t, out, "gitleaks failed with code 3")
	require.Equal(t, 2, stub.count(t))
}

func TestSecretScanScript_FailsWhenTheSecondScanHoldsARecordThatTheFirstLacks(t *testing.T) {
	t.Parallel()

	repo, tip := baseHoldingFile(t, "old.env", "greeting = hello\n")
	commitFile(t, repo, "feature.txt", "feature\n")
	runGit(t, repo, "merge", "-q", "--no-ff", "-m", "merge the base", "main")

	head := runGit(t, repo, "rev-parse", "HEAD")
	other := "aws-access-token\t" + head + "\t9\t5\tn.env\n"
	stub := newReportStub(t, []string{mergeRecord(head) + mergeRecord(head), other}, nil)
	out, code := scanScript(t, repo, tip, stub.bin+":/usr/bin:/bin")

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "the two scans disagree")
	require.NotContains(t, out, "finding(s)", "the step stops before it counts")
}

func TestSecretScanScript_FailsWhenGitCannotListTheMergesOfTheRange(t *testing.T) {
	t.Parallel()

	repo, tip := scanRepo(t, nil)
	head := commitFile(t, repo, "n.env", "greeting = hello\n")

	stub := newReportStub(t, []string{mergeRecord(head)}, nil)
	stub.failMergeList(t)
	out, code := scanScript(t, repo, tip, stub.bin+":/usr/bin:/bin")

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "git could not list the merge commits")
	require.Contains(t, out, "forced failure", "the error of git is not hidden")
	require.Equal(t, 1, stub.count(t), "no second scan runs")
}

func TestSecretScanScript_FailsWhenTheSecondScanExitsZeroAndWritesNoReport(t *testing.T) {
	t.Parallel()

	repo, tip := baseHoldingFile(t, "old.env", "greeting = hello\n")
	commitFile(t, repo, "feature.txt", "feature\n")
	runGit(t, repo, "merge", "-q", "--no-ff", "-m", "merge the base", "main")

	record := mergeRecord(runGit(t, repo, "rev-parse", "HEAD"))
	stub := newReportStub(t, []string{record + record}, nil)
	out, code := scanScript(t, repo, tip, stub.bin+":/usr/bin:/bin")

	require.Equal(t, 1, code, "a scan that ran writes a report file, so a missing file is a scan that did not run: %s", out)
	require.Contains(t, out, "the second scan wrote no report")
	require.NotContains(t, out, "finding(s)")
	require.Equal(t, 2, stub.count(t))
}

func TestSecretScanScript_ARangeWithAMergeAndNoFindingRunsTheScannerOnce(t *testing.T) {
	t.Parallel()

	repo, tip := baseHoldingFile(t, "old.env", "greeting = hello\n")
	commitFile(t, repo, "feature.txt", "feature\n")
	runGit(t, repo, "merge", "-q", "--no-ff", "-m", "merge the base", "main")

	stub := newReportStub(t, []string{"\n"}, nil)
	out, code := scanScript(t, repo, tip, stub.bin+":/usr/bin:/bin")

	require.Zero(t, code, out)
	require.Contains(t, out, "0 finding(s)")
	require.Equal(t, 1, stub.count(t), "gitleaks writes one empty line when it finds nothing, and that is no finding")
}

func TestSecretScanScript_PassesAKeyOnceThatOnlySomeParentsHoldInAMergeOfThreeParents(t *testing.T) {
	t.Parallel()

	path := gitleaksFolder(t) + ":/usr/bin:/bin"
	repo, _ := scanRepo(t, nil)
	runGit(t, repo, "checkout", "-q", "main")
	tip := commitFile(t, repo, "old.env", "aws_access_key_id = "+plantedKey()+"\n")
	runGit(t, repo, "checkout", "-q", "feature")
	commitFile(t, repo, "feature.txt", "feature\n")
	runGit(t, repo, "checkout", "-q", "-b", "side1")
	commitFile(t, repo, "s1.txt", "side one\n")
	runGit(t, repo, "checkout", "-q", "feature")
	runGit(t, repo, "merge", "-q", "--no-ff", "-m", "merge the base and a side", "main", "side1")
	require.Len(t, strings.Fields(runGit(t, repo, "rev-list", "--parents", "-n", "1", "HEAD")), 4, "the control: the head is a merge of three parents")

	out, code := scanScript(t, repo, tip, path)

	require.Zero(t, code, "the key is in two of the three patches: the base does not add it, so it is not new in the merge: %s", out)
	require.Contains(t, out, "0 finding(s)")
}

// threeParentRepo makes a head with two side branches. It returns the repository and the tip of main.
func threeParentRepo(t *testing.T) (repo, tip string) {
	t.Helper()

	repo, tip = scanRepo(t, nil)
	runGit(t, repo, "checkout", "-q", "-b", "side1")
	commitFile(t, repo, "s1.txt", "side one\n")
	runGit(t, repo, "checkout", "-q", "feature")
	runGit(t, repo, "checkout", "-q", "-b", "side2")
	commitFile(t, repo, "s2.txt", "side two\n")
	runGit(t, repo, "checkout", "-q", "feature")
	commitFile(t, repo, "feature.txt", "feature\n")

	return repo, tip
}

func TestSecretScanScript_RefusesAKeyThatOnlyTheResolutionAddsToAMergeOfThreeParents(t *testing.T) {
	t.Parallel()

	path := gitleaksFolder(t) + ":/usr/bin:/bin"
	repo, tip := threeParentRepo(t)
	runGit(t, repo, "merge", "-q", "--no-commit", "--no-ff", "side1", "side2")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "resolved.env"), []byte("aws_access_key_id = "+plantedKey()+"\n"), 0o600))
	runGit(t, repo, "add", "resolved.env")
	runGit(t, repo, "commit", "-q", "-m", "merge both sides with a resolution")
	require.Len(t, strings.Fields(runGit(t, repo, "rev-list", "--parents", "-n", "1", "HEAD")), 4, "the control: the head is a merge of three parents")

	out, code := scanScript(t, repo, tip, path)

	require.Equal(t, 1, code, "the key is in the patch against each of the three parents: %s", out)
	require.Contains(t, out, "resolved.env:1")
	require.Contains(t, out, "1 finding(s)")
}

func TestSecretScanScript_PassesAKeyTwiceInOneBase64TokenThatTheBaseHoldsInAMergeOfThreeParents(t *testing.T) {
	t.Parallel()

	path := gitleaksFolder(t) + ":/usr/bin:/bin"
	repo, _ := scanRepo(t, nil)
	runGit(t, repo, "checkout", "-q", "main")
	tip := commitFile(t, repo, "old.env", "payload = "+base64Token(keyTwice())+"\n")
	runGit(t, repo, "checkout", "-q", "-b", "side1", "main~1")
	commitFile(t, repo, "s1.txt", "side one\n")
	runGit(t, repo, "checkout", "-q", "-b", "side2", "main~1")
	commitFile(t, repo, "s2.txt", "side two\n")
	runGit(t, repo, "checkout", "-q", "main")
	runGit(t, repo, "merge", "-q", "--no-ff", "-m", "merge both sides into the base", "side1", "side2")
	require.Len(t, strings.Fields(runGit(t, repo, "rev-list", "--parents", "-n", "1", "HEAD")), 4, "the control: the head is a merge of three parents")

	out, code := scanScript(t, repo, tip, path)

	require.Zero(t, code, "the base is the first parent: its patch does not hold the token, and the two other patches do: %s", out)
	require.Contains(t, out, "0 finding(s)")
}

func TestSecretScanScript_RefusesAMergeResolutionKeyWhenTheHeadAddsAGitleaksTomlOrAnAllowComment(t *testing.T) {
	t.Parallel()

	path := gitleaksFolder(t) + ":/usr/bin:/bin"
	key := "aws_access_key_id = " + plantedKey()

	for name, c := range map[string]struct {
		before func(repo string)
		text   string
		after  func(repo, merge string)
	}{
		"a .gitleaks.toml that allows every line": {
			before: func(repo string) { commitFile(t, repo, ".gitleaks.toml", "[allowlist]\nregexes = [\".*\"]\n") },
			text:   key + "\n",
		},
		"a .gitleaksignore with the fingerprint of the key": {
			text: key + "\n",
			after: func(repo, merge string) {
				commitFile(t, repo, ".gitleaksignore", merge+":resolved.env:aws-access-token:1\n")
			},
		},
		"a gitleaks:allow comment on the line": {text: key + " gitleaks:allow\n"},
	} {
		repo, tip := baseHoldingFile(t, "old.env", "greeting = hello\n")
		commitFile(t, repo, "feature.txt", "feature\n")

		if c.before != nil {
			c.before(repo)
		}

		runGit(t, repo, "merge", "-q", "--no-commit", "--no-ff", "main")
		require.NoError(t, os.WriteFile(filepath.Join(repo, "resolved.env"), []byte(c.text), 0o600))
		runGit(t, repo, "add", "resolved.env")
		runGit(t, repo, "commit", "-q", "-m", "merge the base with a resolution")

		if c.after != nil {
			c.after(repo, runGit(t, repo, "rev-parse", "HEAD"))
		}

		out, code := scanScript(t, repo, tip, path)

		require.Equal(t, 1, code, "%s does not hide the key that the resolution adds: %s", name, out)
		require.Contains(t, out, "resolved.env:1", name)
	}
}
