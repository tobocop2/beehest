package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"github.com/tobocop2/beehest/internal/landing"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/workflow"
)

// gateRecord is what a run keeps of a gate it recorded: the verdict, the head and the tree that the gate ran on, and its steps.
type gateRecord struct {
	Passed bool       `json:"passed"`
	Head   string     `json:"head"`
	Tree   string     `json:"tree"`
	Steps  []GateStep `json:"steps"`
	// Key is the digest of the gate key that the gate ran with. It is empty for a gate that has no key.
	Key string `json:"gate_key,omitempty"`
}

// decodeGate reads the record of a gate from the outputs of its step.
func decodeGate(outputs map[string]any) (record gateRecord, err error) {
	data, err := json.Marshal(outputs)
	if err != nil {
		return record, err
	}

	return record, json.Unmarshal(data, &record)
}

// keepGate remembers the gate that a call recorded, by its step name, so a merge can check a gate value against it. A replay of the call keeps it again.
// A record that does not decode is not kept, so a merge that names its step finds no gate and refuses: the trust fails closed.
func (s *script) keepGate(outputs map[string]any) {
	step, isText := outputs[stepField].(string)
	if !isText || step == "" {
		return
	}

	record, err := decodeGate(outputs)
	if err != nil {
		return
	}

	if s.gates == nil {
		s.gates = map[string]gateRecord{}
	}

	s.gates[step] = record
}

// recordedGate returns the record of the gate that a `gate` value names. Only a gate that this run recorded counts, so a value that a workflow made up has no record.
// The caller reads the verdict, the head and the tree from the record of the run and never from the value, so a value that carries other fields changes nothing.
func (s *script) recordedGate(gate starlark.Value) (record gateRecord, step string, err error) {
	step, err = gateStepOf(gate)
	if err != nil {
		return gateRecord{}, step, err
	}

	record, recorded := s.gates[step]
	if !recorded {
		return gateRecord{}, step, fmt.Errorf("`gate` names the step %s, and no gate call of this run recorded it. Pass the value that gate() returned in this run", step)
	}

	return record, step, nil
}

// trustedGate returns the record of the gate that the `gate` value of a merge call names. The gate must have passed with every step a pass, or failed a step,
// on a tree that it read. A gate that neither passed nor failed a step gave no verdict about the code, and the merge posts nothing for it.
func (s *script) trustedGate(gate starlark.Value) (gateRecord, error) {
	record, step, err := s.recordedGate(gate)
	if err != nil {
		return gateRecord{}, err
	}

	if !record.green() && !record.failed() {
		return gateRecord{}, fmt.Errorf("the gate of the step %s did not pass, so the merge posts no status and merges nothing", step)
	}

	if record.Tree == "" {
		return gateRecord{}, fmt.Errorf("the gate of the step %s recorded no tree, so no union can be compared with it. Gate the union in the worktree of the item", step)
	}

	return record, nil
}

// gateStepOf reads the step name that a gate value carries in its field step.
func gateStepOf(gate starlark.Value) (string, error) {
	result, isStruct := gate.(*starlarkstruct.Struct)
	if !isStruct {
		return "", fmt.Errorf("`gate` must be the result of a gate call, not %s. Pass the value that gate() returned", gate.Type())
	}

	field, err := result.Attr(stepField)
	step, isText := starlark.AsString(field)

	if err != nil || !isText || step == "" {
		return "", errors.New("`gate` is not the result of a gate call. Pass the value that gate() returned")
	}

	return step, nil
}

// green is true when the gate passed with every step a pass.
func (r *gateRecord) green() bool {
	return r.Passed && everyStepIsAPass(r.Steps)
}

// failed is true when a step of the gate failed, so the gate judged the code red.
func (r *gateRecord) failed() bool {
	return slices.ContainsFunc(r.Steps, func(step GateStep) bool { return step.Status == failStatus })
}

// failure is the beehest/gate status of a member of a union whose gate failed a step, on the head of the member.
func (r *gateRecord) failure(m workflow.PullRequest) model.CommitStatus {
	return model.CommitStatus{SHA: m.Head, Context: model.ContextGate, State: model.StatusFailure, Description: "The gate failed on the union commit " + r.Head + "."}
}

// statuses lists the statuses of a member of a union whose gate passed: beehest/gate on its head. The merge adds beehest/review when it reads an approval.
// A status stands for the head it names, so a later push to the member leaves its new head with none. A call with no gate has no record and posts none.
func (r *gateRecord) statuses(m workflow.PullRequest) []model.CommitStatus {
	if r == nil {
		return nil
	}

	return []model.CommitStatus{{SHA: m.Head, Context: model.ContextGate, State: model.StatusSuccess, Description: "The gate passed on the union commit " + r.Head + "."}}
}

// unionPlan is the record of the plan step of a union: the base tip that the fold started on, the tree after each member in order, and why the fold stopped, if it did.
type unionPlan struct {
	Start   landing.Tip `json:"start"`
	Trees   []string    `json:"trees"`
	Refused string      `json:"refused,omitempty"`
}

// expect is the tree that the base tip must have before member k merges: the tree of the start tip, then the tree after the member before it.
// A call with no gate has no plan and expects no tree.
func (p *unionPlan) expect(k int) string {
	switch {
	case p == nil:
		return ""
	case k == 0:
		return p.Start.Tree
	}

	return p.Trees[k-1]
}

// proof is the tree that the base must have after member k merged. A call with no gate has no plan and proves no tree.
func (p *unionPlan) proof(k int) string {
	if p == nil {
		return ""
	}

	return p.Trees[k]
}

// refusal says why the union of the plan is not the union that the gate ran on, or gives an empty text.
func (p *unionPlan) refusal(gateTree string) string {
	if p.Refused != "" {
		return p.Refused
	}

	made := p.Trees[len(p.Trees)-1]
	if made == gateTree {
		return ""
	}

	return fmt.Sprintf("the members on the base tip %s make the tree %s, and the gate ran on %s. Gate the union of these members on this tip", p.Start.Commit, made, gateTree)
}

// unionOutcome collects how the members of a union ended. rest holds the members after a refused one, which the call did not ask the forge to merge.
// moved is true when the members on the base tip do not make the tree that the gate ran on, and reason then says why.
type unionOutcome struct {
	merged             []string
	rejected, deferred []landing.Outcome
	rest               []string
	moved              bool
	reason             string
}

// add keeps the end of a member and reports whether the next member may merge. A refusal stops the loop and returns the members after it in rest.
// An unsettled answer defers the member and every member after it.
func (o *unionOutcome) add(m workflow.PullRequest, got memberOutcome, after []workflow.PullRequest) bool {
	switch got.Status {
	case memberMerged:
		o.merged = append(o.merged, m.Item)

		return true
	case memberRefused:
		o.rejected = append(o.rejected, landing.Outcome{Item: m.Item, Reason: got.Reason})

		for _, next := range after {
			o.rest = append(o.rest, next.Item)
		}
	case memberUnsettled, memberReadied:
		for _, left := range append([]workflow.PullRequest{m}, after...) {
			o.deferred = append(o.deferred, landing.Outcome{Item: left.Item, Reason: got.Reason})
		}
	}

	return false
}

// mergeUnion merges the members of a merge call in order. With a gate, the engine first folds the member heads onto the base tip and merges nothing
// unless that fold makes the tree that the gate ran on. Each member then merges only on the tip that the members before it made, and proves the tree after it.
// A gate that this run did not record, or one that did not pass, ends the call before any step.
func (s *script) mergeUnion(call batchCall) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	base := &batchBase{s: s, call: call}

	out, err := s.landUnion(call, base)
	if err != nil {
		return nil, fmt.Errorf("merge %q: %w", call.name, err)
	}

	tip, err := runStep(s.e, s.ctx, kindMerge+":"+call.name+".tip", base.tip, dbos.WithStepMaxRetries(stepRetries))
	if err != nil {
		return nil, fmt.Errorf("merge %q: %w", call.name, err)
	}

	return unionResult(out, tip), nil
}

// landUnion checks the gate and the fold of a union, then merges its members in order. A call with no gate merges them with no status and no tree proof.
// A gate that failed a step on the union posts the failure on each member and merges none.
func (s *script) landUnion(call batchCall, base *batchBase) (unionOutcome, error) {
	if !given(call.gate) {
		return s.mergeInOrder(call, base, nil, nil)
	}

	record, plan, err := s.gatedPlan(call, base)
	if err != nil {
		return unionOutcome{}, err
	}

	if reason := plan.refusal(record.Tree); reason != "" {
		return unionOutcome{moved: true, reason: reason}, nil
	}

	if !record.green() {
		return s.postRed(base, &record)
	}

	return s.mergeInOrder(call, base, &plan, &record)
}

// gatedPlan is the record of the gate of a union call and the fold of its members onto the base tip.
func (s *script) gatedPlan(call batchCall, base *batchBase) (gateRecord, unionPlan, error) {
	record, err := s.trustedGate(call.gate)
	if err != nil {
		return gateRecord{}, unionPlan{}, err
	}

	plan, err := s.planUnion(call, base)

	return record, plan, err
}

// postRed rejects every member of a union whose gate failed a step, and merges nothing. A call of one member posts beehest/gate as a failure on its head,
// in its own recorded step, and a post that was skipped says why in the reason. A red union of several members blames none of them, so it posts nothing.
func (s *script) postRed(base *batchBase, record *gateRecord) (unionOutcome, error) {
	if len(base.call.members) != 1 {
		return blameNone(base.call.members, record), nil
	}

	return s.postFailure(base, record, base.call.members[0])
}

// blameNone rejects each member of a red union of several, with no status posted, because the gate cannot say which member failed.
func blameNone(members []workflow.PullRequest, record *gateRecord) unionOutcome {
	var out unionOutcome

	for _, m := range members {
		out.rejected = append(out.rejected, landing.Outcome{Item: m.Item, Reason: "the gate failed on the union commit " + record.Head + ", which holds several members, so no member is blamed and no status is posted."})
	}

	return out
}

// postFailure posts beehest/gate as a failure on the head of the one member of a red union, in its own recorded step, and rejects the member.
func (s *script) postFailure(base *batchBase, record *gateRecord, m workflow.PullRequest) (unionOutcome, error) {
	var out unionOutcome

	skipped, err := runStep(s.e, s.ctx, base.stepName("red", m.Item), func(ctx context.Context) (string, error) {
		return s.e.deps.Batch.Post(ctx, s.in.Project, m.Item, base.call.settings.Repo, []model.CommitStatus{record.failure(m)})
	}, dbos.WithStepMaxRetries(stepRetries))
	if err != nil {
		return out, fmt.Errorf("merge %s: %w", m.Item, err)
	}

	out.rejected = append(out.rejected, landing.Outcome{Item: m.Item, Reason: strings.TrimSuffix("the gate failed on the union commit "+record.Head+". "+skipped, " ")})

	return out, nil
}

// planUnion folds the member heads onto the base tip in the recorded step merge:<call>.plan, so a replay compares the same fold.
func (s *script) planUnion(call batchCall, base *batchBase) (unionPlan, error) {
	return runStep(s.e, s.ctx, kindMerge+":"+call.name+".plan", func(ctx context.Context) (unionPlan, error) {
		return s.foldUnion(ctx, base)
	}, dbos.WithStepMaxRetries(stepRetries))
}

// mergeInOrder merges each member on the tip that the plan expects, until one does not merge.
func (s *script) mergeInOrder(call batchCall, base *batchBase, plan *unionPlan, record *gateRecord) (unionOutcome, error) {
	var out unionOutcome

	for k, m := range call.members {
		got, err := base.mergeMember(s.ctx, m, plan.expect(k), plan.proof(k), record.statuses(m))
		if err != nil {
			return out, fmt.Errorf("merge %s: %w", m.Item, err)
		}

		if !out.add(m, got, call.members[k+1:]) {
			break
		}
	}

	return out, nil
}

// foldUnion reads the base tip and folds the member heads onto it in order with git, in the worktree of the item. It compares trees only, so the commits
// that a workflow made for the checkout of its gate do not matter.
func (s *script) foldUnion(ctx context.Context, base *batchBase) (unionPlan, error) {
	git, err := s.itemGit(ctx)
	if err != nil {
		return unionPlan{}, err
	}

	if err := landing.CheckGit(ctx, git); err != nil {
		return unionPlan{}, err
	}

	tip, err := base.tip(ctx)
	if err != nil {
		return unionPlan{}, err
	}

	return foldMembers(ctx, git, tip, base.call.members)
}

// foldMembers folds the heads of the members onto the tip in order. A head that the repository does not hold, or that conflicts, stops the fold with the reason.
func foldMembers(ctx context.Context, git landing.GitCLI, tip landing.Tip, members []workflow.PullRequest) (unionPlan, error) {
	plan, prev := unionPlan{Start: tip, Trees: []string{}}, tip.Commit

	for _, m := range members {
		next, err := foldOne(ctx, git, prev, m)
		if err != nil || next.refused != "" {
			plan.Refused = next.refused

			return plan, err
		}

		prev, plan.Trees = next.commit, append(plan.Trees, next.tree)
	}

	return plan, nil
}

// folded is one member on top of the members before it: the commit and tree of the fold, or the reason that it does not fold.
type folded struct {
	commit, tree, refused string
}

// foldOne merges the head of the member into prev without a working copy and makes the commit of that merge.
func foldOne(ctx context.Context, git landing.GitCLI, prev string, m workflow.PullRequest) (folded, error) {
	found, err := git.HasCommit(ctx, m.Head)
	if err != nil || !found {
		return folded{refused: fmt.Sprintf("head %s of item %s is not in the repository; fetch it, then gate the union again", m.Head, m.Item)}, err
	}

	made, err := git.MergeTree(ctx, prev, m.Head)
	if err != nil || made.Conflict {
		return folded{refused: fmt.Sprintf("item %s conflicts with the base tip and the members before it, so no gate ran on this union. Gate a union of members that merge cleanly", m.Item)}, err
	}

	commit, err := git.NewCommit(ctx, made.Tree, prev, m.Head)

	return folded{commit: commit, tree: made.Tree}, err
}

// unionResult is the struct of a merge of a union: the merged items, the rejected and deferred members with their reason, the members after a refusal,
// whether the fold was not the gated union and why, and the base tip after the call.
func unionResult(out unionOutcome, tip landing.Tip) starlark.Value { //nolint:ireturn // the builtin contract of starlark-go
	return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
		mergedField: textList(out.merged), rejectedField: outcomes(out.rejected), deferredField: outcomes(out.deferred), restField: textList(out.rest),
		movedField: starlark.Bool(out.moved), reasonKey: starlark.String(out.reason),
		tipField: starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{commitField: starlark.String(tip.Commit), treeName: starlark.String(tip.Tree)}),
	})
}

// The result fields of a merge and a hand-off: the members that landed, were refused or were deferred, the members after a refusal, the base tip after
// the call, the note of the audit and the members that moved.
const (
	mergedField   = "merged"
	rejectedField = "rejected"
	deferredField = "deferred"
	restField     = "rest"
	tipField      = "tip"
	noteField     = "note"
	movedField    = "moved"
)

// handOffKeyword is the name of the builtin that hands the landing to the owner.
const handOffKeyword = "hand_off"

// handOffCall marks the pull requests of `prs` ready through the guards of the merge and watches them until the owner merges them. It lands nothing.
func (s *script) handOffCall(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	call, err := s.handOffArgs(b, args, kwargs)
	if err != nil {
		return nil, err
	}

	if err := s.trustKept(call); err != nil {
		return nil, err
	}

	return s.handOff(call)
}

// handOffArgs reads the arguments of hand_off.
func (s *script) handOffArgs(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (batchCall, error) {
	call := batchCall{handOff: true}

	var prs, own, forbid starlark.Value

	err := unpack(b, args, kwargs, map[string]any{
		"prs": &prs, baseKeyword: &call.settings.Base, repoKeyword: &call.settings.Repo, holdKeyword: &call.settings.Hold, ownKeyword: &own,
		"forbid_text": &forbid, nameKeyword: &call.name,
	})
	if err != nil {
		return batchCall{}, err
	}

	if err := s.batchScope(call.name); err != nil {
		return batchCall{}, err
	}

	err = call.fillHandOff(prs, forbid, own)

	return call, err
}
