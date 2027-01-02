package flow

import (
	"fmt"
	"slices"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/step"
	"github.com/tobocop2/beehest/internal/workflow"
)

// moduleName is the name of the module that holds the builtins that live in this package.
const moduleName = "flow"

// scriptCall is the Go function of a builtin of this package. It runs on the script of the run that made the call.
type scriptCall = func(s *script, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error)

// builtinDef is one builtin of this package, with how the engine guards the call.
type builtinDef struct {
	name string
	call scriptCall
	// repository is true for a builtin that reads git or a forge. exempt is the keyword that exempts a call that names its own program.
	repository bool
	exempt     string
}

// StepModule is the module of the builtins that live in this package. The composition root passes it to the engine in Options.Modules.
func StepModule() step.Module {
	defs := stepDefs()
	docs, keywordDocs := builtinDocs(), workflow.KeywordDocs()
	module := step.Module{Name: moduleName, Kinds: []string{loginStepName}}

	for _, def := range defs {
		params, _ := workflow.Signature(def.name)
		params = workflow.Described(keywordDocs, def.name, params)
		results, _ := workflow.ResultFields(def.name)
		module.Builtins = append(module.Builtins, step.Builtin{
			Name: def.name, Doc: docs[def.name], Params: params, Results: results, NeedsRepository: def.repository, ExemptKeyword: def.exempt, Call: scripted(def.call),
		})

		if recordsCountedStep(def.name) {
			module.Kinds = append(module.Kinds, def.name)
		}
	}

	module.Builtins, module.StaleLines = described(module.Builtins)

	return module
}

// unpack reads the arguments of a call of a builtin of this package with the keywords that the flow module declares for it.
func unpack(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple, into map[string]any) error {
	params, _ := workflow.Signature(b.Name())

	return workflow.Unpack(params, b.Name(), args, kwargs, into)
}

// recordsCountedStep is false for the builtins that record no counted step. merge names its steps merge:<name>.<step> and hand_off batch:<name>.<step>#<item>, and sandbox, struct,
// paths_outside, closing_references, keep_issues and forbidden_patterns record no step: the last four match text, so a replay computes the same answer from the same input.
// patched records the marker DBOS.patch-<name>, a step of DBOS and no counted step of a module.
func recordsCountedStep(builtin string) bool {
	return !slices.Contains([]string{mergeKey, handOffKeyword, recordedSandbox, "struct", "paths_outside", "closing_references", keepIssuesKey, forbiddenPatternsKey, "patched"}, builtin)
}

// stepDefs lists the builtins of this package.
func stepDefs() []builtinDef {
	return slices.Concat(repositoryDefs(), itemDefs(), eventDefs(), runDefs(), textDefs(), leaseDefs(), inboxDefs(), swarmDefs(), roundDefs(), listDefs(), passDefs())
}

// repositoryDefs lists the builtins that read git or a forge. The engine refuses a call of one of them in a project with no repository.
func repositoryDefs() []builtinDef {
	return slices.Concat([]builtinDef{
		{name: "gate", call: (*script).gate, repository: true, exempt: "run"},
		{name: "merge", call: (*script).mergeCall, repository: true},
		{name: handOffKeyword, call: (*script).handOffCall, repository: true},
	}, pullDefs(), []builtinDef{
		{name: issueAssigneesKind, call: (*script).issueAssignees, repository: true},
		{name: issueStateKind, call: (*script).issueState, repository: true},
		{name: baseFetchKind, call: (*script).baseFetch, repository: true},
		{name: baseTipKind, call: (*script).baseTip, repository: true},
		{name: landingProofKind, call: (*script).landingProof, repository: true},
		{name: prClosingKind, call: (*script).prClosing, repository: true},
		{name: "preflight", call: (*script).preflight, repository: true},
		{name: ciSweepKind, call: (*script).ciSweep, repository: true},
		{name: "push", call: (*script).push, repository: true},
		{name: pushTagKind, call: (*script).pushTag, repository: true},
	})
}

// pullDefs lists the builtins of repositoryDefs that read or write a pull request.
func pullDefs() []builtinDef {
	return []builtinDef{
		{name: kindPRComment, call: (*script).prComment, repository: true},
		{name: kindPRReview, call: (*script).prReview, repository: true},
		{name: prChecksKind, call: (*script).prChecks, repository: true},
		{name: prEditKind, call: (*script).prEdit, repository: true},
		{name: issueEditKind, call: (*script).issueEdit, repository: true},
		{name: prFeedbackKind, call: (*script).prFeedback, repository: true},
		{name: prThreadResolveKind, call: (*script).prThreadResolve, repository: true},
		{name: prHistoryKind, call: (*script).prHistory, repository: true},
		{name: kindPROpen, call: (*script).prOpen, repository: true},
		{name: prReadKind, call: (*script).prRead, repository: true},
		{name: prStateKind, call: (*script).prState, repository: true},
		{name: remoteBranchKind, call: (*script).remoteBranch, repository: true},
		{name: prFetchKind, call: (*script).prFetch, repository: true},
	}
}

// itemDefs lists the builtins that read or write the tracker.
func itemDefs() []builtinDef {
	return []builtinDef{
		{name: kindItemComment, call: (*script).itemComment},
		{name: kindItemCreate, call: (*script).itemCreate},
		{name: kindItemRead, call: (*script).itemRead},
		{name: kindItemStatus, call: (*script).itemStatus},
		{name: itemStopKind, call: (*script).itemStop},
	}
}

// eventDefs lists the builtins that publish a value of this run and read the values and the agent streams of the child runs.
func eventDefs() []builtinDef {
	return []builtinDef{
		{name: progressKind, call: (*script).progress},
		{name: publishKind, call: (*script).publish},
		{name: streamKind, call: (*script).stream},
	}
}

// runDefs lists the builtins that need no repository and no tracker.
func runDefs() []builtinDef {
	return []builtinDef{
		{name: "agent", call: (*script).agent},
		{name: kindCommand, call: (*script).command},
		{name: kindEarlierCalls, call: (*script).earlierCalls},
		{name: earlierReadsKind, call: (*script).earlierReads},
		{name: "env", call: (*script).env},
		{name: kindFacts, call: (*script).facts},
		{name: kindHostTeardown, call: (*script).hostTeardown},
		{name: kindHostUp, call: (*script).hostUp},
		{name: kindNow, call: (*script).now},
		{name: "patched", call: (*script).patched},
		{name: "sandbox", call: (*script).sandbox},
		{name: "sleep", call: (*script).sleep},
		{name: "struct", call: structCall},
		{name: waitStepKind, call: (*script).wait},
		{name: builtinWrite, call: (*script).writeOutside},
	}
}

// textDefs lists the builtins that match text. They record no step.
func textDefs() []builtinDef {
	return []builtinDef{
		{name: "closing_references", call: closingReferences},
		{name: forbiddenPatternsKey, call: forbiddenPatterns},
		{name: keepIssuesKey, call: keepIssues},
		{name: "paths_outside", call: pathsOutside},
	}
}

// leaseDefs lists the builtins that take and free a named lease of the project.
func leaseDefs() []builtinDef {
	return []builtinDef{
		{name: leaseReleaseKind, call: (*script).leaseRelease},
		{name: leaseTakeKind, call: (*script).leaseTake},
	}
}

// swarmDefs lists the builtins that start child runs, wait for them and cancel them.
func swarmDefs() []builtinDef {
	return []builtinDef{
		{name: cancelKind, call: (*script).cancel},
		{name: firstOfKind, call: (*script).firstOf},
		{name: gatherKind, call: (*script).gather},
		{name: kindSpawn, call: (*script).spawn},
	}
}

// structCall is the builtin struct of the Starlark library. It takes any keyword and records no step.
func structCall(_ *script, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	return starlarkstruct.Make(nil, b, args, kwargs)
}

// scripted turns the function of a builtin of this package into the call of the step contract. Only the engine of this package makes a call,
// and it always gives the script of the run, so another kind of call is a fault of the build.
func scripted(call scriptCall) func(step.Call, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
	return func(c step.Call, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		s, ok := c.(*script)
		if !ok {
			return nil, fmt.Errorf("%s runs only in a run of the engine that holds its module", b.Name())
		}

		return call(s, b, args, kwargs)
	}
}

// Project is the project of the run as the config holds it.
func (s *script) Project() model.Project {
	return s.e.facts(s.in.Project)
}

// Item is the id of the item of the run.
func (s *script) Item() string { return s.in.Item }
