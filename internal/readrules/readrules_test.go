// Package readrules holds one test: every interface of the engine that returns a value with an error is classified, and a read that decides something has a failed-read case.
package readrules_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// roots are the trees that the test walks. It finds every interface by itself, so a new package or a new interface needs no edit here.
var roots = []string{"internal", "cmd"}

// rule says what holds for one method. There is no entry for a whole interface: a new method on any interface fails the test.
// Proof names a test in the package of the interface that injects a failure for the method and asserts the refusal; Needle is the name of the injection in that test:
// a string literal that holds it, a key of a composite literal, or the field that an assignment sets. A word in a comment or the name of a helper does not count.
// Exempt gives the reason why the method is no read that decides a request. NotHeld says that the failed-read case is not proven by this test: the row lists those places as not held.
type rule struct {
	Proof   string
	Needle  string
	Exempt  string
	NotHeld string
}

const (
	mergeProof = "TestRun_AReadThatFailsRefusesTheMerge"
	landProof  = "TestLandPost_AReadThatFailsStopsTheLandingBeforeAnyPost"
	batchProof = "TestProve_AReadThatFailsLeavesTheMemberUnprovenNeverLanded"

	dryWaitHeld = "only the dry run sets this source, and its refusals have their own tests (TestDryRun_AWaitPastTheEndOfItsListIsRefused, TestDryRun_AWaitWithNoDeadlineAndNoEntryIsRefused); a real run reads no such source"
	inAdapter   = "the adapter or the consumer has its own failure tests, and this test does not prove them"

	assigneesHeld   = "the github adapter test TestOptionalReads_ConformToTheFailedReadRules goes red when the read maps a failed command to an empty list; this package cannot drive the adapter"
	associationHeld = "the github adapter test TestAssociation_RefusesAnAnswerThatNamesNoKnownAuthor goes red when the read maps a failed command or an unknown value to an author; this package cannot drive the adapter"
	historyHeld     = "the github adapter fails each history read under a failed command in TestForge_ConformsToForge (CheckForgeFails) and refuses a cut or unreadable list in TestListReads_RefuseAFailedCutOrUnreadableList; the history of cmd/beehest returns the failure in TestPulls_AHistoryReadThatFailsIsAnError, and pr_history stops the step in TestPRHistory_AFailedReadStopsTheStep; this package cannot drive the adapter"
	readyHeld       = "the github adapter test TestOptionalReads_ConformToTheFailedReadRules goes red when the read maps a failed command to an empty list; this package cannot drive the adapter"
	ancestryHeld    = "the merge test TestRun_AnAncestryThatCannotBeReadFailsTheItem goes red when a failed compare is read as a landing; this package cannot drive the merge"
	treesHeld       = "the merge tests TestTree_ATipWhoseTreeCannotBeReadStops and TestTree_ADifferentTreeStillStopsWhenThePathsCannotBeListed go red when a failed tree read passes; this package cannot drive the merge"
	alertsHeld      = "the github adapter test TestOpenAlerts_AFailedReadIsAnError goes red when the read maps a failed command to an empty list, and TestMerge_AlertsOnAndTheReadFailsRefuses covers the merge; this package cannot drive either"
	noEngine        = "a read for display or for a command line, which this test does not prove"
	doesWork        = "the method starts, creates or records something; its error is the result of the action"
)

// rules maps "directory.Interface.Method" to its rule.
// A method with a value and an error that is in no rule fails TestEveryReadOfEveryInterfaceIsClassified.
var rules = map[string]rule{
	"internal/merge.Reads.PRView":             {Proof: mergeProof, Needle: "PRView"},
	"internal/merge.Pins.PullRead":            {Proof: mergeProof, Needle: "PullRead"},
	"internal/merge.Reads.PRList":             {Proof: mergeProof, Needle: "PRList"},
	"internal/merge.Reads.PullCounts":         {Proof: mergeProof, Needle: "PullCounts"},
	"internal/merge.Reads.Committers":         {Proof: mergeProof, Needle: "Committers"},
	"internal/merge.Reads.PRChecks":           {Proof: mergeProof, Needle: "PRChecks"},
	"internal/merge.Reads.OpenChangeRequests": {Proof: mergeProof, Needle: "OpenChangeRequests"},
	"internal/merge.Reads.UnresolvedThreads":  {Proof: mergeProof, Needle: "UnresolvedThreads"},
	"internal/merge.Reads.StackID":            {Proof: mergeProof, Needle: "StackID"},
	"internal/merge.Reads.CanWriteCI":         {Proof: mergeProof, Needle: "CanWriteCI"},
	"internal/merge.Reads.BranchRef":          {Proof: mergeProof, Needle: "BranchRef"},
	"internal/merge.Closings.ClosingRefs":     {Proof: mergeProof, Needle: "closing references"},
	"internal/merge.Approvals.Reviews":        {Proof: mergeProof, Needle: "Reviews"},
	"cmd/beehest.claimResolver.TrackerOf":     {Proof: "TestClaims_AnOwnerReadThatFailsGivesNoIssueNumber", Needle: "failing"},
	"cmd/beehest.prober.Probe":                {Proof: "TestReadiness_ABuildHostThatGivesNoAnswerIsNeverAPass", Needle: "not reached"},
	"cmd/beehest.drainHost.DrainNote":         {Proof: "TestHostDrain_ANoteThatCannotBeReadIsAnErrorBesideTheChange", Needle: "noteErr"},
	"cmd/beehest.approvalReads.PRView":        {Proof: landProof, Needle: "PRView"},
	"cmd/beehest.approvalReads.Committers":    {Proof: landProof, Needle: "Committers"},
	"cmd/beehest.approvalReads.Reviews":       {Proof: landProof, Needle: "Reviews"},
	"internal/merge.Protections.Protection":   {Proof: "TestRun_AFailedReadOfTheProtectionDefersAProjectWithCredentials", Needle: "err"},
	"internal/merge.BanReads.MergeBans":       {Exempt: "a failed read refuses nothing: the round logs it and goes on, and the forge still enforces its rules at the merge (TestRoundWrites_AFailedReadOfTheMergeRulesIsInTheLogAndRefusesNothing)"},
	"internal/merge.Ancestry.Compare":         {Proof: "TestRun_AnAncestryThatCannotBeReadFailsTheItem", Needle: "ancestryErr"},
	"internal/forge.Ancestry.Compare":         {NotHeld: ancestryHeld},
	"internal/landing.ProofReads.Compare":     {Proof: batchProof, Needle: "compareErr"},
	"internal/landing.ProofReads.CommitTree":  {Proof: batchProof, Needle: "treeErr"},
	"internal/landing.ProofReads.TreeBlobs":   {Proof: batchProof, Needle: "blobsErr"},
	"internal/landing.ProofReads.BranchRef":   {Proof: "TestProve_ABranchThatCannotBeReadLeavesTheMemberUnproven", Needle: "branchErr"},
	"internal/landing.versioner.Version":      {Proof: "TestCheckGit_VersionCallFails", Needle: "err"},
	"internal/flow.batchHost.Prove":           {Proof: "TestLandingProof_ListsTheMembersItCannotFindOnTheBase", Needle: "proofErr"},
	"internal/merge.Trees.CommitTree":         {Proof: "TestTree_ATipWhoseTreeCannotBeReadStops", Needle: "CommitTree"},
	"internal/merge.Trees.TreeBlobs":          {Proof: "TestTree_ADifferentTreeStillStopsWhenThePathsCannotBeListed", Needle: "listFail"},
	"internal/merge.Logs.FailedLog":           {Exempt: "the log of a failed check helps the reader; a log that cannot be read leaves the row without text and the check stays red"},
	"internal/merge.AlertReads.OpenAlerts":    {Proof: "TestMerge_AlertsOnAndTheReadFailsRefuses", Needle: "err"},
	"internal/forge.Trees.CommitTree":         {NotHeld: treesHeld},
	"internal/forge.Trees.TreeBlobs":          {NotHeld: treesHeld},
	"internal/forge.Logs.FailedLog":           {Exempt: "the log of a failed check helps the reader; a log that cannot be read leaves the row without text and the check stays red"},
	"internal/forge.AlertReads.OpenAlerts":    {NotHeld: alertsHeld},

	"internal/preflight.Reader.PRView":            {Proof: "TestCheck_AFailedReadIsARefusalThatKeepsItsCause", Needle: "viewErr"},
	"internal/preflight.Reader.BranchRef":         {Proof: "TestCheck_AFailedReadIsARefusalThatKeepsItsCause", Needle: "branchErr"},
	"internal/review.Reader.ReadyMarks":           {Proof: "TestPoll_AFailedReadOfTheReadyMarksOfADraftStopsThePoll", Needle: "ReadyMarks"},
	"internal/forge.AssigneeReads.IssueAssignees": {NotHeld: assigneesHeld},
	"internal/forge.AssociationReads.Association": {NotHeld: associationHeld},
	"internal/forge.ReadyReads.ReadyMarks":        {NotHeld: readyHeld},

	"internal/review.Reader.PRList":            {Proof: "TestPoll_AFailedReadStopsWithAnUnreadError", Needle: "PRList"},
	"internal/review.Reader.PRView":            {Proof: "TestPoll_AFailedReadStopsWithAnUnreadError", Needle: "PRView"},
	"internal/review.Reader.Reviews":           {Proof: "TestPoll_AFailedReadStopsWithAnUnreadError", Needle: "Reviews"},
	"internal/review.Reader.Comments":          {Proof: "TestPoll_AFailedCommentReadOnACurrentPullRequestStopsThePoll", Needle: "Comments"},
	"internal/review.Reader.ReviewComments":    {Proof: "TestReplies_AnUnreadableItemStopsThePoll", Needle: "ReviewComments"},
	"internal/review.Reader.Search":            {Proof: "TestReplies_AFailedSearchStopsThePollForEachKind", Needle: "Search"},
	"internal/review.Reader.PRChecks":          {Proof: "TestCI_ADraftIsSkippedAndAFailedReadStopsThePoll", Needle: "PRChecks"},
	"internal/review.Reader.Title":             {Exempt: "the title only labels a row; a title that cannot be read shows nothing (TestReplies_APullRequestSearchReadsTheReviewPathsAndAFailedTitleShowsNothing)"},
	"internal/review.Reader.CheckNotStarted":   {Exempt: "an annotation that cannot be read counts the check as ran, so the row stays red (TestCI_AFailedAnnotationReadCountsAsRan)"},
	"internal/review.Own.OwnPulls":             {Proof: "TestOwn_AFailedOwnReadStopsThePoll", Needle: "OwnPulls"},
	"internal/review.Stacks.StackID":           {Proof: "TestSweep_AnUnreadableStackIsFlagged", Needle: "StackID"},
	"internal/review.Stacks.DefaultBranch":     {Exempt: "the default branch only explains a base branch on a row; a branch that cannot be read shows unknown (TestSweep_ADefaultBranchThatCannotBeReadIsUnknown)"},
	"internal/review.Pulls.PRView":             {Proof: "TestStanding_ReasonsNameEveryWayThePullRequestIsNotReady", Needle: "PRView"},
	"internal/review.Pulls.OpenChangeRequests": {Proof: "TestStanding_ReasonsNameEveryWayThePullRequestIsNotReady", Needle: "OpenChangeRequests"},
	"internal/review.Pulls.UnresolvedThreads":  {Proof: "TestStanding_ReasonsNameEveryWayThePullRequestIsNotReady", Needle: "UnresolvedThreads"},
	"internal/review.Trees.CommitTree":         {Proof: "TestStanding_ATreeThatCannotBeReadIsAReasonNotAPass", Needle: "trees"},

	"internal/claim.Rows.HeldRows": {Proof: "TestEveryReadAndWriteThatFailsIsARefusalThatKeepsItsCause", Needle: "HeldRows"},
	"internal/claim.Rows.Reclaim":  {Proof: "TestEveryReadAndWriteThatFailsIsARefusalThatKeepsItsCause", Needle: "Reclaim"},

	"internal/flow.queueReader.ItemList":    {Proof: "TestQueue_AFailedReadFailsTheStepAndReturnsNoGuess", Needle: "itemsErr"},
	"internal/flow.queueReader.OpenPulls":   {Proof: "TestQueue_AFailedReadFailsTheStepAndReturnsNoGuess", Needle: "pullsErr"},
	"internal/flow.queueReader.IssueState":  {Proof: "TestIssueState_AReadThatFailsGivesTheErrorAndNoState", Needle: "issueErr"},
	"internal/flow.queueReader.PullClosing": {Proof: "TestPRClosing_AReadOfAPullRequestNumberThatFailsGivesTheCauseInErrorAndNotFound", Needle: "closingErr"},
	"internal/flow.queueReader.MergedPulls": {Proof: "TestQueue_AFailedReadOfTheMergedPullRequestsFailsTheCall", Needle: "mergedErr"},
	"internal/flow.queueReader.PullState":   {Proof: "TestQueue_AFailedReadOfTheRecordedPullRequestFailsTheStepAndReturnsNoGuess", Needle: "stateErr"},
	"internal/flow.reader.Comments":         {Proof: "TestItemRead_AFailedReadFailsTheStep", Needle: "err"},
	"internal/flow.reader.Parent":           {Proof: "TestItemRead_AFailedReadFailsTheStep", Needle: "err"},
	"internal/flow.orchestrators.Others":    {Proof: "TestRun_FailsWhenTheOtherOrchestratorsCannotBeListed", Needle: "fakeOthers"},
	"internal/flow.keptTrees.Kept":          {Proof: "TestKept_AListOfTheKeptFoldersThatFailsEndsTheRunBeforeItsWorkflowFileRuns", Needle: "failAt"},
	"internal/flow.logins.Reset":            {Proof: "TestRateLimit_AFailedUsageReadFailsTheStepAndNamesTheLogin", Needle: "resetErr"},
	"internal/flow.logins.Standing":         {Proof: "TestLoginStep_AFailedStandingReadFailsTheCallAndNamesTheLogin", Needle: "standErr"},
	"internal/flow.trees.Heads":             {Proof: "TestRemoveTree_KeepsTheTreeWhenTheBranchesOfTheRemoteCannotBeRead", Needle: "headsErr"},

	"internal/flow.hostKeeper.LostProof": {Proof: "TestLostJob_AProofReadThatFailsFailsTheGate", Needle: "proofErr"},
	"internal/flow.hostKeeper.Absent":    {Proof: "TestGateHost_AGateOnAHostThatCannotBeReadEndsWithTheErrorOfTheDiskRead", Needle: "unreadable"},
	"internal/flow.hostKeeper.Sized":     {Proof: "TestGateStart_AGateThatAnOlderBuildRecordedEndsWithTheErrorOfASizeTableThatCannotBeRead", Needle: "sizedErr"},
	"internal/flow.hostKeeper.Defer":     {Proof: "TestHostUp_AHostThatCannotBeReadFailsTheCallAndAHostThatIsUpStartsNormally", Needle: "deferErr"},

	"internal/agent.Server.Open":          {Proof: "TestRunner_ARunWhoseServerNamesOtherWorkOrDoesNotAnswerGoesOn", Needle: "the answer cannot be read"},
	"internal/agent.ServerModels.BaseURL": {Proof: "TestRunner_AConfinedServedStepWhoseModelsAnswerCannotBeReadDoesNotStart", Needle: "the models answer cannot be read"},
	"internal/agent.ServerModels.Named":   {Proof: "TestRunner_AConfinedServedStepThatNamesNoModelDoesNotStartWhenItsConfigCannotBeRead", Needle: "the config answer cannot be read"},

	// The two calls of a host job start the job and wait for it. Their errors are the result of the action.
	"internal/flow.HostJobRunner.Submit": {Exempt: doesWork},
	"internal/flow.HostJobRunner.Await":  {Exempt: doesWork},

	// Methods that start, create or record something. The error is the result of the action, not a read that a guard depends on.
	"internal/agent.Caller.Call":          {Exempt: doesWork},
	"internal/cli.Runner.RunFile":         {Exempt: doesWork},
	"internal/cli.Runner.Active":          {Proof: "TestServe_HoldsTheSleepLockOnlyWhileARunIsActive", Needle: "the store does not answer"},
	"internal/cli.HostDrains.Drain":       {Exempt: doesWork},
	"internal/cli.HostDrains.Resume":      {Exempt: doesWork},
	"internal/cli.Starting.JoinRun":       {Exempt: doesWork},
	"internal/cli.Messaging.Answer":       {Exempt: doesWork},
	"internal/cli.Messaging.AnswerWithin": {Exempt: doesWork},
	"internal/flow.agents.Run":            {Exempt: doesWork},
	"internal/flow.logins.Pick":           {Exempt: doesWork},
	"internal/flow.lifecycle.Claim":       {Exempt: doesWork},
	"internal/flow.beats.Beat":            {Exempt: doesWork},
	"internal/flow.beats.Renewed":         {Exempt: doesWork},
	"internal/flow.commands.Run":          {Exempt: doesWork},
	"internal/flow.hostKeeper.Up":         {Exempt: doesWork},
	"internal/flow.writer.Create":         {Exempt: doesWork},
	"internal/flow.treeMaker.Ensure":      {Exempt: doesWork},
	"internal/flow.trees.RemoteHeads":     {Proof: "TestRemoteBranch_AReadOfTheRemoteThatFailsGivesUnreadAndNotFound", Needle: "headsErr"},
	"internal/flow.treeMaker.Holds":       {Exempt: "the read only decides a stop; a clone that cannot be read gives no stop (TestClaimStop_ARemoteThatCannotBeReadIsNoStop)"},
	"internal/forge.Opener.CreatePR":      {Exempt: doesWork},
	"internal/forge.Syncer.MergeBranch":   {Exempt: doesWork},
	"internal/merge.Poster.Post":          {Exempt: doesWork},
	"internal/roundsync.Poster.Post":      {Exempt: doesWork},
	"internal/flow.batchHost.Post":        {Exempt: doesWork},

	// The forge writes of a round: the engine calls each one to write, and the error of the call is the result of the write.
	"internal/flow.rounds.Sync":      {Exempt: doesWork},
	"internal/flow.rounds.Land":      {Exempt: doesWork},
	"internal/flow.rounds.Cut":       {Exempt: doesWork},
	"internal/flow.rounds.Integrate": {Exempt: doesWork},
	"internal/flow.rounds.Take":      {Exempt: doesWork},

	// The reads of the round logic that moved from the remedy tool to the packages of the engine. Each package has failure tests for its calls; this test does not prove them.
	"internal/roundcut.Forge.PRView":               {NotHeld: inAdapter},
	"internal/roundcut.Forge.PRList":               {NotHeld: inAdapter},
	"internal/roundcut.Forge.BranchRef":            {NotHeld: inAdapter},
	"internal/roundintegration.Forge.PRView":       {NotHeld: inAdapter},
	"internal/roundintegration.Forge.PRList":       {NotHeld: inAdapter},
	"internal/roundintegration.Forge.CreatePR":     {Exempt: doesWork},
	"internal/roundintegration.Forge.BranchRef":    {NotHeld: inAdapter},
	"internal/roundintegration.Forge.CommitsAhead": {NotHeld: inAdapter},
	"internal/roundsync.Forge.PRView":              {NotHeld: inAdapter},
	"internal/roundsync.Forge.PRList":              {NotHeld: inAdapter},
	"internal/roundsync.Forge.BranchRef":           {NotHeld: inAdapter},
	"internal/roundsync.Forge.CreatePR":            {Exempt: doesWork},
	"internal/roundsync.Forge.CommitsAhead":        {NotHeld: inAdapter},
	"internal/roundsync.Forge.MergeBranch":         {Exempt: doesWork},
	"internal/takeover.Reader.PRView":              {NotHeld: inAdapter},
	"internal/takeover.Reader.ReviewComments":      {NotHeld: inAdapter},
	"internal/sandbox.Enforcer.Run":                {Exempt: doesWork},
	"internal/sandbox.Enforcer.Start":              {Exempt: doesWork},
	"internal/store.Writer.Create":                 {Exempt: doesWork},

	// Reads with no failed-read case at the consumer in this test. Each method has its own entry, so a new method on one of these interfaces fails the test.
	"internal/cli.Resuming.FailedRuns":            {Proof: "TestResumeFailed_AListThatCannotBeReadIsReportedInTheRealRunAndTheDryRun", Needle: "failedErr"},
	"internal/cli.Forking.Fork":                   {Proof: "TestForkCommand_AForkThatTheClientCannotStartIsReportedAndNamesNoNewRun", Needle: "forkErr"},
	"internal/cli.Resuming.ResumeRun":             {Exempt: doesWork},
	"internal/cli.Rounding.OpenRound":             {Proof: "TestRoundContinue_ARoundThatCannotBeReadStopsBeforeTheRun", Needle: "roundErr"},
	"internal/cli.Rounding.CloseRound":            {Exempt: doesWork},
	"internal/cli.Holding.EngineRuns":             {Proof: "TestRun_AFailureToTellWhetherAnEngineRunsStopsTheCommand", Needle: "runningErr"},
	"internal/cli.Holding.Engine":                 {Proof: "TestStatus_AnEngineThatCannotBeReadFailsTheListInTextAndJSON", Needle: "engineErr"},
	"internal/cli.Messaging.Send":                 {Proof: "TestSend_ReportsTheRefusalOfTheRunAndPrintsNoID", Needle: "err"},
	"internal/cli.Messaging.Say":                  {Proof: "TestSay_ReportsTheRefusalOfTheRunAndPrintsNoID", Needle: "err"},
	"internal/cli.Messaging.Listening":            {Proof: "TestStatusFollow_ARunThatTakesNoMessageIsFollowedReadOnly", Needle: "listeningErr"},
	"internal/cli.Reading.Status":                 {NotHeld: noEngine},
	"internal/cli.Reading.Steps":                  {NotHeld: noEngine},
	"internal/cli.Reading.Lanes":                  {NotHeld: noEngine},
	"internal/cli.Reading.Published":              {Proof: "TestStatus_APublishedReadThatFailsFailsTheEventsView", Needle: "publishedErr"},
	"internal/cli.Reading.Schedules":              {Proof: "TestStatus_AScheduleThatCannotBeReadFailsTheListInTextAndJSON", Needle: "schedulesErr"},
	"internal/cli.Reading.Days":                   {Proof: "TestStatus_ADaysReadThatFailsFailsTheList", Needle: "daysErr"},
	"internal/cli.Reading.AgentsCap":              {Proof: "TestStatus_AnAgentsLimitThatCannotBeReadFailsTheList", Needle: "agentsCapErr"},
	"internal/cli.Hosting.Hosts":                  {Proof: "TestStatus_HostsThatCannotBeBuiltFailTheList", Needle: "hostsErr"},
	"internal/cli.Reading.Poll":                   {NotHeld: noEngine},
	"internal/cli.Reading.PollNotScheduled":       {NotHeld: noEngine},
	"internal/cli.Starting.OpenRun":               {Proof: "TestRun_AFailureToReadTheOpenRunStopsTheCommandBeforeAnyEngineOpens", Needle: "pinnedErr"},
	"internal/gate.LogLocator.LogPath":            {Proof: "TestCounts_AGreenHostGateNamesTheHostTheLogAndTheCounts", Needle: "pathErr"},
	"internal/cli.ItemStore.Item":                 {NotHeld: noEngine},
	"internal/cli.ItemStore.ItemList":             {NotHeld: noEngine},
	"internal/flow.batchHost.Git":                 {NotHeld: inAdapter},
	"internal/flow.batchHost.Tip":                 {NotHeld: inAdapter},
	"internal/flow.batchHost.Intent":              {NotHeld: inAdapter},
	"internal/flow.batchHost.Pull":                {Proof: "TestHandOff_AReadThatFailsEndsTheCallAndNamesTheItem", Needle: "pullErr"},
	"internal/flow.gate.Submit":                   {NotHeld: inAdapter},
	"internal/flow.gate.Run":                      {NotHeld: inAdapter},
	"internal/flow.gate.Key":                      {NotHeld: inAdapter},
	"internal/flow.gate.State":                    {Proof: "TestGate_AProgramGateReadsTheWorktreeBeforeAndAfterTheProgram", Needle: "err"},
	"internal/flow.items.Fields":                  {NotHeld: inAdapter},
	"internal/flow.waitSource.Wait":               {NotHeld: dryWaitHeld},
	"internal/flow.waitSource.Recv":               {NotHeld: dryWaitHeld},
	"internal/flow.merger.HandOver":               {Proof: "TestHandOff_AHandOverThatEndsWithAnErrorEndsTheCallAndNamesTheItem", Needle: "handErr"},
	"internal/flow.merger.Merge":                  {NotHeld: inAdapter},
	"internal/flow.merger.Await":                  {Proof: "TestReadiedMerge_ChecksThatCannotBeReadInTheWaitMergeNothingAndNameTheRead", Needle: "checksErr"},
	"internal/flow.merger.Poll":                   {NotHeld: inAdapter},
	"internal/flow.pollReader.Source":             {NotHeld: inAdapter},
	"internal/flow.preflighter.Preflight":         {NotHeld: inAdapter},
	"internal/flow.preflighter.ReadPull":          {Proof: "TestPRRead_AFailedReadEndsTheItemAndABuildWithNoReaderNamesTheFix", Needle: "err"},
	"internal/flow.preflighter.IssueAuthor":       {Proof: "TestStart_TheRefusalOfAForeignItemSaysWhichPartIsForeignAndWhatToChange", Needle: "READ_FAILS"},
	"internal/flow.preflighter.PullAuthor":        {Proof: "TestForeignCode_ARunOfAnOwnItemFetchesOnlyAPullRequestOfTheOwner", Needle: "a failed read"},
	"internal/flow.preflighter.IssueAssignees":    {Proof: "TestIssueAssignees_AFailedReadNamesTheIssueAndAnIssueBelowOneIsRefused", Needle: "err"},
	"internal/flow.preflighter.SameItem":          {Proof: "TestStart_ALaterReadEndsTheRunWhenTheTrackerCannotSayWhetherTheIdIsTheItemOfTheRun", Needle: "sameErr"},
	"internal/flow.pullReads.Pull":                {NotHeld: inAdapter},
	"internal/flow.pullReads.ClosingIssues":       {NotHeld: inAdapter},
	"internal/flow.forge.Comment":                 {NotHeld: inAdapter},
	"internal/flow.forge.Open":                    {NotHeld: inAdapter},
	"internal/flow.forge.Review":                  {Proof: "TestPRReview_FailureReturnRecordsTheCause", Needle: "reviewErr"},
	"internal/flow.pullReads.History":             {Proof: "TestPRHistory_AFailedReadStopsTheStep", Needle: "historyErr"},
	"internal/flow.pushes.FetchPull":              {Proof: "TestPRFetch_AFetchThatFailsEndsTheStepWithAnErrorAndRunsNoCommand", Needle: "fetchErr"},
	"internal/flow.pullEdits.Edit":                {Proof: "TestPREdit_AForgeThatRefusesTheAuthorStopsTheStepAndRecordsNoOldText", Needle: "editErr"},
	"internal/flow.pullEdits.Tag":                 {Proof: "TestIssueEdit_FailureReturnKeepsTheRedactedCauseAndFailureRaiseEndsTheRun", Needle: "tagErr"},
	"internal/forge.Tagger.Tags":                  {NotHeld: inAdapter},
	"internal/flow.reviewThreads.Feedback":        {Proof: "TestPRFeedback_AFailedReadStopsTheStep", Needle: "feedbackErr"},
	"internal/flow.reviewThreads.Checks":          {Proof: "TestPRChecks_AFailedReadEndsTheStep", Needle: "checksErr"},
	"internal/flow.conversation.Comments":         {Proof: "TestWaitForge_AFailedReadOfTheCommentsWhenTheWaitOpensFailsTheWait", Needle: "talkErr"},
	"internal/flow.conversation.Login":            {Proof: "TestWaitForge_AFailedReadOfTheLoginWhenTheWaitOpensFailsTheWait", Needle: "loginErr"},
	"internal/flow.reviewThreads.ResolveThread":   {Proof: "TestPRThreadResolve_AFailedResolveStopsTheStep", Needle: "resolveErr"},
	"internal/forge.PullReads.ReviewThreads":      {NotHeld: inAdapter},
	"internal/forge.ThreadResolver.ResolveThread": {Exempt: doesWork},
	"internal/flow.actionRuns.Runs":               {Proof: "TestCISweep_AForgeThatFailsEndsTheStep", Needle: "runsErr"},
	"internal/forge.Runs.WorkflowRuns":            {NotHeld: inAdapter},
	"internal/forge.Runs.ActiveWorkflows":         {NotHeld: inAdapter},
	"internal/forge.Runs.BranchTip":               {NotHeld: inAdapter},
	"internal/ciruns.Runs.WorkflowRuns":           {Proof: "TestSweep_AFailedReadOrWriteEndsTheSweepWithTheErrorAndWhatItDid", Needle: "listErr"},
	"internal/ciruns.Runs.ActiveWorkflows":        {Proof: "TestSweep_AFailedReadOrWriteEndsTheSweepWithTheErrorAndWhatItDid", Needle: "countErr"},
	"internal/ciruns.Runs.BranchTip":              {Proof: "TestSweep_ATipThatCannotBeReadWritesNothing", Needle: "tipErr"},
	"internal/flow.gateStatuses.GatePassed":       {Proof: "TestGateReuse_AFailedStatusReadRunsTheGate", Needle: "err"},
	"internal/forge.Syncer.CommitsAhead":          {NotHeld: inAdapter},
	"internal/forge.Statuses.Protection":          {NotHeld: inAdapter},
	"internal/forge.Statuses.ReadStatuses":        {NotHeld: inAdapter},
	"internal/forge.ItemReads.Item":               {NotHeld: inAdapter},
	"internal/forge.Standing.OwnPulls":            {NotHeld: inAdapter},
	"internal/forge.PullReads.Reviews":            {NotHeld: inAdapter},
	"internal/forge.ReviewTarget.Reviews":         {Proof: "TestPostReviewOnce_AFailedReadPostsNothing", Needle: "readErr"},
	"internal/forge.PullReads.PRBody":             {NotHeld: inAdapter},
	"internal/forge.PullReads.PRView":             {NotHeld: inAdapter},
	"internal/forge.PullFactsRead.PullRead":       {NotHeld: inAdapter},
	"internal/forge.OpenPullsRead.OpenPulls":      {NotHeld: inAdapter},
	"internal/forge.MergedPullsRead.MergedPulls":  {NotHeld: inAdapter},
	"internal/forge.HistoryReads.BranchPulls":     {NotHeld: historyHeld},
	"internal/forge.HistoryReads.SearchPulls":     {NotHeld: historyHeld},
	"internal/forge.PullReads.PRList":             {NotHeld: inAdapter},
	"internal/forge.PullReads.PRChecks":           {NotHeld: inAdapter},
	"internal/forge.PullReads.OpenChangeRequests": {NotHeld: inAdapter},
	"internal/forge.PullReads.UnresolvedThreads":  {NotHeld: inAdapter},
	"internal/forge.PullReads.StackID":            {NotHeld: inAdapter},
	"internal/forge.PullReads.ExistingReview":     {NotHeld: inAdapter},
	"internal/forge.OverlapReads.Overlap":         {NotHeld: inAdapter},
	"internal/forge.Activity.Comments":            {NotHeld: inAdapter},
	"internal/forge.Activity.ReviewComments":      {NotHeld: inAdapter},
	"internal/forge.Lookup.PullCounts":            {NotHeld: inAdapter},
	"internal/forge.Lookup.Committers":            {NotHeld: inAdapter},
	"internal/forge.Lookup.CanWriteCI":            {NotHeld: inAdapter},
	"internal/forge.Lookup.Search":                {NotHeld: inAdapter},
	"internal/forge.Lookup.DefaultBranch":         {NotHeld: inAdapter},
	"internal/forge.Lookup.BranchRef":             {NotHeld: inAdapter},
	"internal/forge.Lookup.Title":                 {NotHeld: inAdapter},
	"internal/forge.Lookup.CheckNotStarted":       {NotHeld: inAdapter},
	"internal/forge.Lookup.ClosingRefs":           {NotHeld: inAdapter},
	"internal/forge.Lookup.IssueState":            {NotHeld: inAdapter},
	"internal/gate.Remote.Submit":                 {NotHeld: inAdapter},
	"internal/gate.Remote.Wait":                   {NotHeld: inAdapter},
	"internal/gate.Remote.WorkRoot":               {NotHeld: inAdapter},
	"internal/gate.LogReader.Log":                 {NotHeld: inAdapter},
	"internal/host.Host.Status":                   {NotHeld: inAdapter},
	"internal/host.lister.Remaining":              {Proof: "TestTeardown_AnUnreadableListingIsNotConfirmedDeleted", Needle: "listErr"},
	"internal/host.cleanupRunner.Cleanup":         {Proof: "TestCleanup_AStartThatFailsKeepsTheRefusalWithTheReason", Needle: "cleanErr"},
	"internal/host.Reader.ReadHost":               {Proof: "TestReadHosts_AFailedCallIsUnreadableWithTheReasonOfTheCall", Needle: "readErr"},
	"internal/host.Host.Submit":                   {NotHeld: inAdapter},
	"internal/host.Host.Wait":                     {NotHeld: inAdapter},
	"internal/host.Host.WorkRoot":                 {NotHeld: inAdapter},
	"internal/host.Host.LostProof":                {NotHeld: inAdapter},
	"internal/host.Host.Log":                      {NotHeld: inAdapter},
	"internal/host/jobwait.Scheduler.Observe":     {NotHeld: inAdapter},
	"internal/store.Tracker.Item":                 {NotHeld: inAdapter},
	"internal/store.Tracker.ItemList":             {NotHeld: inAdapter},
	"internal/store.Reader.Comments":              {NotHeld: inAdapter},
	"internal/store.ParentReader.Parent":          {NotHeld: inAdapter},
	"internal/store.AuthorReader.Author":          {NotHeld: inAdapter},
	"internal/store/trello.Doer.Do":               {NotHeld: inAdapter},
	"internal/store.ClaimRows.HeldRows":           {NotHeld: inAdapter},
	"internal/store.ClaimRows.Reclaim":            {NotHeld: inAdapter},
	"cmd/beehest.treeFinder.Path":                 {NotHeld: inAdapter},
	"internal/host/program.Trees.Ensure":          {Exempt: doesWork},
	"internal/host/program.Trees.Path":            {Proof: "TestRun_RefuseAnEmptyProgramAndAFailedTreeLookup", Needle: "treeFails"},
	"internal/host/program.HostJobRunner.Submit":  {Exempt: doesWork},
	"internal/host/program.HostJobRunner.Await":   {Exempt: doesWork},
	"cmd/beehest.loginReader.Login":               {NotHeld: noEngine},

	"internal/proc/gitexec/worktree.ItemFolders.Path": {Proof: "TestBatchReads_FolderReturnsTheWorktreeOfTheItemAndRefusesAnItemWithNone", Needle: "err"},
}

// read is one method of one interface that returns a value with an error.
type read struct {
	dir   string
	iface string
	name  string
}

func (r read) key() string { return r.dir + "." + r.iface + "." + r.name }

// discover walks the roots and returns every method that returns a value with an error, of every interface declared in a Go file that is no test.
func discover(t *testing.T) []read {
	t.Helper()

	var found []read

	for _, root := range roots {
		err := filepath.WalkDir(filepath.Join("..", "..", root), func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}

			if entry.IsDir() && entry.Name() == "testdata" {
				return filepath.SkipDir
			}

			if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}

			reads, err := readsOfFile(path)
			found = append(found, reads...)

			return err
		})
		require.NoError(t, err)
	}

	return found
}

// readsOfFile parses one Go file and returns its reads, with the directory of the file relative to the root of the repository.
func readsOfFile(path string) ([]read, error) {
	parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		return nil, err
	}

	rel, err := filepath.Rel(filepath.Join("..", ".."), filepath.Dir(path))
	if err != nil {
		return nil, err
	}

	return readsOf(parsed, filepath.ToSlash(rel)), nil
}

// readsOf returns the methods with a value and an error of every interface type declared in a parsed file.
func readsOf(parsed *ast.File, dir string) []read {
	var found []read

	for _, decl := range parsed.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}

		for _, spec := range gen.Specs {
			if typed, ok := spec.(*ast.TypeSpec); ok {
				found = append(found, interfaceReads(typed, dir)...)
			}
		}
	}

	return found
}

// interfaceReads returns the methods of a type declaration that return a value with an error. A type that is no interface has none.
func interfaceReads(typed *ast.TypeSpec, dir string) []read {
	iface, ok := typed.Type.(*ast.InterfaceType)
	if !ok {
		return nil
	}

	var found []read

	for _, field := range iface.Methods.List {
		fn, ok := field.Type.(*ast.FuncType)
		if !ok || !returnsValueAndError(fn) {
			continue
		}

		for _, name := range field.Names {
			found = append(found, read{dir: dir, iface: typed.Name.Name, name: name.Name})
		}
	}

	return found
}

// returnsValueAndError is true when a method returns at least one value and then an error.
func returnsValueAndError(fn *ast.FuncType) bool {
	if fn.Results == nil {
		return false
	}

	count := 0
	for _, result := range fn.Results.List {
		count += max(1, len(result.Names))
	}

	last, ok := fn.Results.List[len(fn.Results.List)-1].Type.(*ast.Ident)

	return count >= 2 && ok && last.Name == "error"
}

// bodies returns every test function of the Go test files of a directory, by name.
func bodies(t *testing.T, dir string) map[string]*ast.BlockStmt {
	t.Helper()

	files, err := filepath.Glob(filepath.Join("..", "..", dir, "*_test.go"))
	require.NoError(t, err)

	found := map[string]*ast.BlockStmt{}

	for _, file := range files {
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		require.NoError(t, err)

		for _, decl := range parsed.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil {
				found[fn.Name.Name] = fn.Body
			}
		}
	}

	return found
}

// injects is true when a test body names the failure of a read as code: a string literal that holds needle, a key of a composite literal,
// the type of a composite literal, or the field that an assignment sets. Comments are not in the tree, and the name of a call does not count.
func injects(body *ast.BlockStmt, needle string) bool {
	hit := false

	ast.Inspect(body, func(node ast.Node) bool {
		hit = hit || namesFailure(node, needle)

		return !hit
	})

	return hit
}

// namesFailure is true when one node is a string literal that holds needle, a key or a type of a composite literal, or an assigned field named needle.
func namesFailure(node ast.Node, needle string) bool {
	switch n := node.(type) {
	case *ast.BasicLit:
		return n.Kind == token.STRING && strings.Contains(n.Value, needle)
	case *ast.KeyValueExpr:
		return isIdent(n.Key, needle)
	case *ast.CompositeLit:
		return isIdent(n.Type, needle)
	case *ast.AssignStmt:
		return slices.ContainsFunc(n.Lhs, func(left ast.Expr) bool {
			selector, ok := left.(*ast.SelectorExpr)

			return ok && selector.Sel.Name == needle
		})
	}

	return false
}

// isIdent is true when an expression is the plain name.
func isIdent(expr ast.Expr, name string) bool {
	ident, ok := expr.(*ast.Ident)

	return ok && ident.Name == name
}

// TestEveryReadOfEveryInterfaceIsClassified walks internal and cmd, finds every interface method that returns a value with an error, and fails for one that is in no rule.
// A rule is a proof (a test that injects the failure of the read and asserts the refusal), or a reason: the read is no guard (Exempt), or the case is not proven here (NotHeld).
// A new package or a new interface fails the test with "a read with no failed-read case". A rule for a method that is gone fails too.
func TestEveryReadOfEveryInterfaceIsClassified(t *testing.T) {
	t.Parallel()

	found := discover(t)
	require.NotEmpty(t, found, "the walk found no interface")

	used := map[string]bool{}

	for _, r := range found {
		key := r.key()
		rule, ok := rules[key]
		used[key] = true

		if !assert.True(t, ok, "%s: a read with no failed-read case. Add a test that fails it and name the test in rules, or state why it is exempt or not held", key) {
			continue
		}

		checkRule(t, r, rule)
	}

	var stale []string

	for key := range rules {
		if !used[key] {
			stale = append(stale, key)
		}
	}

	sort.Strings(stale)
	assert.Empty(t, stale, "rules for methods or interfaces that the tree does not have")
}

// checkRule checks that a rule holds one of its three forms, and that a proof is a test that injects the failure.
func checkRule(t *testing.T, r read, rule rule) {
	t.Helper()

	switch {
	case rule.Proof != "":
		if !assert.NotEmpty(t, rule.Needle, "%s: the proof %s names no failure to inject", r.key(), rule.Proof) {
			return
		}

		body, exists := bodies(t, r.dir)[rule.Proof]
		if !assert.True(t, exists, "%s: the test %s does not exist in %s", r.key(), rule.Proof, r.dir) {
			return
		}

		assert.True(t, injects(body, rule.Needle), "%s: the test %s does not inject a failure named %q", r.key(), rule.Proof, rule.Needle)
	case rule.Exempt != "" || rule.NotHeld != "":
	default:
		assert.Fail(t, "a rule with no proof and no reason", r.key())
	}
}
