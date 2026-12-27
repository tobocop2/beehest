package flow

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	// agentIdent is that of a commit of commitAsClone, which keeps the committer that it was made with.
	agentIdent = cloneName + "|" + cloneEmail + "|t|t@example.com"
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

func TestAgentCommits_ACommitWithNoAttributionLineKeepsItsId(t *testing.T) {
	t.Parallel()

	rig := commitRig(t)

	var own string

	rig.agentRuns(func() {
		own = commitAsClone(t, rig.dir, "-m", "fix: one", "-m", "A body that a report quotes with its head.\nSigned-off-by: N <n@e>")
	})

	_, err := rig.run(t, commitFlow(""), "work\n")

	require.NoError(t, err)
	assert.Equal(t, own, rig.tip(t))
	assert.Equal(t, []string{"show " + own + " True"}, rig.h.commands.ran(), "the head that the step records is the head that the agent saw")
}

func TestAgentCommits_OnlyTheAttributionLinesOfACommitAreRemoved(t *testing.T) {
	t.Parallel()

	rig := commitRig(t)
	rig.agentRuns(func() {
		commitAsClone(t, rig.dir, "-m", "test: one", "-m", "Keep this.\n\n"+trailer)
		commitAsClone(t, rig.dir, "--cleanup=verbatim", "-m", trailer)
		commitAsClone(t, rig.dir, "--cleanup=verbatim", "-m", trailer+"\nkept line\n")
	})

	_, err := rig.run(t, commitFlow(""), "work\n")

	require.NoError(t, err)
	assert.Equal(t, agentIdent+"|test: one|Keep this.\n\n"+agentIdent+"|chore: commit of step agent:a#1|\n"+agentIdent+"|chore: commit of step agent:a#1|kept line",
		commitsSince(t, rig.dir, rig.head, "%an|%ae|%cn|%ce|%s|%b"))
}

func TestAgentCommits_TheLinesThatGoAreTheAttributionLines(t *testing.T) {
	t.Parallel()

	for _, line := range []string{
		trailer, "co-authored-by: a", "  CO-AUTHORED-BY:a", "Claude-Session: https://claude.ai/code/x",
		"Generated with [Claude Code](https://claude.com/claude-code)", "\U0001F916 Generated with [Claude Code](https://claude.com/claude-code)",
	} {
		assert.Equal(t, "s\n\nb\n", cleanMessage("s\n\nb\n\n"+line+"\n", "other"), line)
		assert.Equal(t, "other\n", cleanMessage(line+"\n", "other"), line)
		assert.Equal(t, "s\rb\n", cleanMessage("s\r"+line+"\rb", "other"), line)
	}

	for _, message := range []string{
		"s\n\nSigned-off-by: a\n", "s\n\nThe Co-Authored-By: line goes.\n", "s\n\ngenerated with care\n", "\n\nb\n\n\n", "s  \r\n\r\nb",
	} {
		assert.Equal(t, message, cleanMessage(message, "other"), "a message with no attribution line stays byte for byte")
	}
}

func TestAgentCommits_AGeneratedLineGoesOnlyWhenTheWholeLineIsTheLink(t *testing.T) {
	t.Parallel()

	for _, message := range []string{
		"s\n\nThe mocks in this folder are\ngenerated with [mockery](https://example.com) from\nthe interfaces of the package.\n",
		"s\n\nGenerated with [protoc-gen-doc](https://example.com) 1.5. Do not edit it by hand.\n",
		"Generated with [stringer]: add names of the states\n",
		"s\n\nGenerated with [stringer]\n",
	} {
		assert.Equal(t, message, cleanMessage(message, "other"), "a line with other words on it stays")
	}

	assert.Equal(t, "s\n", cleanMessage("s\n\n \t\U0001F916  GENERATED WITH [a](b)  \r\n", "other"))
}

func TestAgentCommits_ATrailerGoesWithBlanksBeforeItsColonAndWithItsContinuationLines(t *testing.T) {
	t.Parallel()

	for _, trailerLines := range []string{
		"Co-Authored-By : a\n", "Claude-Session\t: x\n", "Co-Authored-By: Claude\n <noreply@anthropic.com>\n",
		"Co-Authored-By: Claude\r\n\t<noreply@anthropic.com>\r\n  more\r\n",
	} {
		assert.Equal(t, "s\n\nb\n", cleanMessage("s\n\nb\n\n"+trailerLines, "other"), trailerLines)
	}

	assert.Equal(t, "s\n\n\n    code\n", cleanMessage("s\n\n"+trailer+"\n\n    code\n", "other"), "a line after an empty line is no continuation")
	assert.Equal(t, "s\n\n  \n    code\n", cleanMessage("s\n\n"+trailer+"\n  \n    code\n", "other"), "a line of blanks only is no continuation")
	assert.Equal(t, "s\n\n  more\n", cleanMessage("s\n\nGenerated with [a](b)\n  more\n", "other"), "only a trailer has continuation lines")
}

// commitRaw stores the commit object on HEAD of dir with the headers and the message as they are, and moves HEAD to it.
func commitRaw(t *testing.T, dir, headers, message string) string {
	t.Helper()

	object := "tree " + gitIn(t, dir, "rev-parse", "HEAD^{tree}") + "\nparent " + gitIn(t, dir, "rev-parse", "HEAD") +
		"\nauthor A <a@e> 1 +0000\ncommitter B <b@e> 2 +0100\n" + headers + "\n" + message
	file := filepath.Join(t.TempDir(), "object")
	require.NoError(t, os.WriteFile(file, []byte(object), 0o600))
	id := gitIn(t, dir, "hash-object", "-t", "commit", "-w", file)
	gitIn(t, dir, "update-ref", "HEAD", id)

	return id
}

const signature = "gpgsig -----BEGIN PGP SIGNATURE-----\n \n abc\n -----END PGP SIGNATURE-----\n"

func TestAgentCommits_ASignedCommitWithNoAttributionLineKeepsItsBytes(t *testing.T) {
	t.Parallel()

	a, dir := rewriteArgs(t)
	signed := commitRaw(t, dir, signature, "s  \n\n\nbody \n\n")

	head, err := a.writeCommits(t.Context(), signed, signed)

	require.NoError(t, err)
	assert.Equal(t, signed, head)
	assert.Equal(t, signed, gitIn(t, dir, "rev-parse", "HEAD"))
}

func TestAgentCommits_ACommitAboveARewrittenOneKeepsEveryByteButItsParentAndSignature(t *testing.T) {
	t.Parallel()

	a, dir := rewriteArgs(t)
	commitAsClone(t, dir, "-m", "one", "-m", trailer)
	above := commitRaw(t, dir, "encoding latin1\n"+signature, "s  \n\n\nbody \n\n")
	before := gitIn(t, dir, "cat-file", "commit", above)

	head, err := a.writeCommits(t.Context(), above, above)

	require.NoError(t, err)
	require.NotEqual(t, above, head)
	want := strings.Replace(before, gitIn(t, dir, "rev-parse", above+"^"), gitIn(t, dir, "rev-parse", head+"^"), 1)
	want = strings.Replace(want, signature, "", 1)
	assert.Equal(t, want, gitIn(t, dir, "cat-file", "commit", head))
}

func TestAgentCommits_AMergeOfACleanAndADirtyParentKeepsTheCleanOne(t *testing.T) {
	t.Parallel()

	rig := commitRig(t)

	var clean string

	rig.agentRuns(func() {
		commitAsClone(t, rig.dir, "-m", "one")
		gitIn(t, rig.dir, "checkout", "-q", "-b", "side")
		commitAsClone(t, rig.dir, "-m", "side", "-m", trailer)
		gitIn(t, rig.dir, "checkout", "-q", "-")
		clean = commitAsClone(t, rig.dir, "-m", "two", "-m", "its body")
		gitIn(t, rig.dir, "merge", "-q", "--no-ff", "-m", "merge side", "-m", "merge body", "side")
	})

	_, err := rig.run(t, commitFlow(""), "work\n")

	require.NoError(t, err)
	assert.Equal(t, clean, gitIn(t, rig.dir, "rev-parse", "HEAD^1"))
	assert.Equal(t, "side", gitIn(t, rig.dir, "log", "-1", "--format=%s%b", "HEAD^2"), "the second parent is the new side commit")
	assert.Equal(t, "merge sidemerge body", gitIn(t, rig.dir, "log", "-1", "--format=%s%b"))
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
	assert.Equal(t, "Other Person|other@example.com|2001-02-03T04:05:06+07:00|t|t@example.com|picked|", gitIn(t, rig.dir, "log", "-1", "--format=%an|%ae|%aI|%cn|%ce|%s|%b"))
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
	assert.Equal(t, agentIdent+"|half|", commitsSince(t, rig.dir, rig.head, "%an|%ae|%cn|%ce|%s|%b"))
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

	a := agentArgs{git: engineGit(dir), own: filepath.Join(t.TempDir(), "step"), step: "implement", identity: &agent.GitIdentity{Name: cloneName, Email: cloneEmail}}

	return a, dir
}

func TestAgentCommits_ACommitOfTheBaseKeepsItsId(t *testing.T) {
	t.Parallel()

	a, dir := rewriteArgs(t)
	based := commitAsClone(t, dir, "-m", "on the base", "-m", trailer)
	gitIn(t, dir, "branch", "release", based)
	top := commitAsClone(t, dir, "-m", "new", "-m", trailer)
	a.base = "release"

	_, err := a.writeCommits(t.Context(), top, top)

	require.NoError(t, err)
	assert.Equal(t, based, gitIn(t, dir, "rev-parse", "HEAD^"))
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

	for _, word := range []string{forEachRef, "rev-parse", "rev-list", "cat-file", "hash-object", updateRef, "HEAD"} {
		t.Run(word, func(t *testing.T) {
			t.Parallel()

			a, dir := rewriteArgs(t)
			top := commitAsClone(t, dir, "-m", "one", "-m", trailer)
			a.git, a.base = failingGit{Runner: a.git, word: word}, "release"

			_, err := a.writeCommits(t.Context(), top, top)

			require.ErrorContains(t, err, "refused "+word)
		})
	}
}

func TestAgentCommits_AFolderForTheObjectThatCannotBeMadeStopsTheStep(t *testing.T) {
	t.Parallel()

	for name, block := range map[string]func(a agentArgs) string{
		"the folder is a file":      func(a agentArgs) string { return a.own },
		"the object is a directory": func(a agentArgs) string { return filepath.Join(a.own, commitObjectFile, "x") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			a, dir := rewriteArgs(t)
			top := commitAsClone(t, dir, "-m", "one", "-m", trailer)
			path := block(a)
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
			require.NoError(t, os.WriteFile(path, nil, 0o600))

			_, err := a.writeCommits(t.Context(), top, top)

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
	require.ErrorContains(t, err, "Set `git config --global user.name`")

	require.NoError(t, os.MkdirAll(filepath.Dir(a.file), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one"), 0o600))

	_, err = a.commitPaths(t.Context(), []string{"a.txt"}, "add", "")
	require.ErrorContains(t, err, "Set `git config --global user.name`")
	require.ErrorContains(t, err, "cancel it and run the item again")

	a.identity, a.readIdentity = nil, func(context.Context) agent.GitIdentity {
		return agent.GitIdentity{Name: "Now", Email: "now@example.com"}
	}
	_, err = a.commitPaths(t.Context(), []string{"a.txt"}, "add", "")
	require.NoError(t, err, "a new run reads the values that are set now")
	assert.Equal(t, "Now|now@example.com", gitIn(t, dir, "log", "-1", "--format=%an|%ae"))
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

func TestAgentCommits_ASecondEndOfTheStepGivesTheSameIds(t *testing.T) {
	t.Parallel()

	a, dir := rewriteArgs(t)
	commitAsClone(t, dir, "-m", "one", "-m", trailer)
	raw := commitAsClone(t, dir, "-m", "two", "-m", trailer)

	first, err := a.writeCommits(t.Context(), raw, raw)
	require.NoError(t, err)
	require.NotEqual(t, raw, first)

	// A stop after HEAD moved.
	second, err := a.writeCommits(t.Context(), first, raw)
	require.NoError(t, err)

	// A stop before HEAD moved.
	gitIn(t, dir, "update-ref", "HEAD", raw)
	third, err := a.writeCommits(t.Context(), raw, raw)
	require.NoError(t, err)

	assert.Equal(t, []string{first, first}, []string{second, third})
	assert.Equal(t, first, gitIn(t, dir, "rev-parse", "HEAD"))
}

func TestAgentCommits_WithNoRemoteRefAndNoBaseTheStartHeadIsTheFloor(t *testing.T) {
	t.Parallel()

	rig := commitRig(t)
	old := commitAsClone(t, rig.dir, "-m", "history", "-m", trailer)
	rig.agentRuns(func() { commitAsClone(t, rig.dir, "-m", "new", "-m", trailer) })
	gitIn(t, rig.dir, "update-ref", "-d", "refs/remotes/origin/main")

	_, err := rig.run(t, commitFlow(""), "work\n")

	require.NoError(t, err)
	assert.Equal(t, old, gitIn(t, rig.dir, "rev-parse", "HEAD^"))
	assert.Equal(t, "new", gitIn(t, rig.dir, "log", "-1", "--format=%s%b"))
}

func TestAgentCommits_ABaseThatTheCloneDoesNotHoldIsNoFloor(t *testing.T) {
	t.Parallel()

	a, dir := rewriteArgs(t)
	gitIn(t, dir, "update-ref", "-d", "refs/remotes/origin/main")
	old := commitAsClone(t, dir, "-m", "history", "-m", trailer)
	top := commitAsClone(t, dir, "-m", "new", "-m", trailer)
	a.base = "gone"

	kept, err := a.writeCommits(t.Context(), top, "")
	require.NoError(t, err)
	assert.Equal(t, top, kept, "a call with no start head and no floor writes nothing")

	_, err = a.writeCommits(t.Context(), top, old)

	require.NoError(t, err)
	assert.Equal(t, old, gitIn(t, dir, "rev-parse", "HEAD^"))
}
