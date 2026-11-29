package workflow

// FixtureBuiltins lists the builtins of the flow module and the Starlark modules json and struct. The tests in package workflow cannot import the flow module,
// so they check against these names, with the signatures and result fields that this package holds for them.
// TestFixture_AgreesWithTheFlowModule fails when the list differs from the flow module.
func FixtureBuiltins() []string {
	return []string{agentName, baseTipName, boardCardName, cancelName, closingReferencesName, commandName, earlierCallsName, earlierReadsName, envName, factsName, firstOfName, gateName, gatherName, handOffName, hostTeardownName, hostUpName, roundIntegrationName, issueAssigneesName, issueStateName, itemCommentName, itemCreateName, itemListName, itemReadName, itemStatusName, itemStopName, "json", keepIssuesName, landingProofName, mergeName, "now", patchedName, pathsOutsideName, prClosingName, prCommentName, prHistoryName, prListName, prOpenName, prReadName, prStateName, prTakeName, preflightName, progressName, publishName, pushName, recvName, roundCutName, roundLandName, roundSyncName, runReadName, sandboxName, sendName, sleepName, spawnName, streamName, "struct", waitName, writeName}
}

// FixtureRepository maps each builtin of FixtureBuiltins that needs a repository to its exempt keyword, "" for none.
// TestFixture_AgreesWithTheFlowModule keeps it equal to the flow module.
func FixtureRepository() map[string]string {
	return map[string]string{gateName: "run", handOffName: "", issueAssigneesName: "", mergeName: "", preflightName: "", prReadName: ""}
}

// FixtureTable is the table of FixtureBuiltins.
func FixtureTable() Table {
	names := FixtureBuiltins()
	repository := FixtureRepository()
	decls := make([]Decl, len(names))

	for i, name := range names {
		params, _ := Signature(name)
		results, _ := ResultFields(name)
		exempt, needs := repository[name]
		decls[i] = Decl{Name: name, Params: params, Results: results, NeedsRepository: needs, ExemptKeyword: exempt}
	}

	return NewTable(decls)
}

// FixtureChecker is the checker over FixtureTable.
func FixtureChecker() Checker { return NewChecker(FixtureTable()) }
