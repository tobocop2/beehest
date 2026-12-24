package flow

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/merge"
)

// integrationComments returns the comments that the run posted on a pull request by its number: the comments of the item itself carry no number.
func integrationComments(rig *roundRig) []string {
	rig.h.forge.mu.Lock()
	defer rig.h.forge.mu.Unlock()

	var notes []string

	for _, note := range rig.h.forge.notes {
		if strings.Contains(note, "#pr") {
			notes = append(notes, note)
		}
	}

	return notes
}

func TestExampleRound_ALandingThatLostALineLaterCommentsItOnTheIntegrationPullRequest(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "3")
	g := survivalOver(t, rig.batchRig)
	g.merge(t, "land-lost", "p.txt", "p1", "p2", "p3")

	sha := rig.repo.must(t, "rev-parse", "HEAD")

	g.merge(t, "land-kept", "q.txt", "q1")
	g.drop(t, "p.txt", "p1", "p3")

	_, err := rig.run(t)

	require.NoError(t, err, "a lost line is a signal and the round goes on")
	assert.Equal(t, []string{"3"}, rig.merger.landed(), "the landing itself is not stopped")

	notes := integrationComments(rig)
	require.Len(t, notes, 1, "one comment for the one landing")
	assert.Contains(t, notes[0], testProject+"|round/"+rig.roundBaseOf(t)+"#pr9|", "the comment goes to pull request 9, which the round integration step returned")
	assert.Contains(t, notes[0], "After this landing, the tip of main lacks lines that merges of the round added")

	assert.Contains(t, notes[0], "| "+sha[:12]+" | - | 2 | 0 |", "the row names the merge by its first 12 characters, with the two counts, and no pull request for a commit that is no approved head")
	assert.Equal(t, 1, strings.Count(notes[0], "\n| "+sha[:4]), "one row for the merge with a loss")
	assert.Equal(t, 1, survivalMergeRows(notes[0]), "a merge that lost nothing has no row")
}

func TestExampleRound_ALandingThatLostAWholeFileListsTheFileApartAndTheRoundGoesOn(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "3")
	g := survivalOver(t, rig.batchRig)
	g.merge(t, "land-gone", "d.txt", "d1")

	sha := rig.repo.must(t, "rev-parse", "HEAD")

	g.remove(t, "d.txt")

	_, err := rig.run(t)

	require.NoError(t, err)

	notes := integrationComments(rig)
	require.Len(t, notes, 1)
	assert.Contains(t, notes[0], "| "+sha[:12]+" | - | 0 | 1 |")
}

func TestExampleRound_ALandingThatLostNothingPostsNoCommentOnTheIntegrationPullRequest(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "3")
	g := survivalOver(t, rig.batchRig)
	g.merge(t, "land-kept", "q.txt", "q1", "q2")

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []string{"3"}, rig.merger.landed())
	assert.Empty(t, integrationComments(rig), "the same round with every line kept posts nothing; the first test of this file is the control with a loss")
}

func TestExampleRound_ABatchThatMergedNothingReadsNoSurvivalEvenWhenAMergeOfTheRoundLostALine(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1")
	rig.merger.script["1"] = []merge.Result{{Stop: merge.Refused, Lines: []string{"REFUSE: has the label hold"}, Refusal: []string{"REFUSE: has the label hold"}}}
	g := survivalOver(t, rig.batchRig)
	g.merge(t, "land-lost", "p.txt", "p1", "p2")
	g.drop(t, "p.txt", "p1")

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []string{"1"}, rig.merger.landed(), "the merge was asked for and refused")
	assert.Empty(t, integrationComments(rig), "the batch merged nothing, so the round reads no survival; the control with a merged item is the first test of this file")
}

func TestExampleRound_AHandOffRoundThatTheOwnerMergedReadsNoSurvival(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")
	g := survivalOver(t, rig.batchRig)
	g.merge(t, "land-lost", "p.txt", "p1", "p2")
	g.drop(t, "p.txt", "p1")
	rig.setRound("hand_off", true)
	rig.host.pr = &handForge{views: map[string][]fakePull{
		"1": {{State: "OPEN", Draft: true, Head: rig.heads["1"]}, {State: "OPEN", Head: rig.heads["1"]}, {State: "MERGED", Head: rig.heads["1"]}},
		"3": {{State: "OPEN", Draft: true, Head: rig.heads["3"]}, {State: "OPEN", Head: "beef"}},
	}, reads: map[string]int{}, draftErr: map[bool]error{}}

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Empty(t, integrationComments(rig), "the owner merged item 1, so the batch lists it as merged, and the round still reads no survival: the owner merges, the round lands nothing")
}

func TestExampleRound_ALossThatTheFirstLandingPostedIsNotPostedAgainAtTheNextLanding(t *testing.T) {
	t.Parallel()

	// The default end order of the rig ends item 1 in pass 1 and item 3 in pass 2, so the round lands them as two batches.
	rig := newRoundRig(t, "1 3")
	g := survivalOver(t, rig.batchRig)
	g.merge(t, "land-lost", "p.txt", "p1", "p2")

	first := rig.repo.must(t, "rev-parse", "HEAD")[:12]

	g.drop(t, "p.txt", "p1")

	// Item 1 lands first. The round updates the integration pull request after each landing, and the first of those updates after the landing of item 3 adds a merge that lost a line.
	// The survival read of that landing follows, so only the second landing sees the loss.
	var once sync.Once

	late := ""

	orig := rig.h.commands.reply
	rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if request.Run[0] == integrationProgram && len(rig.merger.landed()) == 2 {
			once.Do(func() {
				// The landing moved main with plumbing, so the folder of the repository still holds the old tree.
				rig.repo.must(t, "checkout", "-q", "-f", "main")
				g.merge(t, "land-late", "q.txt", "q1", "q2")
				late = rig.repo.must(t, "rev-parse", "HEAD")[:12]
				g.drop(t, "q.txt", "q1")
			})
		}

		return orig(request)
	}

	_, err := rig.run(t)

	require.NoError(t, err)
	require.Equal(t, []string{"1", "3"}, rig.merger.landed(), "two landings, one for each item")

	notes := integrationComments(rig)
	require.Len(t, notes, 2, "one comment for each landing")
	require.NotEmpty(t, late, "control: the later merge was made")
	assert.Contains(t, notes[0], first)
	assert.NotContains(t, notes[0], late)
	assert.Contains(t, notes[1], late, "the second landing posts the loss that is new")
	assert.NotContains(t, notes[1], first, "and not the loss that the first landing posted")

	keyOf := func(note string) string { return strings.Split(note, "|")[2] }
	assert.NotEqual(t, keyOf(notes[0]), keyOf(notes[1]), "each landing has its own key, so the forge does not take the second comment for the first")
}

func TestExampleRound_ACommentShowsAtMostTheRowCapWithTheWholeCount(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "3")
	g := survivalOver(t, rig.batchRig)

	const merges = 45

	shas := []string{}

	for i := range merges {
		file := fmt.Sprintf("f%02d.txt", i)
		g.merge(t, fmt.Sprintf("land-%02d", i), file, "keep", "gone")
		shas = append(shas, rig.repo.must(t, "rev-parse", "HEAD")[:12])
		g.drop(t, file, "gone")
	}

	_, err := rig.run(t)

	require.NoError(t, err)

	notes := integrationComments(rig)
	require.Len(t, notes, 1)
	assert.Equal(t, 40, survivalMergeRows(notes[0]), "the comment holds the first 40 merges")
	assert.Contains(t, notes[0], "Merges with a new loss: 45.", "the count is the whole number")
	assert.Contains(t, notes[0], "5 more merges are not shown")
	assert.Contains(t, notes[0], shas[39])
	assert.NotContains(t, notes[0], shas[40], "a merge after the cap is left out")
}

// survivalMergeRows counts the rows of the table of a survival comment: each row ends in two counts.
func survivalMergeRows(note string) int {
	return len(regexp.MustCompile(`(?m)^\| [0-9a-f]{12} \| (-|#\d+) \| \d+ \| \d+ \|`).FindAllString(note, -1))
}

// A member brings a merge of its own. The comment lists it by id.
func TestExampleRound_TheSurvivalCommentOfAMemberMergeShowsIdsAndCounts(t *testing.T) {
	t.Parallel()

	const file, subject = "member-side.txt", "member-merge"

	rig := newRoundRig(t, "3")
	repo := rig.repo

	repo.must(t, "switch", "-q", "-c", "member-side", "m3")
	require.NoError(t, os.WriteFile(filepath.Join(repo.dir, file), []byte("one\ntwo\n"), 0o600))
	repo.must(t, "add", file)
	repo.must(t, "commit", "-q", "-m", "side work")
	repo.must(t, "switch", "-q", "m3")
	repo.must(t, "merge", "-q", "--no-ff", "-m", subject, "member-side")

	head := repo.must(t, "rev-parse", "HEAD")

	repo.must(t, "switch", "-q", "main")

	rig.heads["3"], rig.remote.heads["3"] = head, head
	// The head is on the remote, so the engine never writes it again.
	repo.must(t, "update-ref", "refs/remotes/origin/m3", head)

	rig.merger.after = func(string) {
		tree := repo.must(t, "rev-parse", "main^{tree}")
		land := repo.must(t, "commit-tree", tree, "-p", repo.must(t, "rev-parse", "main^"), "-p", head, "-m", "Merge the pull request")
		repo.must(t, "update-ref", "refs/heads/main", land)
		repo.must(t, "checkout", "-q", "-f", "main")
		repo.must(t, "rm", "-q", file)
		repo.must(t, "commit", "-q", "-m", "remove the file")
	}

	_, err := rig.run(t)

	require.NoError(t, err)

	notes := integrationComments(rig)
	require.Len(t, notes, 1, "control: the landing lost a file, so the round posts the comment")
	assert.NotContains(t, notes[0], subject, "ids and counts only")
	assert.NotContains(t, notes[0], file, "ids and counts only")
	assert.Contains(t, notes[0], "| "+head[:12]+" | - | 0 | 1 |")
	assert.Contains(t, notes[0], "A pull request of `-` is a merge of no member of this landing.")
	assert.Regexp(t, `\| [0-9a-f]{12} \| #\d+ \| 0 \| 1 \|`, notes[0], "the merge that the forge made names the pull request of the member")

	// The commands of the comment, as printed, show the lost file and its lines in a clone that fetched.
	repo.must(t, "update-ref", "refs/remotes/origin/main", "main")

	commands := regexp.MustCompile("`(git [^`]+)`").FindAllStringSubmatch(notes[0], -1)
	require.Len(t, commands, 2)

	printed := func(command string) string {
		return repo.must(t, strings.Fields(strings.ReplaceAll(command, "<commit>", head[:12]))[1:]...)
	}

	assert.Contains(t, printed(commands[0][1]), file)
	assert.Contains(t, printed(commands[1][1]), "-one\n-two")
}

func TestExampleRound_AFailedGitCallOfTheSurvivalReadDoesNotFailTheRound(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "3")
	g := survivalOver(t, rig.batchRig)
	g.merge(t, "land-lost", "p.txt", "p1", "p2")
	g.drop(t, "p.txt", "p1")

	orig := rig.h.commands.git
	rig.h.commands.git = func(request CommandRequest) (CommandOutput, bool) {
		if len(request.Run) > 2 && request.Run[2] == survivalSetting && slices.Contains(request.Run, "rev-list") {
			return CommandOutput{Stderr: "boom\n", RC: 2}, true
		}

		return orig(request)
	}

	_, err := rig.run(t)

	require.NoError(t, err, "the batch landed and the read of the survival is a signal")
	assert.Equal(t, []string{"3"}, rig.merger.landed())
	assert.Empty(t, integrationComments(rig), "a read that failed posts nothing")
}

func TestExampleRound_AFailedPostOfTheSurvivalCommentDoesNotFailTheRound(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "3")
	rig.h.forge.failPR = true
	g := survivalOver(t, rig.batchRig)
	g.merge(t, "land-lost", "p.txt", "p1", "p2")
	g.drop(t, "p.txt", "p1")

	_, err := rig.run(t)

	require.NoError(t, err, "the batch landed and the post of the survival comment is a signal")
	assert.Equal(t, []string{"3"}, rig.merger.landed())
	assert.Len(t, integrationComments(rig), 1, "the round tried the post once")
}
