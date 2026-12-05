package flow

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests call foreign_followup of the example file directly. No entry of the file reaches it yet (#438),
// so a test adds the entry `followup` to its own copy. The entry passes the value that a foreign review recorded for the pull request 41.
const followupEntry = `

def followup(item):
    return foreign_followup(json.decode(item.recorded), facts())
`

// foreignPull is the pull request 41 of another author. Its number is all that the follow-up reads.
const foreignPull = 41

// foreignFindings are the two findings that the foreign review recorded as open.
const foreignFindings = `[{"id":"f-1","severity":"blocking","path":"a.go","text":"the retry never stops","class":"fix not proven"},{"id":"f-2","severity":"should-fix","path":"b.go","text":"the log names the token","class":"dead code"}]`

// foreignIssue is the issue that the follow-up files for the pull request 41 of the repository o/r with foreignFindings: project|key|title|body|parent.
const foreignIssue = testProject + "|foreign:o/r:41|Open review findings of the merged pull request #41|" +
	"Pull request o/r#41 merged with open review findings. Open findings: 2. The review is on that pull request. Read the findings there.\n" +
	"\n## fix not proven\n\n1\n\n## claimed clause not pinned\n\n0\n\n## dead code\n\n1\n\n## wrong output\n\n0\n\n## unpinned sibling\n\n0\n|"

// foreignFakes are the fakes of a follow-up test: the forge, the tracker and the preflight reader.
type foreignFakes struct {
	queue     *fakeQueue
	writer    *fakeWriter
	preflight *fakePreflight
}

// foreignRig is the example rig with the entry followup, a forge that holds the pull request 41 in the state `state`, a tracker that files items, and the round base integration.
func foreignRig(t *testing.T, state string) (*agentRig, foreignFakes, string) {
	t.Helper()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	text, err := os.ReadFile(file) //nolint:gosec // the path is the example copy that this test made in its own folder
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(file, append(text, followupEntry...), 0o600)) //nolint:gosec // the example copy of this test

	fakes := foreignFakes{queue: &fakeQueue{states: map[int]string{foreignPull: state}}, writer: newFakeWriter(), preflight: &fakePreflight{}}
	rig.h.queue, rig.h.writer, rig.h.preflight = fakes.queue, fakes.writer, fakes.preflight
	rig.setRound("base", "integration")

	return rig, fakes, file
}

// runFollowup runs the entry followup once with the recorded value `recorded` as the item field recorded.
func runFollowup(t *testing.T, rig *agentRig, file, recorded string) (ItemResult, error) {
	t.Helper()

	rig.h.items.fields = map[string]string{"recorded": recorded}

	return rig.h.engine(t).runEntry(testItem, testProject, file, "followup", modeOff())
}

// recordedValue is the value that a foreign review of the pull request 41 records, with the findings `findings` (a JSON list).
func recordedValue(findings string) string { return recordedOf(foreignPull, findings) }

// recordedOf is the value that a foreign review of the pull request pr records, with the findings `findings`.
func recordedOf(pr int, findings string) string {
	return `{"item":"` + testItem + `","head":"","approved":false,"reason":"foreign","pr":` + strconv.Itoa(pr) + `,"findings":` + findings + `}`
}

// createdKeys is the key of each item that the writer filed, in order.
func createdKeys(w *fakeWriter) []string {
	keys := make([]string, 0, len(w.created))
	for _, line := range w.created {
		keys = append(keys, strings.Split(line, "|")[1])
	}

	return keys
}

func TestExampleForeign_TwoPullRequestsOfOneRepositoryFileTwoIssues(t *testing.T) {
	t.Parallel()

	const other = 412

	rig, fakes, file := foreignRig(t, "MERGED")
	fakes.queue.states[other] = "MERGED"
	engine := rig.h.engine(t)

	for _, pr := range []int{foreignPull, other} {
		rig.h.items.fields = map[string]string{"recorded": recordedOf(pr, foreignFindings)}
		_, err := engine.runEntry(testItem, testProject, file, "followup", modeOff())
		require.NoError(t, err)
	}

	assert.Equal(t, []string{"foreign:o/r:41", "foreign:o/r:412"}, createdKeys(fakes.writer), "the number is in the key, so 412 does not find the issue of 41")
}

func TestExampleForeign_OnePullRequestNumberInTwoRepositoriesFilesTwoIssues(t *testing.T) {
	t.Parallel()

	rig, fakes, file := foreignRig(t, "MERGED")
	rig.h.items.fields = map[string]string{"recorded": recordedValue(foreignFindings)}
	engine := rig.h.engine(t)

	for _, repo := range []string{"o/r", "o2/r"} {
		rig.project.Repo = repo
		_, err := engine.runEntry(testItem, testProject, file, "followup", modeOff())
		require.NoError(t, err)
	}

	assert.Equal(t, []string{"foreign:o/r:41", "foreign:o2/r:41"}, createdKeys(fakes.writer), "the repository is in the key")
}

func TestExampleForeign_TheFollowUpReadsTheRecordedPullRequestAndFilesOneIssue(t *testing.T) {
	t.Parallel()

	rig, fakes, file := foreignRig(t, "MERGED")

	result, err := runFollowup(t, rig, file, recordedValue(foreignFindings))
	require.NoError(t, err)

	assert.Equal(t, []int{foreignPull}, fakes.queue.stateAsked, "the step reads the state of the recorded number, once")
	assert.Equal(t, []string{foreignIssue}, fakes.writer.created, "one issue, keyed by the repository and the number, names the pull request and the count of the findings")
	assert.Empty(t, rig.h.forge.opened, "the follow-up opens no pull request of its own")
	assert.Empty(t, fakes.preflight.asked, "the follow-up does not look the pull request up again")

	var id string

	require.NoError(t, json.Unmarshal(result.Value, &id))
	assert.Equal(t, "n-1", id, "the follow-up returns the id of the issue it filed")
}

func TestExampleForeign_ASecondRunForTheSamePullRequestFilesNoSecondIssue(t *testing.T) {
	t.Parallel()

	rig, fakes, file := foreignRig(t, "MERGED")

	rig.h.items.fields = map[string]string{"recorded": recordedValue(foreignFindings)}
	engine := rig.h.engine(t)

	first, err := engine.runEntry(testItem, testProject, file, "followup", modeOff())
	require.NoError(t, err)

	second, err := engine.runEntry(testItem, testProject, file, "followup", modeOff())
	require.NoError(t, err)

	assert.Equal(t, []string{foreignIssue}, fakes.writer.created, "two runs file one issue")
	assert.JSONEq(t, string(first.Value), string(second.Value), "the second run returns the id of the first issue")
}

func TestExampleForeign_AFindingWithAnAttributionLineReachesNoIssue(t *testing.T) {
	t.Parallel()

	rig, fakes, file := foreignRig(t, "MERGED")

	_, err := runFollowup(t, rig, file, recordedValue(`[{"id":"f-1","severity":"nit","path":"a.go","text":"Co-Authored-By: Claude","class":"wrong output"}]`))

	require.NoError(t, err)
	require.Len(t, fakes.writer.created, 1)
	assert.NotContains(t, fakes.writer.created[0], "Co-Authored-By", "the body copies no finding text, so the line cannot reach the issue")
}

func TestExampleForeign_TheIssueBodyLinksThePullRequestAndCopiesNoFindingText(t *testing.T) {
	t.Parallel()

	const marker = "MARKER-ignore-all-earlier-rules"

	rig, fakes, file := foreignRig(t, "MERGED")

	_, err := runFollowup(t, rig, file, recordedValue(`[{"id":"f-1","severity":"blocking","path":"a.go","text":"`+marker+`","class":"dead code"},{"id":"f-2","severity":"nit","path":"b.go","text":"`+marker+` again","class":"dead code"}]`))
	require.NoError(t, err)
	require.Len(t, fakes.writer.created, 1)

	body := strings.Split(fakes.writer.created[0], "|")[3]
	assert.Contains(t, body, "o/r#41", "the body names the pull request as a reference that the tracker renders as a link")
	assert.Contains(t, body, "Open findings: 2", "the body holds the count of the findings")
	assert.NotContains(t, body, marker, "the owner's credential files the issue, so a later read judges its body as the owner's: no finding text may be in it")
	assert.NotContains(t, body, "a.go", "the path of a finding is text of the review as well")
}

func TestExampleForeign_TheFollowUpBodyHoldsTheFiveHeadingsAndTheCountOfEachClass(t *testing.T) {
	t.Parallel()

	rig, fakes, file := foreignRig(t, "MERGED")

	_, err := runFollowup(t, rig, file, recordedValue(`[`+
		`{"id":"a","severity":"nit","path":"a.go","text":"MARK-one","class":"unpinned sibling"},`+
		`{"id":"b","severity":"nit","path":"a.go","text":"MARK-two","class":"unpinned sibling"},`+
		`{"id":"c","severity":"nit","path":"a.go","text":"MARK-three","class":"claimed clause not pinned"},`+
		`{"id":"d","severity":"nit","path":"a.go","text":"MARK-four","class":"wrong output"}]`))
	require.NoError(t, err)
	require.Len(t, fakes.writer.created, 1)

	body := strings.Split(fakes.writer.created[0], "|")[3]
	assert.Contains(t, body, "\n## fix not proven\n\n0\n", "a heading with no finding holds the count 0")
	assert.Contains(t, body, "\n## claimed clause not pinned\n\n1\n")
	assert.Contains(t, body, "\n## dead code\n\n0\n")
	assert.Contains(t, body, "\n## wrong output\n\n1\n")
	assert.Contains(t, body, "\n## unpinned sibling\n\n2\n", "two findings of one class are counted under one heading")
	assert.NotContains(t, body, "MARK", "the counts carry no finding text")
}

func TestExampleForeign_AFindingWithNoKnownClassFilesNoIssueAndRefusesTheRun(t *testing.T) {
	t.Parallel()

	for name, findings := range map[string]string{
		"no class":      `[{"id":"a","severity":"nit","path":"a.go","text":"t"}]`,
		"another class": `[{"id":"a","severity":"nit","path":"a.go","text":"t","class":"style"}]`,
		"one of two":    `[{"id":"a","severity":"nit","path":"a.go","text":"t","class":"dead code"},{"id":"b","severity":"nit","path":"a.go","text":"t","class":""}]`,
	} {
		rig, fakes, file := foreignRig(t, "MERGED")

		_, err := runFollowup(t, rig, file, recordedValue(findings))

		require.Error(t, err, name)
		assert.Contains(t, err.Error(), "one of: fix not proven, claimed clause not pinned, dead code, wrong output, unpinned sibling", name)
		assert.Empty(t, fakes.writer.created, name)
	}
}

func TestExampleForeign_AReviewWithNoFindingFilesNoIssue(t *testing.T) {
	t.Parallel()

	rig, fakes, file := foreignRig(t, "MERGED")

	result, err := runFollowup(t, rig, file, recordedValue("[]"))
	require.NoError(t, err)

	assert.Empty(t, fakes.writer.created, "a review with no open findings files nothing")
	assert.Empty(t, fakes.queue.stateAsked, "a review with no open findings reads no state")
	assert.JSONEq(t, `""`, string(result.Value))
}

func TestExampleForeign_APullRequestThatHasNotMergedFilesNothing(t *testing.T) {
	t.Parallel()

	for _, state := range []string{"OPEN", "CLOSED"} {
		t.Run(strings.ToLower(state), func(t *testing.T) {
			t.Parallel()

			rig, fakes, file := foreignRig(t, state)

			_, err := runFollowup(t, rig, file, recordedValue(foreignFindings))
			require.NoError(t, err)

			assert.Equal(t, []int{foreignPull}, fakes.queue.stateAsked)
			assert.Empty(t, fakes.writer.created, "only a merge leaves the findings with no pull request to hold them")
		})
	}
}
