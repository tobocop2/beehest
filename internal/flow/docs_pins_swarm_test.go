package flow

// runSetPins pins the sentences that say which runs a call takes and how it waits for them.
func runSetPins() []docPin {
	const (
		stranger    = "TestRunSet_ARunThatRoundPassReturnedIsAChildForTheCallSitesOfEachBuiltinThatTakesRuns"
		noDeadline  = "TestWait_NoTimeoutKeywordStillWaitsForTheAnswer"
		neverReturn = "A run that neither call returned in this run fails the call."
	)

	return []docPin{
		{"builtin progress", "The call does not wait.", []string{"TestExamplePlanner_ThePlannerReadsTheProgressOfTheWorkersWhileTheyRun"}},
		{"builtin gather", `With fail "raise", the call fails after the first failed run.`, []string{"TestSpawnGather_FailRaiseCancelsTheOpenChildrenAndRaisesAfterTheStep"}},
		{"keyword progress.runs", "A run that neither call returned fails the call.", []string{"TestProgress_RefusesARunThatThisRunDidNotSpawn", "TestProgress_RefusesRunsThatSpawnDidNotReturn", stranger}},
		{"keyword cancel.run", neverReturn, []string{"TestCancel_RefusesARunThatThisRunDidNotSpawnAndAValueThatIsNoRun", stranger}},
		{"keyword first_of.runs", neverReturn, []string{"TestFirstOf_ARunThatIsNotAChildOfThisRunIsRefused", stranger}},
		{"keyword first_of.runs", "A run that an earlier first_of call returned does not win again.", []string{"TestFirstOf_ARunThatAnEarlierCallReturnedDoesNotWinAgain", "TestFirstOf_ARunThatACallReturnedInRunsDoesNotWinAgain"}},
		{"keyword first_of.topics", `A message on one of them ends the call with kind "message".`, []string{"TestFirstOf_AMessageOfAnotherCallStaysForItsOwnCall"}},
		{"keyword first_of.timeout", "No value waits with no deadline.", []string{"TestFirstOf_ATurnThatEndsWithNoEventReadsTheRunsAgain"}},
		{"keyword gather.runs", neverReturn, []string{"TestGather_RefusesARunThatAUserStarted", "TestGather_RefusesARunThatAnotherRunSpawned", "TestGather_RefusesARunIdThatNoSpawnReturned", stranger}},
		{"keyword gather.fail", `"raise" cancels the open runs at the first failed run and then fails the call.`, []string{"TestSpawnGather_FailRaiseCancelsTheOpenChildrenAndRaisesAfterTheStep"}},
		{"keyword gather.timeout", "No value waits with no deadline.", []string{"TestGather_TheDefaultWaitsForEveryRun"}},
		{"keyword spawn.base", "For a round item it must equal the base of the round.", []string{
			"TestRoundTree_ASpawnWhoseBaseDiffersFromTheBaseOfTheRoundItemStartsNoChildAndNamesBothBases",
			"TestRoundTree_ASpawnWhoseBaseIsTheBaseOfTheRoundItemStartsItsChild",
		}},
		{"keyword stream.timeout", "The call waits at most this long for a new entry.", []string{"TestAcceptance853_WithNoNewEntryTheStepWaitsTheTimeoutAndReturnsNothingWhileTheChildWorks"}},
		{"keyword wait.timeout", "No value waits with no deadline.", []string{noDeadline, "TestRun_TheWaitForTheOwnerHasNoDeadline"}},
		{"keyword wait.quorum", "the number of people in to who must answer.", []string{"TestWait_AQuorumOfNamedPeopleEndsTheWait", "TestWait_ADeadlineEndsAQuorumThatNobodyReached"}},
		{"keyword wait.schema", "a JSON Schema that each answer must fit.", []string{"TestReply_RefusesAnAnswerThatFailsTheSchema", "TestWaitSchema_DropsAVoiceThatFailsTheSchema"}},
		{"keyword publish.value", "It must be JSON-safe and at most 65536 bytes as JSON.", []string{"TestPublish_RefusesAValueThatTheRunCannotKeep"}},
		{"keyword send.value", "It must be JSON-safe and at most 65536 bytes as JSON.", []string{"TestSend_RefusesABadTopicAValueThatIsNotJSONAndABadCall", "TestMessageValue_RefusesAValueOverTheCap"}},
	}
}
