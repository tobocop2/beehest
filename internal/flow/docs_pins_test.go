package flow

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/workflow"
)

// docPin ties one sentence of a help text to the tests that prove it. row is "builtin <name>" for the text of a builtin and "keyword <builtin>.<keyword>"
// for the text of a keyword. A reword of the sentence fails the pin until the proof is read again.
type docPin struct {
	row, sentence string
	proofs        []string
}

// nameProof is the test that probes the rule of a name keyword with the grammar that its doc states.
const nameProof = "TestKeywordDocs_ANameGrammarClaimIsTheGrammarThatTheRuleOfTheKeywordAccepts"

// nameGrammar is the sentence of the doc of each name keyword that states the length and the characters of the name.
const nameGrammar = "It has 1 to 64 characters from a-z, 0-9, _, . and -, and starts with a letter or a digit."

// namePins pins the two grammar sentences of each name keyword. noun is "topic" or "key".
func namePins(noun string, rows ...string) []docPin {
	pins := make([]docPin, 0, 2*len(rows))

	for _, row := range rows {
		pins = append(pins,
			docPin{"keyword " + row, nameGrammar, []string{nameProof}},
			docPin{"keyword " + row, "A " + noun + ` that starts with "beehest." is reserved.`, []string{nameProof}},
		)
	}

	return pins
}

// keyScopePins pins the sentences that say how a key joins the id of the run, with the tests that call the writer with the key of the run.
func keyScopePins() []docPin {
	const (
		itemKey = "TestItemWrite_CreateStatusAndCommentCallTheWriterWithTheRunScopedKey"
		joins   = "The engine joins it to the id of the run"
	)

	return []docPin{
		{"keyword pr_comment.key", joins + ", so the same key adds one comment within one run.", []string{"TestPRWrite_CommentKeysTheCallWithTheRunAndReturnsTheNumber"}},
		{"builtin pr_comment", "The same key in the same run adds one comment.", []string{"TestPRWrite_CommentKeysTheCallWithTheRunAndReturnsTheNumber"}},
		{"keyword pr_review.key", joins + ", so the same key posts one review within one run.", []string{"TestPRReview_PostsAtTheHeadWithTheKeyOfTheRunAndReturnsTheNumber"}},
		{"keyword item_comment.key", joins + ".", []string{itemKey}},
		{"builtin item_comment", "In one run, a call with the same key on the same item adds one comment.", []string{itemKey}},
		{"keyword item_create.key", joins + " unless shared is true.", []string{itemKey, "TestItemWrite_ASharedKeyIsTheKeyOfTheCallInEveryRun"}},
		{"builtin item_create", "In one run, a repeat call with the same key returns the same item with created false.", []string{itemKey}},
	}
}

// hostPins pins the sentences of the help texts that say where a program runs and when the engine starts a host.
func hostPins() []docPin {
	const (
		named    = "TestHostUp_TheGateAndTheCommandsOfARunUseTheHostThatItNamed"
		fallback = "TestHostUp_ARunThatNamedNoHostGatesAndRunsOnTheDefault"
		gateHost = "TestExclusiveHost_TheHostOfAGateIsNamedOnlyWhenTheGateRunsThere"
		started  = "TestHostUp_TheEngineStartsTheHostOfTheProjectAndTellsWhetherThisCallStartedIt"
		selects  = "Any text that is not empty selects it: the host that host_up chose, or the default host of the project."
		runs     = "Any text that is not empty runs the program on the build host: the host that host_up chose, or the default host of the project."
		here     = "No value runs the program on this machine."
	)

	return []docPin{
		{"builtin host_up", "Launch the build host of the project when it is absent and return started and host.", []string{started}},
		{"builtin host_up", "started is true only when this call launched the host.", []string{started}},
		{"builtin host_up", "A project with a table of host sizes leaves the launch to the first gate, and the result then has started false and deferred true.", []string{"TestHostUp_ALeftHostIsRecordedAsDeferredAndStartsNothing"}},
		{"keyword command.host", selects, []string{named, fallback}},
		{"keyword command.host", here, []string{"TestCommand_ACallWithNoHostRunsOnThisMachineAndACallWithAnyHostTextRunsOnABuildHost"}},
		{"keyword gate.host", "used with run only.", []string{gateHost}},
		{"keyword gate.host", runs, []string{named, fallback, gateHost}},
		{"keyword gate.host", here, []string{gateHost}},
		{"keyword gate.host", "A gate with no run takes its host from the project.", []string{gateHost}},
		{"keyword gate.timeout", "a duration text that limits the program that run names.", []string{"TestGate_AProgramGateRunsItsProgramWithTheTimeoutOfTheCall"}},
		{"keyword gate.timeout", "A gate with no run ignores it.", []string{"TestGate_AGateWithNoProgramIgnoresTheTimeoutOfTheCall"}},
	}
}

// swarmPins pins the sentences of the help texts of the calls that start runs, stop an item or cut a round.
func swarmPins() []docPin {
	const (
		refuses = "TestReplace_ASpawnWithTheDefaultStillRefusesAnOpenChild"
		retried = "TestCancelRetry_EndsTheLatestAttemptOfARetriedChildAndItsChild"
	)

	return []docPin{
		{"keyword spawn.on_open", `"join" fails the call.`, []string{refuses}},
		{"keyword spawn.on_open", `"replace" cancels the open run with its children and starts the next attempt.`, []string{"TestReplace_ASpawnWithOnOpenReplaceCancelsTheOpenChildAndTellsItsParent"}},
		{"keyword spawn.on_open", `The call uses "join" when left out.`, []string{refuses}},
		{"keyword spawn.retries", "the number of times that gather or first_of starts a run again after it fails, from 0 to 10.", []string{"TestSpawnRetries_AChildThatFailsOnceStartsAgainAsItsNextAttemptAndTheRaiseDoesNotFire", retried, "TestRetry_TenRetriesAreAcceptedAndElevenAreRefused"}},
		{"keyword spawn.retries", "A run that was canceled by hand is not started again.", []string{retried}},
		{"builtin item_stop", "The run goes on after the call.", []string{"TestItemStop_TheRunGoesOnAfterTheCall"}},
		{"builtin item_stop", "A stop of the item of the run shows in the result of the run.", []string{"TestItemStop_RecordsTheStopOfTheRun"}},
		{"builtin item_stop", "A stop of another item changes nothing in the result, and recorded is false.", []string{"TestItemStop_AStopOfAnotherItemChangesNothingInTheResultOfTheRun"}},
		{"keyword round_cut.new", "The text after its last dash is the number of the round and is not empty.", []string{"TestRoundCutStep_TakesTheRomanNumeralOfTheNewBaseAfterItsLastDash"}},
		{"keyword round_cut.old", "The open pull requests that target it move to the new branch.", []string{"TestRun_EveryOpenPullRequestOnTheOldBaseMovesToTheNewBase"}},
	}
}

// ruleVerbPins pins sentences that state a rule with "fails", "fail", "does not", "do not" or "posts nothing" and that no other list pins.
func ruleVerbPins() []docPin {
	const (
		raise    = "TestSpawnGather_FailRaiseCancelsTheOpenChildrenAndRaisesAfterTheStep"
		forbid   = "TestForbidText_AMatchRefusesTheStepBeforeThePostAndNamesThePatternNotTheText"
		moved    = "TestPullsReview_ARefusedHeadMovePostsNothing"
		bothSeen = "TestPRClosing_ACallWithBothAnItemAndAPullRequestIsRefusedBeforeAnyRead"
	)

	return []docPin{
		{"keyword agent.model", "A call without a model fails.", []string{"TestBuiltins_ABadCallIsRefusedAtItsPositionAndRunsNothing"}},
		{"keyword write.undo", "a program that reverts the write if main fails.", []string{"TestWrite_WhenALaterStepFailsTheUndosRunInReverseOrder", "TestWrite_NoUndoRunsWhenTheRunSucceeds"}},
		{"builtin gather", `With fail "raise", the call fails after the first failed run.`, []string{raise}},
		{"builtin progress", "The call does not wait.", []string{"TestExamplePlanner_ThePlannerReadsTheProgressOfTheWorkersWhileTheyRun"}},
		{"builtin issue_state", "A read that fails gives found false and the cause in error.", []string{"TestIssueState_AReadThatFailsGivesTheErrorAndNoState"}},
		{"keyword pr_closing.pr", "Do not pass it with item.", []string{bothSeen}},
		{"keyword pr_closing.item", "Do not pass it with pr.", []string{bothSeen}},
		{"keyword item_comment.forbid_text", "The call fails before it posts when one matches a line of the text.", []string{forbid}},
		{"keyword item_create.forbid_text", "The call fails before it files the item when one matches a line of the title or of the body.", []string{forbid}},
		{"keyword pr_review.head", "The forge posts nothing when the head of the pull request is another.", []string{moved}},
		{"builtin pr_review", "The forge posts nothing when the pull request is not open or its head is not head.", []string{moved, "TestPullsReview_APullRequestThatIsNotOpenPostsNothing"}},
	}
}

// docPins lists every pin. A function holds the list, so no package variable does.
func docPins() []docPin {
	pins := []docPin{
		{"keyword merge.gate", "The call fails when the value is no gate of this run, and when the gate gave no verdict.", []string{"TestMerge_AGateWithOneStepThatIsNotAPassIsNotTrusted", "TestMerge_AStatusIsPostedOnlyForAPassedGateOfThisRun"}},
		{"keyword merge.gate", "A gate with a failed step rejects every member and merges none.", []string{"TestMerge_AFailedGateIsNotTrustedEvenWhenTheValueClaimsAPass"}},
		{"keyword pr_feedback.authors", "A thread of a listed login stays when its state fits the state keyword, and a thread of any other login goes.", []string{
			"TestPRFeedback_AnAuthorMatchesWithOrWithoutTheBotSuffixAndAGraphQLBotTypeIsABot",
			"TestPRFeedback_TheDefaultsKeepTheUnresolvedThreadsOfEveryAuthorAndTheKeywordsSelectTheRest",
		}},
	}

	pins = append(pins, namePins("topic", "send.topic", "recv.topic")...)
	pins = append(pins, namePins("key", "publish.key", "progress.key")...)
	pins = append(pins, keyScopePins()...)
	pins = append(pins, hostPins()...)
	pins = append(pins, swarmPins()...)
	pins = append(pins, runSetPins()...)
	pins = append(pins, pushTagPins()...)
	pins = append(pins, leasePins()...)
	pins = append(pins, ruleVerbPins()...)

	return append(pins, readPins()...)
}

// docRows holds the text of each help text row by its row name.
func docRows() map[string]string {
	rows := map[string]string{}

	for name, doc := range builtinDocs() {
		rows["builtin "+name] = doc
	}

	for builtin, keywords := range workflow.KeywordDocs() {
		for keyword, entry := range keywords {
			rows["keyword "+builtin+"."+keyword] = entry.Doc
		}
	}

	return rows
}

// sentencesOf splits a help text at each period that ends a sentence. A period that follows a space or a comma, as in "_, . and -", or that a quote follows, ends none.
func sentencesOf(text string) []string {
	var sentences []string

	start := 0

	for _, at := range regexp.MustCompile(`[^ ,]\. `).FindAllStringIndex(text, -1) {
		sentences = append(sentences, text[start:at[1]-1])
		start = at[1]
	}

	return append(sentences, text[start:])
}

// claimWordPattern reads the words with which a sentence says what a call does, refuses, requires or never does.
func claimWordPattern() *regexp.Regexp {
	return regexp.MustCompile(`(?i)\b(?:only|never|always|ignores?|refus\w*|fails?|does not|do not|posts nothing|ends the (?:run|item|call|step)|again|same key|reserved|starts with|must|cannot|stops|waits)\b`)
}

// unpinnedClaims lists the sentences of a text that hold a claim word and that the pinned sentences do not list.
func unpinnedClaims(text string, pinned []string) []string {
	var unpinned []string

	for _, sentence := range sentencesOf(text) {
		if claimWordPattern().MatchString(sentence) && !slices.Contains(pinned, sentence) {
			unpinned = append(unpinned, sentence)
		}
	}

	return unpinned
}

// proofRoots are the folders that hold the proof tests: the packages of the module and the command.
func proofRoots() []string {
	return []string{"..", filepath.Join("..", "..", "cmd")}
}

// proofTests lists the folders of the test functions of the test files under the roots, by name of the function.
func proofTests(t *testing.T, roots ...string) map[string][]string {
	t.Helper()

	names := map[string][]string{}
	fset := token.NewFileSet()

	for _, root := range roots {
		require.NoError(t, filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}

			if entry.IsDir() && entry.Name() == "testdata" {
				return filepath.SkipDir
			}

			if entry.IsDir() || !strings.HasSuffix(path, "_test.go") {
				return nil
			}

			found, err := testFuncNames(fset, path)
			for _, name := range found {
				names[name] = append(names[name], filepath.Dir(path))
			}

			return err
		}))
	}

	return names
}

// testFuncNames lists the names of the test functions of one Go file. A method is no test.
func testFuncNames(fset *token.FileSet, path string) ([]string, error) {
	file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}

	var names []string

	for _, decl := range file.Decls {
		if fn, isFunc := decl.(*ast.FuncDecl); isFunc && fn.Recv == nil && strings.HasPrefix(fn.Name.Name, "Test") {
			names = append(names, fn.Name.Name)
		}
	}

	return names, nil
}

func TestDocPins_EachPinnedSentenceIsASentenceOfItsRowAndNamesProofTestsThatExist(t *testing.T) {
	t.Parallel()

	rows := docRows()
	proofs := proofTests(t, proofRoots()...)

	for _, pin := range docPins() {
		text, found := rows[pin.row]
		require.True(t, found, "the pin names the row %s, which no help text has", pin.row)
		assert.Contains(t, sentencesOf(text), pin.sentence, "the row %s no longer says the pinned sentence. Read its proof again: %v", pin.row, pin.proofs)
		assert.NotEmpty(t, pin.proofs, "the pin of %s names no proof test", pin.row)

		for _, proof := range pin.proofs {
			assert.NotEmpty(t, proofs[proof], "the proof test %s of the row %s does not exist", proof, pin.row)
		}
	}
}

func TestDocPins_ASentenceWithAClaimWordInAnyRowIsPinned(t *testing.T) {
	t.Parallel()

	pinned := map[string][]string{}

	for _, pin := range docPins() {
		pinned[pin.row] = append(pinned[pin.row], pin.sentence)
	}

	rows := docRows()

	for row, text := range rows {
		assert.Empty(t, unpinnedClaims(text, pinned[row]), "the row %s has a sentence with a claim word that no pin lists. Pin it to a proof test, or read it with a reader", row)
	}

	assert.Greater(t, len(rows), 300)
	assert.Greater(t, len(pinned), 60)
}

func TestDocPins_TheClaimWordGateRefusesASentenceThatNoPinListsAndTheSplitKeepsAGrammarSentenceWhole(t *testing.T) {
	t.Parallel()

	text := "the key to set. It never stops the run. " + nameGrammar + ` A key that starts with "beehest." is reserved.`

	assert.Equal(t, []string{"the key to set.", "It never stops the run.", nameGrammar, `A key that starts with "beehest." is reserved.`}, sentencesOf(text))
	assert.Equal(t, []string{"It never stops the run."}, unpinnedClaims("A neutral sentence. It never stops the run.", []string{"A neutral sentence."}))
	assert.Empty(t, unpinnedClaims("A neutral sentence. It never stops the run.", []string{"It never stops the run."}))
	assert.Empty(t, unpinnedClaims("A neutral sentence. It halts the run.", nil), "a sentence with no claim word needs no pin")

	for _, word := range []string{"must", "cannot", "stops", "waits", "fails", "fail", "does not", "do not", "posts nothing"} {
		assert.Equal(t, []string{"It " + word + " here."}, unpinnedClaims("It "+word+" here.", nil), "the word %s is a claim word", word)
	}
}

func TestDocPins_ARuleVerbIsAClaimWordInAnyOrderAndOnEveryRepeat(t *testing.T) {
	t.Parallel()

	const fails, waits = "A call without a model fails.", "The call does not wait."

	assert.Equal(t, []string{fails, waits}, unpinnedClaims(fails+" "+waits, nil))
	assert.Equal(t, []string{waits, fails}, unpinnedClaims(waits+" "+fails, nil))
	assert.Equal(t, []string{fails, fails}, unpinnedClaims(fails+" "+fails, nil))
	assert.Empty(t, unpinnedClaims("It is not here. It has nothing. It runs without a host unless asked.", nil), "these words are no claim words")
}

func TestDocPins_AClaimWordInsideALongerWordIsNoClaimAndACapitalLetterIsOne(t *testing.T) {
	t.Parallel()

	inside := []string{"The stopsign is red.", "It waitsfor a reply.", "It cannots go.", "Its onlyness is plain.", "The mustard is hot.", "The failsafe is on.", "The run failed.", "It does nothing.", "Its posts nothingness is plain.", "A redo not a repeat."}
	for _, sentence := range inside {
		assert.Empty(t, unpinnedClaims(sentence, nil), "%q holds no claim word", sentence)
	}

	for _, sentence := range []string{"Cannot be empty.", "It MUST be set.", "The call Does Not wait.", "A call without a model FAILS."} {
		assert.Equal(t, []string{sentence}, unpinnedClaims(sentence, nil), "%q holds a claim word", sentence)
	}
}
