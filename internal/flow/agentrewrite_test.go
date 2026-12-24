package flow

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

const (
	trailer = "Co-Authored-By: Bot <bot@example.com>"
	// cloneIdent is the author and the committer of a commit of the clone, as %an|%ae|%cn|%ce writes them.
	cloneIdent = cloneName + "|" + cloneEmail + "|" + cloneName + "|" + cloneEmail
)

// commitAsClone commits with the clone as the author, as an agent does. The committer of the commit is the one of gitIn.
func commitAsClone(t *testing.T, dir string, args ...string) string {
	t.Helper()

	gitIn(t, dir, append([]string{"commit", "-q", "--allow-empty", "--author=" + cloneName + " <" + cloneEmail + ">"}, args...)...)

	return gitIn(t, dir, "rev-parse", "HEAD")
}

// agentRuns makes the fake agent run work in the folder and end.
func (r *agentRig) agentRuns(work func()) {
	r.h.agents.result = func(AgentRequest) agent.Result {
		work()

		return exited
	}
}

func commitsSince(t *testing.T, dir, start, format string) string {
	t.Helper()

	return gitIn(t, dir, "log", "--reverse", "--topo-order", "--format="+format, start+"..HEAD")
}

func TestAgentCommits_EachNewCommitIsWrittenAgainWithItsFirstLineOnly(t *testing.T) {
	t.Parallel()

	rig := commitRig(t)
	rig.agentRuns(func() {
		commitAsClone(t, rig.dir, "-m", "test: one", "-m", trailer)
		commitAsClone(t, rig.dir, "--cleanup=verbatim", "-m", "fix: two\n"+trailer)
		commitAsClone(t, rig.dir, "--cleanup=verbatim", "-m", "\n"+trailer)
	})

	_, err := rig.run(t, commitFlow(""), "work\n")

	require.NoError(t, err)
	assert.Equal(t, cloneIdent+"|test: one|\n"+cloneIdent+"|fix: two|\n"+cloneIdent+"|chore: commit of step agent:a#1|", commitsSince(t, rig.dir, rig.head, "%an|%ae|%cn|%ce|%s|%b"))
	assert.Equal(t, []string{"show " + rig.tip(t) + " True"}, rig.h.commands.ran(), "the step records the head of the engine")
}

func TestAgentCommits_AMergeKeepsItsParents(t *testing.T) {
	t.Parallel()

	rig := commitRig(t)
	rig.agentRuns(func() {
		commitAsClone(t, rig.dir, "-m", "one")
		gitIn(t, rig.dir, "checkout", "-q", "-b", "side")
		commitAsClone(t, rig.dir, "-m", "side", "-m", trailer)
		gitIn(t, rig.dir, "checkout", "-q", "-")
		commitAsClone(t, rig.dir, "-m", "two")
		gitIn(t, rig.dir, "merge", "-q", "--no-ff", "-m", "merge side", "-m", trailer, "side")
	})

	_, err := rig.run(t, commitFlow(""), "work\n")

	require.NoError(t, err)
	assert.Equal(t, "two", gitIn(t, rig.dir, "log", "-1", "--format=%s", "HEAD^1"))
	assert.Equal(t, "side", gitIn(t, rig.dir, "log", "-1", "--format=%s%b", "HEAD^2"), "the second parent is the new side commit")
	assert.Equal(t, "merge side", gitIn(t, rig.dir, "log", "-1", "--format=%s%b"))
	assert.Equal(t, gitIn(t, rig.dir, "rev-parse", "HEAD^1^"), gitIn(t, rig.dir, "rev-parse", "HEAD^2^"))
}

func TestAgentCommits_APushedCommitAndABaseCommitKeepTheirIds(t *testing.T) {
	t.Parallel()

	rig := commitRig(t)

	var pushed string

	rig.agentRuns(func() {
		pushed = commitAsClone(t, rig.dir, "-m", "pushed", "-m", trailer)
		gitIn(t, rig.dir, "update-ref", "refs/remotes/origin/x", pushed)
		commitAsClone(t, rig.dir, "-m", "new", "-m", trailer)
	})

	_, err := rig.run(t, commitFlow(""), "work\n")

	require.NoError(t, err)
	assert.Equal(t, pushed, gitIn(t, rig.dir, "rev-parse", "HEAD^"))
	assert.Equal(t, "new", gitIn(t, rig.dir, "log", "-1", "--format=%s%b"))
}

func TestAgentCommits_ACommitOfAnotherAuthorKeepsItsAuthorAndDates(t *testing.T) {
	t.Parallel()

	rig := commitRig(t)
	rig.agentRuns(func() {
		gitIn(t, rig.dir, "commit", "-q", "--allow-empty", "--author=Other Person <other@example.com>", "--date=2001-02-03T04:05:06+0700", "-m", "picked", "-m", trailer)
	})

	_, err := rig.run(t, commitFlow(""), "work\n")

	require.NoError(t, err)
	assert.Equal(t, "Other Person|other@example.com|2001-02-03T04:05:06+07:00|"+cloneName+"|"+cloneEmail+"|picked|", gitIn(t, rig.dir, "log", "-1", "--format=%an|%ae|%aI|%cn|%ce|%s|%b"))
}

func TestAgentCommits_ACloneWithNoIdentityCommitsAsTheEngine(t *testing.T) {
	t.Parallel()

	rig := commitRig(t)
	rig.agentRuns(func() { commitAsClone(t, rig.dir, "-m", "one", "-m", trailer) })
	gitIn(t, rig.dir, "config", "user.email", "")

	_, err := rig.run(t, commitFlow(""), "work\n")

	require.NoError(t, err)
	assert.Equal(t, cloneName+"|"+cloneEmail+"|"+EngineName+"|"+EngineEmail+"|one|", gitIn(t, rig.dir, "log", "-1", "--format=%an|%ae|%cn|%ce|%s|%b"))
}

func TestAgentCommits_RewroteIsReadFromTheAgentsOwnHead(t *testing.T) {
	t.Parallel()

	rig := commitRig(t)
	rig.agentRuns(func() { commitAsClone(t, rig.dir, "--amend", "-m", "amended", "-m", trailer) })

	_, err := rig.run(t, bodyFlow("a = "+agentCallText("")+`command(run = ["show", str(a.rewrote), a.head_sha])`+"\n"), "work\n")

	require.NoError(t, err)
	assert.Equal(t, []string{"show True " + rig.tip(t)}, rig.h.commands.ran())
	assert.Equal(t, "amended", gitIn(t, rig.dir, "log", "-1", "--format=%s%b"))
}

func TestAgentCommits_ACommitOfAFailedRunIsWrittenBeforeTheNextRunStarts(t *testing.T) {
	t.Parallel()

	rig := commitRig(t)
	rig.h.agents.result = func(AgentRequest) agent.Result {
		commitAsClone(t, rig.dir, "-m", "half", "-m", trailer)

		return agent.Result{Outcome: agent.OutcomeTimedOut}
	}

	engine := rig.h.engine(t)
	_, err := engine.RunFile(testItem, testProject, flowFile(t, commitFlow(""), "work\n"), RunSandbox(rig.sandbox))
	require.Error(t, err)
	require.Contains(t, gitIn(t, rig.dir, "log", "-1", "--format=%b"), trailer)

	rig.agentRuns(func() {})
	// A second item of the rig has the same folder, and the failed item takes no new run.
	_, err = engine.RunFile("13", testProject, flowFile(t, commitFlow("edits = False, "), "work\n"), RunSandbox(rig.sandbox))

	require.NoError(t, err)
	assert.Equal(t, cloneIdent+"|half|", commitsSince(t, rig.dir, rig.head, "%an|%ae|%cn|%ce|%s|%b"))
}

func TestEngineCommit_TheIdentityIsReadBeforeTheAgentStarts(t *testing.T) {
	t.Parallel()

	rig := commitRig(t)
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		gitIn(t, rig.dir, "config", "user.email", "moved@example.com")
		rig.put(filepath.Join(rig.dir, "a.txt"), "one")
		rig.put(outputPath(request.Prompt), goodOutput)

		return exited
	}

	_, err := rig.run(t, commitFlow(""), "Write to {{ .output_file }}\n")

	require.NoError(t, err)
	assert.Equal(t, cloneIdent+"|The file holds the fix.", gitIn(t, rig.dir, "log", "-1", "--format=%an|%ae|%cn|%ce|%b"))
}

func TestEngineCommit_ANameThatGitTrimsIsFoundAgainAsTheCommitOfTheStep(t *testing.T) {
	t.Parallel()

	a, dir := rewriteArgs(t)
	a.identity = &agent.GitIdentity{Name: "Ann,", Email: cloneEmail}
	anchor := gitIn(t, dir, "rev-parse", "HEAD")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Dir(a.file), 0o700))

	made, err := a.commitPaths(t.Context(), []string{"a.txt"}, "add", "")
	require.NoError(t, err)

	again, err := a.earlierCommit(t.Context(), anchor, "add")

	require.NoError(t, err)
	assert.Equal(t, made, again)
}

func TestEngineCommit_ACommitThatAnEarlierReleaseMadeIsFoundAgain(t *testing.T) {
	t.Parallel()

	a, dir := rewriteArgs(t)
	anchor := gitIn(t, dir, "rev-parse", "HEAD")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Dir(a.file), 0o700))

	now := a.identity
	a.identity = &agent.GitIdentity{}
	old, err := a.commitPaths(t.Context(), []string{"a.txt"}, "add", "")
	require.NoError(t, err)

	a.identity = now
	found, err := a.earlierCommit(t.Context(), anchor, "add")

	require.NoError(t, err)
	assert.Equal(t, old, found)
}

// rewriteArgs returns the arguments of a step in a folder that holds a commit, a remote ref at that commit and the identity of the clone.
func rewriteArgs(t *testing.T) (agentArgs, string) {
	t.Helper()

	dir, head := gitTree(t)
	gitIn(t, dir, "config", "user.name", cloneName)
	gitIn(t, dir, "config", "user.email", cloneEmail)
	gitIn(t, dir, "update-ref", "refs/remotes/origin/main", head)

	a := agentArgs{git: engineGit(dir), file: filepath.Join(t.TempDir(), "step", "output.json"), step: "implement", identity: &agent.GitIdentity{Name: cloneName, Email: cloneEmail}}

	return a, dir
}

func TestEngineCommit_TheCommitOfTheEngineKeepsItsBodyInTheNextStep(t *testing.T) {
	t.Parallel()

	a, dir := rewriteArgs(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(a.file), 0o700))
	start, err := a.writeStartMark(t.Context())
	require.NoError(t, err)

	a.start, err = takeMark(t.Context(), a.git)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one"), 0o600))

	made, err := a.commitOutputs(t.Context(), map[string]any{"head_sha": start, commitSubjectField: "add a file", commitBodyField: "One line."})
	require.NoError(t, err)

	next, err := a.writeStartMark(t.Context())
	require.NoError(t, err)
	assert.Equal(t, made["head_sha"], next, "the next step does not write the commit of the engine again")
	assert.Equal(t, "add a file\n\nOne line.", gitIn(t, dir, "log", "-1", "--format=%B"))
}

func TestAgentCommits_ASecondEndOfTheStepGivesTheSameIds(t *testing.T) {
	t.Parallel()

	a, dir := rewriteArgs(t)
	start := gitIn(t, dir, "rev-parse", "HEAD")
	commitAsClone(t, dir, "-m", "one", "-m", trailer)
	raw := commitAsClone(t, dir, "-m", "two", "-m", trailer)

	first, err := a.writeCommits(t.Context(), raw)
	require.NoError(t, err)
	require.NotEqual(t, raw, first)

	// A stop before the mark moved: HEAD holds the new commits.
	gitIn(t, dir, "update-ref", writtenRef, start)
	second, err := a.writeCommits(t.Context(), first)
	require.NoError(t, err)

	// A stop before HEAD moved: HEAD holds the commits of the agent.
	gitIn(t, dir, "update-ref", writtenRef, start)
	gitIn(t, dir, "update-ref", "HEAD", raw)
	third, err := a.writeCommits(t.Context(), raw)
	require.NoError(t, err)

	assert.Equal(t, []string{first, first}, []string{second, third})
	assert.Equal(t, first, gitIn(t, dir, "rev-parse", "HEAD"))
}

func TestAgentCommits_ACommitOfTheBaseKeepsItsId(t *testing.T) {
	t.Parallel()

	a, dir := rewriteArgs(t)
	based := commitAsClone(t, dir, "-m", "on the base", "-m", trailer)
	gitIn(t, dir, "branch", "release", based)
	top := commitAsClone(t, dir, "-m", "new", "-m", trailer)
	a.base = "release"

	_, err := a.writeCommits(t.Context(), top)

	require.NoError(t, err)
	assert.Equal(t, based, gitIn(t, dir, "rev-parse", "HEAD^"))
}

func TestAgentCommits_AnEmptyFirstLineGivesASubjectThatNamesTheStep(t *testing.T) {
	t.Parallel()

	by := agent.GitIdentity{Name: "N", Email: "n@e"}
	raw := "tree t\nparent p\nparent q\nauthor A <a@e> 1 +0000\ncommitter B <b@e> 2 +0100\nencoding latin1\ngpgsig -----BEGIN\n parent hidden\n -----END\n\n \n" + trailer + "\n"

	got := engineObject(raw, map[string]string{"q": "r"}, by, "chore: commit of step implement")

	assert.Equal(t, "tree t\nparent p\nparent r\nauthor A <a@e> 1 +0000\ncommitter N <n@e> 2 +0100\nencoding latin1\n\nchore: commit of step implement\n", got)
	assert.Equal(t, "one", firstLine("one\rtwo", "other"))
	assert.Equal(t, "other", firstLine("\n"+trailer, "other"), "a line that follows an empty first line never becomes the subject")
}

// failingGit fails each git call that has the argument word, and passes every other call on. An empty result with exit code 0 stands for quiet.
type failingGit struct {
	proc.Runner

	word string
}

func (g failingGit) Run(ctx context.Context, args []string) model.CommandResult {
	if slices.Contains(args, g.word) {
		return model.CommandResult{ExitCode: 128, Stderr: "refused " + g.word}
	}

	return g.Runner.Run(ctx, args)
}

func TestAgentCommits_AGitCallThatFailsStopsTheStep(t *testing.T) {
	t.Parallel()

	for _, word := range []string{forEachRef, "rev-list", "var", "cat-file", "hash-object", updateRef, "HEAD"} {
		t.Run(word, func(t *testing.T) {
			t.Parallel()

			a, dir := rewriteArgs(t)
			top := commitAsClone(t, dir, "-m", "one", "-m", trailer)
			a.git = failingGit{Runner: a.git, word: word}

			_, err := a.writeCommits(t.Context(), top)

			require.ErrorContains(t, err, "refused "+word)
		})
	}
}

func TestAgentCommits_AFolderForTheObjectThatCannotBeMadeStopsTheStep(t *testing.T) {
	t.Parallel()

	for name, block := range map[string]func(a agentArgs) string{
		"the folder is a file":      func(a agentArgs) string { return filepath.Dir(a.file) },
		"the object is a directory": func(a agentArgs) string { return filepath.Join(filepath.Dir(a.file), commitObjectFile, "x") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			a, dir := rewriteArgs(t)
			top := commitAsClone(t, dir, "-m", "one", "-m", trailer)
			path := block(a)
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
			require.NoError(t, os.WriteFile(path, nil, 0o600))

			_, err := a.writeCommits(t.Context(), top)

			require.ErrorContains(t, err, "write the commit")
		})
	}
}

func TestAgentCommits_ARecordWithNoIdentityTakesThatOfTheCloneNow(t *testing.T) {
	t.Parallel()

	a, _ := rewriteArgs(t)
	a.identity = nil
	a.readIdentity = func(context.Context) agent.GitIdentity {
		return agent.GitIdentity{Name: "Now", Email: "now@example.com"}
	}

	got, err := a.signer(t.Context())

	require.NoError(t, err)
	assert.Equal(t, agent.GitIdentity{Name: "Now", Email: "now@example.com"}, got)
	assert.Nil(t, recalledIdentity(map[string]any{recordedGitName: "Now"}))
	assert.Nil(t, recordIdentity(nil))
}

func TestEngineCommit_AnIdentityThatGitRefusesStopsTheStep(t *testing.T) {
	t.Parallel()

	a, dir := rewriteArgs(t)
	anchor := gitIn(t, dir, "rev-parse", "HEAD")
	commitAsClone(t, dir, "-m", "add")
	a.identity = &agent.GitIdentity{Name: ",;", Email: cloneEmail}

	_, err := a.earlierCommit(t.Context(), anchor, "add")
	require.ErrorContains(t, err, "Set `git config user.name`")

	require.NoError(t, os.MkdirAll(filepath.Dir(a.file), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one"), 0o600))

	_, err = a.commitPaths(t.Context(), []string{"a.txt"}, "add", "")
	require.ErrorContains(t, err, "Set `git config user.name`")
}

func TestAgentCommits_AStepWhoseRewriteFailsFails(t *testing.T) {
	t.Parallel()

	a, dir := rewriteArgs(t)
	a.startHead = gitIn(t, dir, "rev-parse", "HEAD")
	a.git = failingGit{Runner: a.git, word: forEachRef}

	_, err := readAgent(t.Context(), a, PhaseOutput{})
	require.ErrorContains(t, err, "list the refs of the item folder")

	_, err = a.writeStartMark(t.Context())
	require.ErrorContains(t, err, "list the refs of the item folder")
}

func TestEngineCommit_AMarkThatCannotBeWrittenStopsTheStep(t *testing.T) {
	t.Parallel()

	a, dir := rewriteArgs(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Dir(a.file), 0o700))
	a.git = failingGit{Runner: a.git, word: updateRef}

	_, err := a.commitOutputs(t.Context(), map[string]any{commitSubjectField: "add", "head_sha": gitIn(t, dir, "rev-parse", "HEAD")})

	require.ErrorContains(t, err, "record the last commit that the engine wrote")
}
