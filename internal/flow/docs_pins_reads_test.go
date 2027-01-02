package flow

// readPins pins the sentences of the help texts of the calls that read the forge or the tracker and of the calls that write to a pull request or an issue.
func readPins() []docPin {
	const (
		unknownLabel = "TestAddLabels_AnUnknownLabelIsRefusedBeforeAnyPost"
		noLabelMade  = "TestAddLabels_AnUnknownLabelIsRefusedAndMakesNoLabel"
		labelRefused = "TestPullsTag_ALabelThatTheRepositoryLacksIsRefusedAndWritesNothing"
		stoneRefused = "TestPullsTag_AMilestoneThatTheRepositoryLacksIsRefusedAndWritesNothing"
		engineRow    = "TestPRChecks_ACheckRunWithAnEngineNameIsNeverTheEnginesOwnWhateverTheWriterPosted"
		moved        = "TestPullsEdit_ATextThatMovedIsRefusedBeforeAnyWrite"
		raised       = "TestPREdit_AForgeThatRefusesTheAuthorStopsTheStepAndRecordsNoOldText"
		handSettings = "TestHandOff_TheGuardsGetTheSettingsOfTheCallAndTheFactsOfTheMember"
		forbidden    = "TestForbidText_AMatchRefusesTheStepBeforeThePostAndNamesThePatternNotTheText"
		headMoved    = "TestPullsReview_ARefusedHeadMovePostsNothing"
		oneOfTwo     = "TestPRClosing_ACallWithBothAnItemAndAPullRequestIsRefusedBeforeAnyRead"
	)

	return []docPin{
		{"builtin item_list", "held_by is the assignees that are not the account of the tracker.", []string{
			"TestItemList_ARowNamesTheOtherPeopleThatHoldTheItem", "TestGithubItemList_NamesTheOtherPersonThatHoldsAnIssue",
		}},
		{"builtin base_tip", "Fetch the base branch and return commit, tree and refused: the tip commit of the base on the forge, its tree, and the members that a run of an own item may not build, each with item and reason.", []string{
			"TestBaseTip_ReturnsTheCommitAndTheTreeOfTheBase", "TestForeignCode_AForeignMemberOfABatchIsRejectedBeforeAnyGateAndTheOthersLand", "TestForeignCode_AReplayKeepsTheMembersThatTheFirstRunRefused",
		}},
		{"builtin base_tip", "A tip with no commit ends the step.", []string{"TestBaseTip_ATipWithNoCommitIsAFailedRead"}},
		{"builtin pr_fetch", "The files of the item folder stay as they are.", []string{"TestFetchedHead_TheReadOnlyAgentOpensTheFilesOfThePullRequestAndTheItemFolderStays"}},
		{"builtin pr_fetch", "An agent call with edits = False and at = head reads the files of the pull request.", []string{"TestFetchedHead_TheReadOnlyAgentOpensTheFilesOfThePullRequestAndTheItemFolderStays", "TestFetchedHead_TheAgentGetsTheHeadThatTheFetchReturned"}},
		{"builtin pr_fetch", "A gate and a command with at = head test it.", []string{"TestFetchedHead_AGateAtTheFetchedHeadIsRedForAPullRequestThatBreaksItAndTheBaseAloneIsGreen", "TestFetchedHead_ACommandAtTheFetchedHeadReadsTheFilesOfThePullRequest"}},
		{"builtin pr_fetch", "A run of an own item fetches only a pull request of the owner.", []string{"TestForeignCode_ARunOfAnOwnItemFetchesOnlyAPullRequestOfTheOwner"}},
		{"builtin pr_fetch", "A pull request of another account, or one whose author cannot be read, gives an error and is not fetched.", []string{
			"TestForeignCode_ARunOfAnOwnItemFetchesOnlyAPullRequestOfTheOwner", "TestForeignCode_ABuildThatCannotReadTheAuthorFetchesNothing",
		}},
		{"keyword base_tip.members", "A call with no members is refused.", []string{"TestBaseTip_ACallThatDoesNotNameItsMembersIsRefusedBeforeAnyRead"}},
		{"keyword base_tip.members", "A member whose pull request another account wrote, that has no pull request, or whose author cannot be read is refused.", []string{
			"TestForeignCode_AForeignMemberOfABatchIsRejectedBeforeAnyGateAndTheOthersLand",
		}},
		{"keyword base_tip.members", `A run pinned to a build host with credentials = "none" refuses none.`, []string{"TestBaseTip_APinnedRunRefusesNoMember"}},
		{"builtin hand_off", "Only merged, rejected, deferred, note and moved hold data.", []string{
			"TestHandOff_OnlyMergedRejectedDeferredNoteAndMovedHoldDataOnEveryPath",
		}},
		{"keyword hand_off.hold", "A member with this label is refused.", []string{"TestHandOver_AHeldDraftAndARepoOfAnotherProjectAreRefusedWithNoWrite", handSettings}},
		{"keyword hand_off.own", "A commit of a pull request of ours with another address is refused.", []string{"TestIdentity_ACommitOfOursWithAnotherAddressIsNotHandedOver", handSettings}},
		{"builtin issue_assignees", "An issue that nobody holds gives an empty list, and a read that fails ends the run.", []string{
			"TestIssueAssignees_ReturnsTheLoginsThatHoldTheIssue", "TestIssueAssignees_AFailedReadNamesTheIssueAndAnIssueBelowOneIsRefused",
		}},
		{"builtin issue_edit", "A label or a milestone that the repository lacks is refused, and no label is made.", []string{labelRefused, stoneRefused, unknownLabel, noLabelMade}},
		{"keyword issue_edit.add", "A name that the repository has no label of is refused.", []string{labelRefused, unknownLabel}},
		{"keyword issue_edit.milestone", "A title that no milestone of the repository has is refused.", []string{stoneRefused, "TestSetMilestone_ATitleThatNoMilestoneHasIsRefusedAndWritesNothing"}},
		{"keyword issue_edit.failure", `"raise" ends the run when the edit fails.`, []string{"TestIssueEdit_FailureReturnKeepsTheRedactedCauseAndFailureRaiseEndsTheRun"}},
		{"builtin landing_proof", "Check on the forge that each landed member is on the base, and return unproven, the members that the forge cannot show there, each with item and reason.", []string{
			"TestLandingProof_ListsTheMembersItCannotFindOnTheBase", "TestProve_AMemberWhoseHeadIsNotOnTheBaseAndNotOnTheVehicleIsUnprovenAndNeverLanded",
		}},
		{"builtin merge", "With a gate that this run recorded, it merges only the union that the gate judged.", []string{
			"TestMerge_AMemberWithAPassedGateOfThisRunMergesAndGetsItsStatuses", "TestMerge_AGateOfThisRunOnAnotherTreeThanTheFoldPostsNoStatusAndMergesNothing",
		}},
		{"keyword merge.hold", "A member with this label is refused.", []string{"TestScript_M31_AHeldPullRequestIsNotMergedAndTheStepSaysWhy", "TestMerge_ARefusalInsideTheUnionStopsTheLoopAndReturnsTheRest"}},
		{"builtin pr_checks", "The call reads once and never waits.", []string{
			"TestPRChecks_ReadsTheChecksOfThePullRequestOfTheItemAndFoldsThemToAState", "TestPRChecks_AWaitLoopOfReadAndSleepStopsAtTheFirstAnswerThatIsNotPending",
		}},
		{"builtin pr_checks", "A head whose checks are all skipped is pending, unless vars.allow_no_checks is true.", []string{
			"TestPRChecks_OnlySkippedChecksArePendingUnlessTheProjectAllowsNoChecks",
		}},
		{"builtin pr_checks", "A canceled run of another event than the pull request, such as the push of a tag, is listed and not counted when a pull_request run of the same check passed, or when the forge does not require it and the pull request has a run of its own.", []string{
			"TestPRChecks_ARunOfAnotherEventIsListedAndNotCounted", "TestTallyChecks_ARunOfAnotherEventCountsOnlyWhenItIsACheckOfThePullRequest",
			"TestPRChecks_ACanceledRunOfAnotherEventReadsWhichChecksTheForgeRequires",
		}},
		{"builtin pr_checks", "A canceled run whose job reached its time limit counts as failed, and so does a canceled run whose annotations cannot be read.", []string{
			"TestPRChecks_ACanceledRunAtItsTimeLimitIsAFailedCheck",
		}},
		{"builtin pr_checks", "A row is the engine's own only when it is a bare commit status with an engine name that the account of the writer role posted.", []string{
			engineRow, "TestPRChecks_AnEngineNamedRowWithALinkAndNoWorkflowIsNeverTheEnginesOwn", "TestPRChecks_AnEngineNamedRowWithAWorkflowAndNoLinkIsNeverTheEnginesOwn",
			"TestPRChecks_ARowWithAnEngineNameFromAnotherPosterCountsLikeAnyCheck",
		}},
		{"builtin pr_checks", "A check run, which names a workflow or a link, never is, whatever its name, and a row with that name from another account counts like any check.", []string{
			engineRow, "TestPRChecks_ARowWithAnEngineNameFromAnotherPosterCountsLikeAnyCheck",
		}},
		{"keyword pr_checks.require", "the names of the checks that must be present.", []string{"TestPRChecks_ARequiredNameThatNoCheckHasIsMissingAndLeavesTheStatePending"}},
		{"builtin pr_edit", "A text that is the same on the forge writes nothing, and an expected text that the forge no longer has is refused.", []string{
			"TestPREdit_TheTextThatIsOnThePullRequestAlreadyWritesNothingAndGivesChangedFalse", "TestPREdit_ATextThatChangedSinceTheRunReadItIsRefusedAndWritesNothing", moved,
		}},
		{"builtin pr_edit", "A pull request of another account is refused.", []string{"TestPullsEdit_APullRequestOfAnotherAuthorIsRefusedAndWritesNothing", raised}},
		{"keyword pr_edit.expect_title", "The call is refused when the title on the forge is neither this text nor the new title.", []string{moved, "TestPullsEdit_AnExpectedTextIsAcceptedWhenThePullRequestHasTheNewTextAlready"}},
		{"keyword pr_edit.expect_body", "The call is refused when the body on the forge is neither this text nor the new body.", []string{moved, "TestPullsEdit_AnExpectedTextIsAcceptedWhenThePullRequestHasTheNewTextAlready"}},
		{"keyword pr_edit.failure", `"raise" ends the run when the edit fails.`, []string{raised}},
		{"builtin pr_open", "A pull request that is open on the branch of the item is not written again.", []string{"TestPullsOpen_AnOpenPullRequestIsNotWrittenWhateverItsBodyHolds"}},
		{"keyword pr_open.parent", "A parent with no pull request fails the call.", []string{"TestPullsOpen_AParentThatMergedOrHasNoPullRequest"}},
		{"builtin pr_state", "A read that fails ends the run.", []string{"TestPRState_AReadThatFailsEndsTheStepWithAnError"}},
		{"builtin pr_take", "Return code, lines and pr, and a refusal ends the item.", []string{
			"TestPRTakeStep_TheStepPicksTheModeAndTheHoursBecomeDurations", "TestPRTakeStep_TheResultHoldsTheLinesAndThePullRequestOfTheCall", "TestPRTakeStep_ARefusalOfTheTakeEndsTheItemWithItsLines",
		}},
		{"keyword integration_pull.failure", `"raise" stops the item when the forge refuses a write.`, []string{"TestRoundIntegration_AFailedForgeCallInARoundItemStopsTheItemAndRecordsNoPullRequest"}},
		{"keyword integration_pull.forbid_text", "A title that matches is left out.", []string{"TestRun_ATitleThatMatchesAForbiddenPatternIsNotCopiedIntoTheBody"}},
		{"builtin issue_state", "A read that fails gives found false and the cause in error.", []string{"TestIssueState_AReadThatFailsGivesTheErrorAndNoState"}},
		{"keyword pr_closing.item", "Do not pass it with pr.", []string{oneOfTwo}},
		{"keyword pr_closing.pr", "Do not pass it with item.", []string{oneOfTwo}},
		{"keyword item_comment.forbid_text", "The call fails before it posts when one matches a line of the text.", []string{forbidden}},
		{"keyword item_create.forbid_text", "The call refuses the text and files no item when one matches a line of the title or of the body.", []string{forbidden, "TestItemWrite_ACreateWithFailureReturnGivesTheCauseAndTheRunGoesOn"}},
		{"keyword pr_review.head", "The forge posts nothing when the head of the pull request is another.", []string{headMoved}},
		{"builtin pr_review", "The forge posts nothing when the pull request is not open or its head is not head.", []string{headMoved, "TestPullsReview_APullRequestThatIsNotOpenPostsNothing"}},
		{"keyword pr_comment.failure", `"raise" ends the run when the post fails.`, []string{"TestPRWrite_ACommentThatFailsWithTheDefaultFailureEndsTheRun"}},
		{"keyword pr_review.failure", `"raise" ends the run when the post fails.`, []string{"TestPRReview_ARefusedReviewWithTheDefaultFailureEndsTheRun"}},
		{"keyword pr_thread_resolve.failure", `"raise" ends the run when the resolve fails.`, []string{"TestPRThreadResolve_AFailedResolveStopsTheStep"}},
		{"builtin preflight", "A stop that it finds also ends the item with that code.", []string{"TestPreflight_AStopOfAStepWithNoNameIsReportedAsPreflight"}},
		{"keyword preflight.head", "A pull request with another head stops with head moved.", []string{"TestCheck_EachStopHasItsCodeAndRecovery"}},
		{"keyword preflight.head", "While the forge still gives the head from before the push of this head, the call reads again for about 30 seconds, and then stops with head late.", []string{
			"TestLateHead_APreflightAfterAPushWaitsForTheForgeToGiveThePushedHead", "TestLateHead_TheWaitEndsWithAStopThatDoesNotSayThatTheHeadMoved",
		}},
		{"keyword preflight.head", "An empty value checks nothing, and a value of another length is refused.", []string{
			"TestCheck_AShortOrLongSHAIsRefusedRatherThanCompared", "TestCheck_AnUnchangedPullRequestReportsOK", "TestPreflight_ALeftOutKeywordChecksNothingOfThatKind",
		}},
		{"keyword preflight.base", "A pull request that targets another branch stops with base changed.", []string{"TestCheck_EachStopHasItsCodeAndRecovery"}},
		{"keyword preflight.stacked_on", "A pull request that targets it passes the check of base too, because the forge moves the pull request to base when the parent merges.", []string{"TestCheck_AStackedPullRequestPassesOnTheBranchOfItsParentAndOnTheBase", "TestExampleLoop_AStackedChildGoesOnToItsApprovalWhileItsParentIsOpenAndAfterItMerged"}},
		{"keyword preflight.stacked_on", "The call reads it only with base.", []string{"TestCheck_AStackedPullRequestPassesOnTheBranchOfItsParentAndOnTheBase"}},
		{"keyword push.expect", "the commit that the branch must hold now.", []string{
			"TestPusher_PushToABranchThatMovedIsRefusedAndNamesTheBranch", "TestPush_TheEnginePushesTheHeadToTheBranchWithALease",
		}},
		{"keyword push.expect", "No value allows a new branch or a fast forward only.", []string{
			"TestPusher_PushLandsTheHeadOfTheLaneOnTheBranchOfTheRemoteWithAndWithoutALease", "TestPulls_PushWithNoLeaseTakesAFastForwardAndRefusesABranchThatMovedAway",
		}},
		{"keyword command.failure", `"raise" ends the run on an error of the step.`, []string{"TestCommandFailure_TheDefaultRaisesAndEndsTheRun"}},
		{"keyword gate.head", "A gate of a newer head stops this gate.", []string{
			"TestSuperseded_AGateThatRunsForAnOldHeadStopsWhenTheGateOfTheNewHeadIsQueued", "TestSuperseded_AGateThatWaitsInTheQueueForAnOldHeadNeverStarts",
		}},
		{"keyword gate.head", "It does not choose the commit that the gate tests: that is the head of the item folder, or the commit in at.", []string{
			"TestGateAt_TheGateReportsTheFetchedHeadAndAnEmptyAtTheItemFolder", "TestGateAt_ACallThatDoesNotSayWhatItTestsOrNamesAnotherCommitIsRefused",
		}},
		{"keyword gate.at", "The gate tests that commit and reports it.", []string{"TestFetchedHead_AGateAtTheFetchedHeadIsRedForAPullRequestThatBreaksItAndTheBaseAloneIsGreen"}},
		{"keyword gate.at", "Any other commit is refused, and so is a call with run and host.", []string{"TestGateAt_ACallThatDoesNotSayWhatItTestsOrNamesAnotherCommitIsRefused"}},
		{"keyword gate.at", "After a pr_fetch, a gate needs at.", []string{"TestGateAt_ACallThatDoesNotSayWhatItTestsOrNamesAnotherCommitIsRefused", "TestGateAt_TheDryRunRefusesTheSameCalls"}},
		{"keyword gate.at", "An empty text tests the item folder.", []string{"TestGateAt_TheGateReportsTheFetchedHeadAndAnEmptyAtTheItemFolder"}},
		{"keyword command.at", "The program runs in a checkout at that commit, and with host in a clone on the build host.", []string{"TestFetchedHead_ACommandAtTheFetchedHeadReadsTheFilesOfThePullRequest", "TestGateAt_ACommandOnAHostRunsAtTheHeadOfAGateAndItsRecordNamesTheCommit"}},
		{"builtin command", "With host, the program gets files of the repository only with at.", []string{"TestDryRun_ACommandThatNeedsAFileOfTheRepositoryIsRefusedOnARemoteBuildHostBeforeAnAgentStarts"}},
		{"keyword command.at", "Any other commit is refused.", []string{"TestGateAt_ACallThatDoesNotSayWhatItTestsOrNamesAnotherCommitIsRefused"}},
		{"keyword command.at", "After a pr_fetch, a call needs at.", []string{"TestGateAt_ACallThatDoesNotSayWhatItTestsOrNamesAnotherCommitIsRefused", "TestGateAt_TheDryRunRefusesTheSameCalls"}},
		{"keyword command.at", "An empty text runs the program in the item folder.", []string{"TestGateAt_TheGateReportsTheFetchedHeadAndAnEmptyAtTheItemFolder"}},
		{"builtin round_cut", "Return lines, and a refusal ends the item.", []string{
			"TestRoundCutStep_TakesTheRomanNumeralOfTheNewBaseAfterItsLastDash", "TestRoundCutStep_ARefusedCutEndsTheItemWithTheLinesOfTheRefusal",
		}},
		{"keyword round_cut.pr", "It is above 0, and the cut is refused until it is merged.", []string{
			"TestRoundSteps_AnArgumentThatTheToolRefusedIsRefusedBeforeAnyWriteAndNamesTheArgument", "TestRun_AnIntegrationPullRequestThatIsNotMergedRefusesBeforeAnythingChanges",
		}},
		{"keyword round_land.head", "The landing merges only this head.", []string{
			"TestLand_MergesThePinnedHeadWhenTheBaseTipIsTheRecordedOne", "TestLand_AMovedHeadIsHeadMovedAndWritesNothing", "TestMergePR_MergesOnlyTheGatedHead",
		}},
		{"builtin round_pass", "It runs only in a round item.", []string{"TestRoundPass_TheBuiltinsRefuseAnItemThatIsNoRoundAndASecondNextPass"}},
		{"builtin round_pass", "For a project with a writer entry in credentials, the first pass fails on a base branch that does not require a pull request and the statuses beehest/gate and beehest/review.", []string{
			"TestRoundPass_TheFirstPassRefusesABaseThatLacksARuleAndTheAdviceStartsTheRound", "TestRoundWrites_BaseRulesAreThoseOfAProjectWithCredentialsOnly",
		}},
		{"builtin round_pass", "The first pass also fails on a base branch that does not accept a merge commit.", []string{
			"TestRoundPass_TheFirstPassRefusesABaseThatLacksARuleAndTheAdviceStartsTheRound", "TestRoundWrites_ABaseThatAcceptsNoMergeCommitIsRefusedWithTheRuleAndTheFix",
		}},
		{"builtin stream", "The call waits up to the timeout for a new entry.", []string{"TestAcceptance853_WithNoNewEntryTheStepWaitsTheTimeoutAndReturnsNothingWhileTheChildWorks"}},
		{"keyword item_create.operator", "true marks the item as one that only the operator resolves.", []string{
			"TestExampleFiling_AParkedFindingIsFiledOnceWithTheKeyOfItsIdTheTemplateHowItWasFoundAndNoAssignee", "TestCreate_FilesTheOperatorFlagAsTheOperatorLabelBesideTheSeverity",
		}},
		{"keyword item_create.failure", `"raise" ends the run when the tracker or forbid_text refuses the item.`, []string{
			"TestItemWrite_AWriterErrorFailsTheCallAndPassesTheRedactor", "TestForbidText_AMatchRefusesTheStepBeforeThePostAndNamesThePatternNotTheText",
		}},
		{"keyword item_create.operator", "A tracker with no labels refuses it.", []string{"TestOperator_TheLocalStoreRefusesItPlainly"}},
		{"keyword item_create.shared", "true uses the key as it is, so every run of this engine that gives the same key gets the same item.", []string{"TestItemWrite_ASharedKeyIsTheKeyOfTheCallInEveryRun"}},
		{"keyword item_list.label", "the label that an item must carry.", []string{"TestItemList_ReturnsTheItemsOfTheLabelAsOneRecordedStep"}},
		{"keyword agent.pin", "The step starts only when the head of the work tree equals it.", []string{"TestAgentStep_APinThatIsNotTheFolderHeadIsRefusedWithBothCommits"}},
		{"keyword agent.at", "The step runs in a read-only checkout of the pull request at that commit.", []string{"TestFetchedHead_TheReadOnlyAgentOpensTheFilesOfThePullRequestAndTheItemFolderStays"}},
		{"keyword agent.at", "Any other commit is refused, and so is a step that may edit.", []string{"TestFetchedHead_AnyOtherCommitOrAStepThatMayEditIsRefusedBeforeTheAgent"}},
		{"keyword agent.at", "After a pr_fetch, a call with edits = False needs at.", []string{"TestFetchedHead_AReadOnlyCallAfterAFetchThatDoesNotSayWhatItReadsIsRefused", "TestFetchedHead_TheDryRunRefusesAReadOnlyCallThatDoesNotSayWhatItReads"}},
		{"keyword agent.at", "An empty text reads the item folder.", []string{"TestFetchedHead_TheAgentGetsTheHeadThatTheFetchReturned"}},
		{"keyword agent.edits", "False makes the step read-only.", []string{
			"TestAgentStep_EditsFalseGoesToTheAgentRequestAndTheDefaultAllowsEdits", "TestRunner_AStepWithNoEditsStartsWithTheNoEditArgumentsAndLaunch", "TestAgentStep_AReadOnlyCallThatChangedATrackedFileHasAViolation",
		}},
		{"keyword agent.subagents", "False takes the subagent tools of the agent CLI away.", []string{
			"TestAgentStep_OnlySubagentsTrueLetsTheAgentStartSubagents", "TestLaunch_AStepThatMayStartNoSubagentHasOneListOfDeniedTools",
		}},
		{"keyword agent.label", "It never changes what the step does.", []string{"TestAgentStep_ALabelChangesNoFieldOfTheRequestOfTheAgent", "TestAgent_AReadOnlyStepRunsOnTheReviewQueue"}},
		{"keyword agent.output_check", "A reason refuses the output file, so the next try corrects it.", []string{
			"TestOutputCheck_AReasonRefusesTheFileAndTheNextTryCorrectsIt", "TestOutputCheck_WithNoTryLeftTheRunFailsWithTheReason",
		}},
		{"keyword agent.output_check", "It calls no builtin but struct.", []string{
			"TestOutputCheck_ACheckThatCannotJudgeFailsTheStepWithNoOtherTry", "TestOutputCheck_ACheckMayBuildAStruct",
		}},
		{"keyword agent.max_context_percent", "the share of the context window from 0 to 100 at which the step stops.", []string{
			"TestRunner_AContextFigureExactlyAtTheLimitStopsTheRun", "TestAgentStep_AContextLimitThatTheRunComputesOutsideZeroToOneHundredIsRefusedBeforeTheAgentStarts",
		}},
	}
}
