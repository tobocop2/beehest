package flow

import (
	"bytes"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// reviewTree is an item folder with a base commit, an unrelated commit on another branch, and a head one commit above the base.
type reviewTree struct {
	dir, base, other, head string
}

// reviewTreeOf makes the folder. The head commit adds the file with the message.
func reviewTreeOf(t *testing.T, file, message string) reviewTree {
	t.Helper()

	dir, base := gitTree(t)
	gitIn(t, dir, "checkout", "-q", "-b", "elsewhere")
	putUnder(t, dir, "elsewhere.txt", "x")
	gitIn(t, dir, "add", "elsewhere.txt")
	gitIn(t, dir, "commit", "-q", "-m", "elsewhere")

	other := gitIn(t, dir, "rev-parse", "HEAD")

	gitIn(t, dir, "checkout", "-q", "-b", "work", base)
	putUnder(t, dir, file, "x")
	gitIn(t, dir, "add", file)
	gitIn(t, dir, "commit", "-q", "-m", message)

	return reviewTree{dir: dir, base: base, other: other, head: gitIn(t, dir, "rev-parse", "HEAD")}
}

// cleanChecks are the checks of a gate job with a clean secret scan.
func cleanChecks() *GateChecks {
	zero := 0

	return &GateChecks{Secrets: &zero}
}

// reviewHarness gates the head of the tree with the checks, and reads the item folder from the tree. Every step of the gate passes.
func reviewHarness(t *testing.T, tree reviewTree, checks *GateChecks) *harness {
	t.Helper()

	return reviewHarnessOf(t, tree, stepsPass, checks)
}

// reviewHarnessOf is reviewHarness for a gate with the given steps.
func reviewHarnessOf(t *testing.T, tree reviewTree, steps []GateStep, checks *GateChecks) *harness {
	t.Helper()

	h := reuseHarness(t, []GateResult{{Passed: true, Head: tree.head, Tree: "tree-1", Steps: steps, Checks: checks}}, nil)
	h.trees = &fakeTrees{dir: tree.dir}
	h.facts = func(string) model.Project { return model.Project{Source: tree.dir} }

	return h
}

// gitReply answers each command of git with the real git in the folder, and any other command with an empty output.
func gitReply(t *testing.T, dir string) func(CommandRequest) (CommandOutput, error) {
	t.Helper()

	return func(request CommandRequest) (CommandOutput, error) {
		if request.Run[0] != "git" {
			return CommandOutput{}, nil
		}

		cmd := proc.GroupCommand(t.Context(), "git", request.Run[1:], dir)
		cmd.Env = append(cmd.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")

		var stdout, stderr bytes.Buffer

		cmd.Stdout, cmd.Stderr = &stdout, &stderr

		err := cmd.Run()

		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return CommandOutput{Stdout: stdout.String(), Stderr: stderr.String(), RC: exit.ExitCode()}, nil
		}

		return CommandOutput{Stdout: stdout.String(), Stderr: stderr.String()}, err
	}
}

// libReviewFlow gates the head, judges it with the function of the library and shows ok and the findings.
func libReviewFlow(base, extra string) string {
	return "load(\"@beehest//review_fix.star\", \"before_review\")\n\n" + bodyFlow(
		"g = gate(name = \"g\", base = \"main\")\n"+
			"r = before_review(g, base = \""+base+"\", "+extra+"name = \"r\")\n"+
			"command(run = [\"show\", str(r.ok), \"|\".join(r.findings)])\n")
}

// reviewShown runs the flow with real git in the folder of the tree and returns the line that the flow showed.
func reviewShown(t *testing.T, tree reviewTree, checks *GateChecks, base, extra string) (string, error) {
	t.Helper()

	return reviewShownOf(t, tree, stepsPass, checks, base, extra)
}

// reviewShownOf is reviewShown for a gate with the given steps.
func reviewShownOf(t *testing.T, tree reviewTree, steps []GateStep, checks *GateChecks, base, extra string) (string, error) {
	t.Helper()

	h := reviewHarnessOf(t, tree, steps, checks)
	h.commands.reply = gitReply(t, tree.dir)

	_, err := walkText(t, h, libReviewFlow(base, extra))

	for _, line := range h.commands.ran() {
		if strings.HasPrefix(line, "show ") {
			return line, err
		}
	}

	return "", err
}

func TestReviewFixBeforeReview_ACleanHeadIsOk(t *testing.T) {
	t.Parallel()

	tree := reviewTreeOf(t, "src/a.go", "add a")

	shown, err := reviewShown(t, tree, cleanChecks(), tree.base, `allow = ["src/**"], `)

	require.NoError(t, err)
	assert.Equal(t, "show True ", shown)
}

func TestReviewFixBeforeReview_AHeadThatIsNotADescendantOfTheBaseIsRefused(t *testing.T) {
	t.Parallel()

	tree := reviewTreeOf(t, "src/a.go", "add a")

	shown, err := reviewShown(t, tree, cleanChecks(), tree.other, "")

	require.NoError(t, err)
	assert.Contains(t, shown, "show False")
	assert.Contains(t, shown, "is not a descendant of the base "+tree.other)
}

func TestReviewFixBeforeReview_AChangedPathOutsideTheAllowedPathsIsARefusal(t *testing.T) {
	t.Parallel()

	tree := reviewTreeOf(t, "docs/a.md", "add a")

	shown, err := reviewShown(t, tree, cleanChecks(), tree.base, `allow = ["src/**", "./pkg/*.go"], `)

	require.NoError(t, err)
	assert.Contains(t, shown, "show False")
	assert.Contains(t, shown, "1 path(s) outside allow [src/**, ./pkg/*.go]: docs/a.md")
}

func TestReviewFixBeforeReview_APathInsideAnAllowedGlobIsNotAFinding(t *testing.T) {
	t.Parallel()

	tree := reviewTreeOf(t, "pkg/a.go", "add a")

	shown, err := reviewShown(t, tree, cleanChecks(), tree.base, `allow = ["./pkg/*.go"], `)

	require.NoError(t, err)
	assert.Equal(t, "show True ", shown, "the leading ./ of a glob is dropped, as for allow_paths")
}

func TestReviewFixBeforeReview_NoAllowAllowsEveryPath(t *testing.T) {
	t.Parallel()

	tree := reviewTreeOf(t, "docs/a.md", "add a")
	h := reviewHarness(t, tree, cleanChecks())
	h.commands.reply = gitReply(t, tree.dir)

	_, err := walkText(t, h, libReviewFlow(tree.base, ""))

	require.NoError(t, err)

	for _, line := range h.commands.ran() {
		assert.NotContains(t, line, "git diff", "a call with no allow lists no path")
	}
}

func TestReviewFixBeforeReview_AClosingKeywordInACommitIsARefusalThatNamesTheCommit(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		message string
		issue   string
	}{
		"fixes_number":            {"add a\n\nFixes #12", "#12"},
		"closes_cross_repo":       {"add a\n\ncloses owner/repo#3", "owner/repo#3"},
		"resolved_colon":          {"add a\n\nResolved: #7", "#7"},
		"issue_url":               {"add a\n\nfix https://github.com/owner/repo/issues/9", "owner/repo#9"},
		"keyword_in_header":       {"fix #5", "#5"},
		"number_on_the_next_line": {"add a\n\nCloses\n#12", "#12"},
		"plain_number":            {"add a\n\nsee #12", ""},
		"word_ends_in_fix":        {"add a\n\nsuffix #12", ""},
		"keyword_no_issue":        {"add a\n\nfixes the build", ""},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tree := reviewTreeOf(t, "src/a.go", c.message)

			shown, err := reviewShown(t, tree, cleanChecks(), tree.base, "")

			require.NoError(t, err)

			if c.issue != "" {
				assert.Contains(t, shown, "show False")
				assert.Contains(t, shown, "the commit "+tree.head[:7]+" (")
				assert.Contains(t, shown, "closes "+c.issue+" with a closing keyword. Only the integration pull request may close an issue")
			} else {
				assert.Equal(t, "show True ", shown)
			}
		})
	}
}

func TestReviewFixBeforeReview_AFailedStepOrAMissingOrDirtySecretScanIsRefused(t *testing.T) {
	t.Parallel()

	one := 1
	failed := []GateStep{{Name: "lint", Status: "pass"}, {Name: "new-tests", Status: "fail", RC: 1, Output: "base-pass pkg TestA\nend new=1 failed=0 base_pass=1\n"}}
	unknown := []GateStep{{Name: "new-tests", Status: "unknown", RC: -1}}
	cases := map[string]struct {
		steps  []GateStep
		checks *GateChecks
		finds  []string
	}{
		"a failed step": {failed, cleanChecks(), []string{
			"the step new-tests did not pass (exit code 1)", "new-tests: base-pass pkg TestA", "new-tests: end new=1 failed=0 base_pass=1",
		}},
		"an unknown step":   {unknown, cleanChecks(), []string{"the step new-tests did not pass (exit code -1)"}},
		"gate with no base": {stepsPass, nil, []string{"no exit code of the secret scan"}},
		"secret found":      {stepsPass, &GateChecks{Secrets: &one}, []string{"secret scan of the head exited with code 1"}},
		"no scan code":      {stepsPass, &GateChecks{}, []string{"no exit code of the secret scan"}},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tree := reviewTreeOf(t, "src/a.go", "add a")

			shown, err := reviewShownOf(t, tree, c.steps, c.checks, tree.base, "")

			require.NoError(t, err)
			assert.Contains(t, shown, "show False")

			for _, finds := range c.finds {
				assert.Contains(t, shown, finds, name)
			}
		})
	}
}

func TestReviewFixBeforeReview_AStepThatPassedGivesNoFindingWhateverItPrinted(t *testing.T) {
	t.Parallel()

	tree := reviewTreeOf(t, "src/a.go", "add a")
	steps := []GateStep{{Name: "new-tests", Status: "pass", Output: "end new=2 failed=0 base_pass=0\n"}}

	shown, err := reviewShownOf(t, tree, steps, cleanChecks(), tree.base, "")

	require.NoError(t, err)
	assert.Equal(t, "show True ", shown)
}

func TestReviewFixBeforeReview_TheFunctionJudgesTheGateResultItGetsWhateverGateCameAfterIt(t *testing.T) {
	t.Parallel()

	tree := reviewTreeOf(t, "src/a.go", "add a")
	one := 1
	h := reuseHarness(t, []GateResult{
		{Passed: true, Head: tree.head, Tree: "tree-1", Steps: stepsPass, Checks: cleanChecks()},
		{Passed: true, Head: tree.other, Tree: "tree-2", Steps: stepsPass, Checks: &GateChecks{Secrets: &one}},
	}, nil)
	h.trees = &fakeTrees{dir: tree.dir}
	h.facts = func(string) model.Project { return model.Project{Source: tree.dir} }
	h.commands.reply = gitReply(t, tree.dir)

	_, err := walkText(t, h, "load(\"@beehest//review_fix.star\", \"before_review\")\n\n"+bodyFlow(
		"g1 = gate(name = \"g1\", base = \"main\")\n"+
			"g2 = gate(name = \"g2\", base = \"main\")\n"+
			"r = before_review(g1, base = \""+tree.base+"\", name = \"r\")\n"+
			"command(run = [\"show\", str(r.ok)])\n"))

	require.NoError(t, err)
	assert.Contains(t, h.commands.ran(), "show True", "the second gate has a dirty secret scan, and the first one is judged")
}

func TestReviewFixBeforeReview_AGitCommandThatFailsIsAnErrorAndNotARefusal(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		config, base, extra, want string
	}{
		"base git cannot find": {"", "no-such-base", "", "could not run git merge-base --is-ancestor no-such-base"},
		// git diff reads diff.context and git merge-base does not, so the descent check passes and the path list fails.
		"path list": {"diff.context", "", `allow = ["src/**"], `, "could not run git diff"},
		// git log reads log.abbrevCommit and git merge-base does not, so the descent check passes and the message read fails.
		"commit log": {"log.abbrevCommit", "", "", "could not run git log"},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tree := reviewTreeOf(t, "src/a.go", "add a")
			if c.config != "" {
				gitIn(t, tree.dir, "config", c.config, "not-valid")
			}

			base := c.base
			if base == "" {
				base = tree.base
			}

			shown, err := reviewShown(t, tree, cleanChecks(), base, c.extra)

			require.ErrorContains(t, err, c.want)
			assert.Empty(t, shown, "a failed git command refuses nothing: the item stops")
		})
	}
}

func TestReviewFixBeforeReview_AProjectWithNoRepositoryStopsBeforeAnyCommandWithAMessageThatNamesTheKeys(t *testing.T) {
	t.Parallel()

	tree := reviewTreeOf(t, "src/a.go", "add a")
	h := reviewHarness(t, tree, cleanChecks())
	h.facts = func(string) model.Project { return model.Project{} }
	h.bare = true
	h.commands.reply = gitReply(t, tree.dir)

	_, err := walkText(t, h, libReviewFlow(tree.base, ""))

	require.ErrorContains(t, err, "before_review needs a repository, and this project has no repository. Set `source` or `forge` in the project file")

	for _, line := range h.commands.ran() {
		assert.NotContains(t, line, "git", "no git command runs in a project with no repository")
	}
}

func TestReviewFixBeforeReview_TheAllowListHasTheDialectOfTheAgentScope(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		allow   string
		outside bool
	}{
		"braces name two trees":                       {`["{docs,src}/**"]`, false},
		"a bare directory name is the directory only": {`["docs"]`, true},
		"a glob that crosses the slash":               {`["docs/**"]`, false},
		"a star stops at the slash":                   {`["docs/*"]`, false},
		"a star does not cross a directory":           {`["*"]`, true},
		"the magic prefix of a pathspec is text":      {`[":(glob)docs/**"]`, true},
		"the dot slash prefix is dropped":             {`["./docs/**"]`, false},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tree := reviewTreeOf(t, "docs/a.md", "add a")

			shown, err := reviewShown(t, tree, cleanChecks(), tree.base, "allow = "+c.allow+", ")

			require.NoError(t, err)

			if c.outside {
				assert.Contains(t, shown, "show False")
				assert.Contains(t, shown, "1 path(s) outside allow [")
				assert.Contains(t, shown, ": docs/a.md")
			} else {
				assert.Equal(t, "show True ", shown)
			}
		})
	}
}

func TestReviewFixBeforeReview_ABadAllowListStopsTheItemBeforeAnyStepAndNamesThePattern(t *testing.T) {
	t.Parallel()

	cases := map[string]struct{ allow, message string }{
		"an empty entry":           {`[""]`, `has the empty pattern ""`},
		"an absolute path":         {`["/docs/**"]`, `has the absolute pattern "/docs/**"`},
		"a path that leaves up":    {`["../docs/**"]`, `has the pattern "../docs/**", which leaves the item folder`},
		"a bare double dot":        {`[".."]`, `has the pattern "..", which leaves the item folder`},
		"an inner double dot":      {`["docs/../x"]`, `has the pattern "docs/../x", which leaves the item folder`},
		"a trailing double dot":    {`["docs/.."]`, `has the pattern "docs/..", which leaves the item folder`},
		"a brace choice of ..":     {`["{docs,..}/x"]`, `has the pattern "{docs,..}/x", which leaves the item folder`},
		"a bracket that opens":     {`["docs/["]`, `has the pattern "docs/[", which does not parse`},
		"a list with no entry":     {`[]`, "is an empty list, which would allow every path"},
		"an entry that is no text": {`[3]`, "must hold strings only"},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tree := reviewTreeOf(t, "docs/a.md", "add a")
			h := reviewHarness(t, tree, cleanChecks())
			h.commands.reply = gitReply(t, tree.dir)

			_, err := walkText(t, h, libReviewFlow(tree.base, "allow = "+c.allow+", "))

			require.ErrorContains(t, err, "allow "+c.message, "the message names the keyword and the pattern")
			assert.Empty(t, slices.DeleteFunc(h.commands.ran(), func(line string) bool { return !strings.HasPrefix(line, "git") }), "no git command runs")
		})
	}
}

func TestReviewFixBeforeReview_AProjectWithAForgeAndNoSourceHasARepository(t *testing.T) {
	t.Parallel()

	tree := reviewTreeOf(t, "src/a.go", "add a")
	h := reviewHarness(t, tree, cleanChecks())
	h.bare = true
	h.facts = func(string) model.Project { return model.Project{Forge: "github"} }
	h.preflight = &fakePreflight{} // the owner wrote the item, so the run starts
	h.commands.reply = gitReply(t, tree.dir)

	_, err := walkText(t, h, libReviewFlow(tree.base, ""))

	require.NoError(t, err)
	assert.Contains(t, h.commands.ran(), "show True ", "the checks ran: a forge alone is a repository")
}
