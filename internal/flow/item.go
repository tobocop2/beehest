package flow

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/workflow"
)

// ItemInput starts the workflow of one item.
type ItemInput struct {
	Item    string `json:"item"`
	Project string `json:"project"`
	File    string `json:"file,omitempty"`
	// Files are the workflow file and every file it loads, with their hashes. A run executes only these bytes.
	Files []workflow.PinnedFile `json:"files,omitempty"`
	// Login is the agent login that a spawn or the queue picked before the run started. DBOS stores the input, so a resume keeps it.
	// A run that `beehest run` started has none: it picks at its first agent step.
	Login string `json:"login,omitempty"`
	// Entry is the function of the workflow file that runs the item. It is empty for an item that a user started, which runs main.
	// A run that spawn started has it set to the entry of the spawn call.
	Entry string `json:"entry,omitempty"`
	// Depth is the level of the run below the run a user started, which is at depth 0. Spawn gives its children Depth + 1.
	Depth int `json:"depth,omitempty"`
	// Parent is the id of the run that spawned this run, which send(to = "parent") sends to. It is empty for a run that a user started.
	Parent string `json:"parent,omitempty"`
	// Base is the base branch that the spawn call gave the run, or the base of the round item that spawned it. The worktree of the item is cut there. A run that a user started takes the base of the last run of the same item. It is empty when the item has no earlier run, and the item is cut at the base branch of the project.
	Base string `json:"base,omitempty"`
	// Sandbox is the sandbox mode the run started with, on or off. The start of a run refuses an empty mode, so only a run recorded before the field existed has none, and it runs with the mode off.
	Sandbox model.SandboxMode `json:"sandbox,omitempty"`
	// GitFolder is the git folder outside the folder of the item that git writes, for a project with no repository whose folder is a linked worktree, a submodule, a subfolder of a repository or a repository with a separate git folder. The start of a run reads it before the first step. It is empty for any other folder, and nil for a project with a repository and for a run recorded before the field existed.
	GitFolder *string `json:"git_folder,omitempty"`
	// StartLimited says that the run waits for the start limit of its project before its first step.
	StartLimited bool `json:"start_limited,omitempty"`
	// StateID names the state folder that started the run, see stateIDOf. It is empty for a run recorded before the field existed.
	StateID string `json:"state_id,omitempty"`
	// ClaimKey is the random part of the key that names the take of the claim, see claimKey. The start of the run records it, so it is durable before the take. It is empty for a run recorded before the field existed.
	ClaimKey string `json:"claim_key,omitempty"`
	// OnOpen is what this start does with an open run of the item. It is an instruction of the start, not state of the run, so the store never holds it: a resume and a replay read it empty.
	OnOpen workflow.OnOpen `json:"-"`
	// Debounce is the window that holds this start back. A later start of the item in the window takes the place of this one. It is an instruction of the start, so the store never holds it. Zero starts at once.
	Debounce time.Duration `json:"-"`
	// Continues is the id of the run that this start waits for. The start joins that run, open or ended, and never starts an attempt. It is an instruction of the start, so the store never holds it. Empty means that the newest run of the item decides.
	Continues string `json:"-"`
	// OnJoined is called once, when the engine accepts the start and the call begins to wait for the run. A refused start never calls it. It is an instruction of the start, so the store never holds it.
	OnJoined func() `json:"-"`
}

// RunOption is a choice for a run that a caller makes when it starts the run.
type RunOption func(*ItemInput)

// RunOnOpen sets what the start does with an open run of its item: join it, or replace it. An empty policy joins.
func RunOnOpen(policy workflow.OnOpen) RunOption { return func(in *ItemInput) { in.OnOpen = policy } }

// RunDebounce holds the start back for the window, and lets a later start of the item in the window take its place. Zero starts at once.
func RunDebounce(window time.Duration) RunOption { return func(in *ItemInput) { in.Debounce = window } }

// RunContinues makes the start wait for the run with this id, open or ended, start no attempt and cancel no run. An empty id lets the newest run of the item decide.
func RunContinues(id string) RunOption { return func(in *ItemInput) { in.Continues = id } }

// RunOnJoined sets the call that JoinRun makes once the engine accepts the start, before it waits for the run.
func RunOnJoined(joined func()) RunOption { return func(in *ItemInput) { in.OnJoined = joined } }

// RunSandbox records the sandbox mode of the run in its input. The caller resolves the mode from its own config, never from the engine that serves the run.
func RunSandbox(mode model.SandboxMode) RunOption { return func(in *ItemInput) { in.Sandbox = mode } }

// ItemResult is what a finished item workflow reports.
// SentBack holds the reason when the watch returned the pull request to draft. The run is finished, and the next run of the item starts a new attempt.
type ItemResult struct {
	Item     string `json:"item"`
	SentBack string `json:"sent_back,omitempty"`
	// Closed holds the text for the owner when the pull request was closed with no merge. The run is finished, and nothing returned to draft.
	Closed string `json:"closed,omitempty"`
	// Merge is the state that the merge step of a workflow file ended in: merged, sent_back or closed. It is empty when the file has no merge step, or when the step did not run.
	Merge string `json:"merge,omitempty"`
	// Stopped is the command step that ended the item on a code of its `stop_on_rc`. It is nil when no step did.
	Stopped *Stopped `json:"stopped,omitempty"`
	// Value is the JSON text of what the entry function of a run that spawn started returned. It is empty for a run that returned None, and for a run that a user started.
	Value json.RawMessage `json:"value,omitempty"`
	// NextPass is the id of the pass of the round that next_pass asked for. The engine starts it after the release. It is empty for a run that asked for none.
	NextPass string `json:"next_pass,omitempty"`
	// Host is what the run did with the build host. The engine writes it into the row of the next pass, so the chain of passes starts and stops the host once. It is nil for a run that asked for no host.
	Host *HostRun `json:"host,omitempty"`
}

// StoppedOutputLimit is the most characters of the output of a stopping step that a status line or a queue row shows.
const StoppedOutputLimit = 120

// Stopped is a command step that ended the item: its name, its exit code and what it printed.
type Stopped struct {
	Step   string `json:"step"`
	RC     int    `json:"rc"`
	Output string `json:"output"`
}

// item runs one item and records the notice of its end.
// The workflow is not queued, so the wait for the owner holds no agent slot.
func (e *Engine) item(parent dbos.Context, in ItemInput) (ItemResult, error) {
	result, err := e.runItem(parent, in)
	e.queueNotice(parent, in, result, err)

	return result, err
}

// runItem runs one item: claim, the steps of its workflow file, release.
func (e *Engine) runItem(parent dbos.Context, in ItemInput) (ItemResult, error) {
	return e.track(withStateID(parent, in.StateID), in, func(ctx dbos.Context, a *attempt) (ItemResult, error) {
		opened, taken, err := e.begin(ctx, in)
		if err != nil {
			e.giveUnstarted(ctx, a, err)

			return ItemResult{}, err
		}

		// The give-back of a cancel reads the token after the attempt ends, so the write needs no lock.
		a.owner = taken.owner

		result, workErr := e.workHolding(ctx, a, opened, taken)

		if ended := e.endItem(ctx, a, taken, workErr); ended != nil {
			return result, ended
		}

		return result, e.endPass(ctx, in, result.NextPass, result.Host)
	})
}

// endItem releases the item of a run whose work ended with workErr, and returns the error of the run.
// A run whose context ended is canceled, interrupted or without its claim. A canceled run is released by the tick; an interrupted run keeps its claim and continues at the next beehest run.
// A run that lost its claim has nothing to release.
// A replay over a changed file records no step: a step recorded at a later id would stand in the way of the replay that follows the author's fix.
// The claim and the worktree go back as a cancel gives them back, with no step, and the parent reads the end of the run at its next look.
// A replay that was cut short records no step either. It gives back its claim only: the run goes on in its worktree when the author repairs or adopts the file.
func (e *Engine) endItem(ctx dbos.Context, a *attempt, taken claimTake, workErr error) error {
	switch {
	case ctx.Err() != nil:
		return workErr
	case replayMismatch(workErr):
		e.giveBack(ctx, a)

		return workErr
	}

	if cut := e.replayCut(ctx, a, taken, workErr); cut != nil {
		return errors.Join(cut, e.giveClaim(ctx, a))
	}

	released := e.finish(ctx, a)
	e.tellParent(ctx, a.in)

	return errors.Join(workErr, released)
}

// replayCut returns the error of a run whose file was refused, or whose replay ended before the steps that an earlier process recorded. It returns nil for any other run.
// A refused run is cut also when no recorded step follows: its script did not start, and a normal release would remove the worktree that its next resume goes on in.
// A run whose next recorded step is the removal of the worktree is not cut: its work is done, and its release replays. A failed read of the steps is logged and cuts no run.
func (e *Engine) replayCut(ctx dbos.Context, a *attempt, taken claimTake, workErr error) error {
	var refused fileRefusal
	if errors.As(workErr, &refused) {
		return workErr
	}

	next, err := e.nextRecorded(ctx, a, taken)

	switch {
	case err != nil:
		e.logger.WarnContext(ctx, "cannot read the recorded steps at the end of the run; the run releases its item in the normal way", "item", a.in.Item, "error", err)

		return nil
	case next == "" || next == treeStepName:
		return nil
	case workErr != nil:
		return workErr
	}

	return fmt.Errorf("the workflow file ends before the step %s, which the run of item %s already recorded. Put the steps before it back in the file. %s", next, a.in.Item, newFileStep(workflowID(ctx), a.in.Item, a.in.Project))
}

// nextRecorded returns the name of the first step that an earlier process recorded after the step that a replayed run reached, or "" when there is none.
func (e *Engine) nextRecorded(ctx dbos.Context, a *attempt, taken claimTake) (string, error) {
	if !replayed(a, taken) {
		return "", nil
	}

	reached, reachedErr := dbos.GetStepID(ctx)
	steps, readErr := dbos.GetWorkflowSteps(e.ctx, a.id)

	if err := errors.Join(reachedErr, readErr); err != nil {
		return "", fmt.Errorf("read the steps of %s: %w", a.id, err)
	}

	next := slices.IndexFunc(steps, func(step dbos.StepInfo) bool { return step.StepID > reached })
	if next < 0 {
		return "", nil
	}

	return steps[next].StepName, nil
}

// replayed reports whether a run replays the claim step of an earlier process.
func replayed(a *attempt, taken claimTake) bool {
	return taken.took.IsZero() && a.id != ""
}

// tellParent sends the end notice of a run that spawn started to the run that spawned it, after the file and the release ended.
// The notice is no recorded step, and it only wakes a first_of of the parent. A notice that cannot be stored is logged and not tried again: the parent finds the end at its next read of the rows.
func (e *Engine) tellParent(ctx dbos.Context, in ItemInput) {
	if in.Parent == "" {
		return
	}

	if err := endNotice(ctx, e.inbox, in.Parent, workflowID(ctx)); err != nil {
		e.logger.WarnContext(ctx, "cannot tell the parent run that this run ended; the parent reads the end at its next look", "item", in.Item, "parent", in.Parent, "error", err)
	}
}

// claimTake is the claim of a run: its owner token, and when the take began. took is zero when this run did not make the take:
// a continued or resumed run replays the claim step, so the age of the lease is not known.
type claimTake struct {
	owner string
	took  time.Time
}

// opening is what the start of a run gives its work: the login of its agent steps, and the cluster that a foreign item pins the run to, empty for an own item.
type opening struct {
	login, foreignHost string
}

// workHolding runs the work of an item while the tick renews its claim. A run that lost the claim returns errClaimLost, with the reason, in place of the error of its work,
// and its gates are canceled when it returns. An agent that outlives the work keeps the claim and the worktree until it ends.
func (e *Engine) workHolding(ctx dbos.Context, a *attempt, opened opening, taken claimTake) (ItemResult, error) {
	forget := e.holds.hold(a, a.in.Project, taken.owner)
	defer forget()

	result, err := e.workTrusted(ctx, a, opened, taken)

	// The run asks for its claim here, so the claim is forgotten after it.
	e.stopLostGates(ctx, a.id, a.in.Item, a.in.Project)

	if !e.awaitLeftAgent(ctx, a) {
		return result, err
	}

	// The claim can be lost during the wait, and then the run has nothing to release.
	if _, lost := e.claimed(a.id, a.in.Item, a.in.Project); lost != nil {
		return result, lost
	}

	return result, err
}

// workTrusted runs the work of an item once the run trusts its claim.
func (e *Engine) workTrusted(ctx dbos.Context, a *attempt, opened opening, taken claimTake) (ItemResult, error) {
	if err := e.trustClaim(ctx, a, taken); err != nil {
		return ItemResult{}, err
	}

	start, err := e.makeTree(ctx, a.in)
	if err != nil {
		return ItemResult{}, err
	}

	result, err := e.runStar(ctx, a.in, opened, start)

	if _, lost := e.claimed(a.id, a.in.Item, a.in.Project); lost != nil {
		return result, lost
	}

	return result, err
}

// earlierSteps returns the steps that an earlier process recorded for a replayed run, and none for any other run.
func (e *Engine) earlierSteps(a *attempt, taken claimTake) ([]dbos.StepInfo, error) {
	if !replayed(a, taken) {
		return nil, nil
	}

	steps, err := dbos.GetWorkflowSteps(e.ctx, a.id)
	if err != nil {
		return nil, fmt.Errorf("read the steps of %s: %w", a.id, err)
	}

	return steps, nil
}

// trustClaim starts the trust in the claim of a run. A run that began its release in an earlier process did all its work then, and the release can have freed the claim before the stop of that process,
// so no renewal of the claim can work. It replays its recorded steps and renews nothing: the tick skips its claim, and the trust lasts for the replay.
// A run whose gates an earlier process canceled for a lost claim stays lost: a replay would read the cancel as the result of the gate.
// A run with a refused cancel stays lost too: the try is a step of the run, and the workflow file makes no such step in a replay.
func (e *Engine) trustClaim(ctx context.Context, a *attempt, taken claimTake) error {
	steps, err := e.earlierSteps(a, taken)
	if err != nil {
		return err
	}

	if reason := cutReason(steps); reason != "" {
		return e.lostError(a.id, a.in.Item, a.in.Project, reason)
	}

	if releaseIndex(steps) < 0 {
		return e.firstTrust(ctx, a, taken)
	}

	e.holds.freed(a)
	e.trust(a, e.deps.Clock.now(), e.deps.Clock.wall())

	return nil
}

// firstTrust starts the trust in a claim. A take that this run made is trusted from the start of the take. A take of unknown age
// needs one good renewal before the first agent starts.
func (e *Engine) firstTrust(ctx context.Context, a *attempt, taken claimTake) error {
	if !taken.took.IsZero() {
		e.trust(a, taken.took, taken.took.Round(0))

		return nil
	}

	// The first renewal moves the lease to now, so the renewal of the process that ran before is read first.
	e.remember(ctx, a, taken.owner)

	if err := e.firstRenewal(ctx, a, taken.owner); err != nil {
		return err
	}

	_, err := e.claimed(a.id, a.in.Item, a.in.Project)

	return err
}

// makeTree makes the worktree of a round item before its workflow file runs, so the command and gate steps of the item run in the repository.
// It returns the commit of the worktree, which every later step of the run makes a removed worktree again at. The step is recorded, so a resumed run
// reads the same commit and does not run it again. Any other item, and a round item of a project with no repository, gets no step and an empty commit.
func (e *Engine) makeTree(ctx dbos.Context, in ItemInput) (string, error) {
	if !model.IsRoundItem(in.Item) || !e.hasRepository(in.Project) {
		return "", nil
	}

	start, err := runStep(e, ctx, treeMakeStepName, func(c context.Context) (string, error) { return e.ensureTree(c, in) })
	if err != nil {
		return "", fmt.Errorf("%s of item %s: %w", treeMakeStepName, in.Item, err)
	}

	return start, nil
}

// ensureTree is the body of the make worktree step: it makes the worktree of the item, shows the folder that a worktree with work moved to, and returns the
// head. The event is set in the body of the step, so a replay of the recorded step sets nothing again. It is set also when Ensure fails after the move,
// because the next attempt lists that folder as an earlier one and shows it never.
func (e *Engine) ensureTree(ctx context.Context, in ItemInput) (string, error) {
	before, err := e.kept(ctx, in)
	if err != nil {
		return "", err
	}

	dir, err := e.deps.Trees.Ensure(ctx, in.Project, in.Item, "", "")
	if shown := e.showKept(ctx, in, before); shown != nil {
		return "", errors.Join(err, shown)
	}

	if err != nil {
		return "", err
	}

	return folderHead(ctx, e.deps.Trees.Git(dir))
}

// kept lists the folders that hold the worktrees that earlier attempts of the item moved away. A build that keeps none lists none.
func (e *Engine) kept(ctx context.Context, in ItemInput) ([]string, error) {
	if e.deps.KeptTrees == nil {
		return nil, nil
	}

	return e.deps.KeptTrees.Kept(ctx, in.Project, in.Item)
}

// showKept sets the event that names the folder that this attempt moved the worktree of the item to: the one that before does not list. It sets none when
// the attempt moved none. ctx is the context that the workflow library gives to the body of a step.
func (e *Engine) showKept(ctx context.Context, in ItemInput, before []string) error {
	after, err := e.kept(ctx, in)
	if err != nil {
		return err
	}

	for _, folder := range after {
		if slices.Contains(before, folder) {
			continue
		}

		step, ok := ctx.(dbos.Context)
		if !ok {
			return fmt.Errorf("item %s cannot show the folder of its kept worktree %s: the step has no run to hold it", in.Item, folder)
		}

		return show(step, in.Item, keptKey, folder, "the folder of its kept worktree")
	}

	return nil
}

// remember reads the last renewal of the lease of the claim of the owner from the claim store and keeps it with the claim of the run. A read that fails is logged
// and keeps nothing: the only cost is that the trace of a later loss gives no run time.
func (e *Engine) remember(ctx context.Context, a *attempt, owner string) {
	renewed, err := e.deps.Beats.Renewed(ctx, a.in.Project, owner, a.in.Item)
	if err != nil {
		e.logger.WarnContext(ctx, "cannot read the last renewal of the claim", "item", a.in.Item, "error", err)

		return
	}

	e.holds.remember(a, renewed)
}

// firstRenewal renews a claim of unknown age until a renewal works or the tracker says the claim is gone, as the tick does, so one busy tracker call
// does not end a run that took a fresh claim. It gives up when a limit of trust has passed since the first try: the lease of that take can have ended.
func (e *Engine) firstRenewal(ctx context.Context, a *attempt, owner string) error {
	first := e.deps.Clock.now()

	for {
		start, wall := e.deps.Clock.now(), e.deps.Clock.wall()

		text, err := e.beatOne(ctx, claimHold{project: a.in.Project, owner: owner}, trustLimit-e.deps.Clock.age(first))
		if err == nil || text != "" {
			e.settle(a, start, wall, text, err)

			return nil
		}

		if e.deps.Clock.age(first) >= trustLimit {
			return fmt.Errorf("renew the claim of item %s before the first agent starts: %w", a.in.Item, err)
		}

		if err := proc.Sleep(ctx, cmp.Or(e.deps.Clock.Poll, tickInterval)); err != nil {
			return err
		}
	}
}

// finish releases the item of an attempt. The token file of the run ends with a release that worked, while it still holds the token of the attempt:
// a later run that reuses the run id must not read a dead token, and the token of a later resume stays.
func (e *Engine) finish(ctx dbos.Context, a *attempt) error {
	return e.forgetReleased(a, e.release(ctx, a.in, a.owner))
}

// giveClaim releases the claim of an attempt with no step and leaves its worktree as it is.
func (e *Engine) giveClaim(ctx context.Context, a *attempt) error {
	err := e.releaseClaim(ctx, a.in.Project, a.in.Item, a.owner)
	if err != nil {
		err = fmt.Errorf("%s of item %s: %w", model.StepRelease, a.in.Item, err)
	}

	return e.forgetReleased(a, err)
}

// forgetReleased ends the token file of an attempt whose release gave err, and returns err. A release that failed keeps the file.
func (e *Engine) forgetReleased(a *attempt, err error) error {
	if err == nil {
		e.forgetAttempt(a.id, a.owner)
	}

	return err
}

// releaseClaim gives the claim of the owner token back to the tracker, within the time limit of one release call.
func (e *Engine) releaseClaim(ctx context.Context, project, item, owner string) error {
	ctx, cancel := ReleaseDeps{Clock: e.deps.Clock}.limit(ctx)
	defer cancel()

	return e.deps.Lifecycle.Release(ctx, project, item, owner)
}

// release ends an item while its claim is still held: first the worktree, then the claim of the owner token.
// A worktree that stays is not a failure; the step logs why.
func (e *Engine) release(ctx dbos.Context, in ItemInput, owner string) error {
	kept, treeErr := runStep(e, ctx, treeStepName, func(c context.Context) (string, error) {
		return e.removeTree(c, in.Project, in.Item)
	})
	if kept != "" {
		e.logger.Info("kept the worktree", "item", in.Item, "reason", kept)
	}

	if treeErr != nil {
		treeErr = fmt.Errorf("%s of item %s: %w", treeStepName, in.Item, treeErr)
	}

	releaseClaim := func(c context.Context, project, item string) error { return e.releaseClaim(c, project, item, owner) }

	return errors.Join(treeErr, e.lifecycle(ctx, model.StepRelease, releaseClaim, in.Project, in.Item))
}

// begin waits for the start limit, reads who wrote the item, then claims it. A foreign item that the run may not hold ends the run before the claim.
// A login in the input, from a spawn or the queue, is the login of every agent step that names no runner.
// A run with no login in its input picks one at its first agent step, and a resumed run replays that pick.
func (e *Engine) begin(ctx dbos.Context, in ItemInput) (opening, claimTake, error) {
	if err := e.awaitStart(ctx, in); err != nil {
		return opening{}, claimTake{}, err
	}

	foreignHost, err := e.origin(ctx, in)
	if err != nil {
		return opening{}, claimTake{}, err
	}

	owner, took, err := e.claim(ctx, in)

	return opening{login: in.Login, foreignHost: foreignHost}, claimTake{owner: owner, took: took}, err
}

// claim takes the claim of an item and returns its owner token and the time the take began. A resumed or forked run replays this step, makes no take and waits for nothing, so its time is zero.
// A run that stops after the take and before the record of this step runs the step again. The take has the same key then, so it gets the same token and the claim that the run holds already.
func (e *Engine) claim(ctx dbos.Context, in ItemInput) (string, time.Time, error) {
	var took time.Time

	recorded, err := runStep(e, ctx, string(model.StepClaim), func(c context.Context) (owner string, err error) {
		owner, took, err = e.take(c, in, workflowID(ctx))

		return owner, err
	})
	if err != nil {
		return "", time.Time{}, fmt.Errorf("%s of item %s: %w", model.StepClaim, in.Item, err)
	}

	owner, err := e.ownerOf(ctx, in, recorded)

	return owner, took, err
}

// take claims the item for the run id, and returns the token and the time of the take. It waits for the agent and the release of an earlier attempt of the item first, as a replace starts the next attempt before the engine released the one it canceled.
// A run whose resume holds the claim makes no take, or its own resume would refuse it: take returns the token of the resume and no time.
func (e *Engine) take(ctx context.Context, in ItemInput, id string) (string, time.Time, error) {
	if saved, err := savedOwner(e.dir, id); err != nil || saved != "" {
		return saved, time.Time{}, err
	}

	if err := e.awaitOldAgent(ctx, in.Project, in.Item, id); err != nil {
		return "", time.Time{}, err
	}

	if err := e.awaitRelease(ctx, in.Item, id); err != nil {
		return "", time.Time{}, err
	}

	took := e.deps.Clock.now()
	owner, err := e.deps.Lifecycle.Claim(ctx, in.Project, in.Item, in.claimKey(id))
	if claimHeld(err) {
		err = withAgent(err, e.procs.leftAgent(ctx, in.Project, in.Item), e.slots.ofRun(in.Project, in.Item, ""))
	}

	return owner, took, err
}

// ownerOf returns the token of the claim of the run: the token that beehest resume or beehest fork saved for it, or else the recorded one. It then shows the other orchestrators of the project.
func (e *Engine) ownerOf(ctx dbos.Context, in ItemInput, recorded string) (string, error) {
	saved, err := savedOwner(e.dir, workflowID(ctx))
	if err != nil {
		return "", err
	}

	owner := cmp.Or(saved, recorded)

	return owner, e.listOthers(ctx, in, owner)
}

// listOthers reads the other orchestrators that hold items in the project and shows them, so status names them. The read is a recorded step.
// A run with no one else shows nothing. A read that fails ends the run, because a failed read is not "nobody else runs".
func (e *Engine) listOthers(ctx dbos.Context, in ItemInput, owner string) error {
	if e.deps.Others == nil {
		return nil
	}

	lines, err := runStep(e, ctx, othersStep, func(c context.Context) ([]string, error) {
		return e.deps.Others.Others(c, in.Project, owner)
	})
	if err != nil {
		return fmt.Errorf("%s of item %s: %w", othersStep, in.Item, err)
	}

	if len(lines) == 0 {
		return nil
	}

	return show(ctx, in.Item, othersKey, lines, "the other orchestrators")
}

// lifecycle runs one step around the work of an item. The ready and release steps of the lifecycle plug in here.
func (e *Engine) lifecycle(ctx dbos.Context, step model.Step, call func(context.Context, string, string) error, project, item string) error {
	_, err := runStep(e, ctx, string(step), func(c context.Context) (struct{}, error) {
		return struct{}{}, call(c, project, item)
	})
	if err != nil {
		return fmt.Errorf("%s of item %s: %w", step, item, err)
	}

	return nil
}

// waitOwner blocks until the owner answers through beehest answer. The wait holds no queue slot.
// The findings are the question: status shows them while the run waits.
func (s *script) waitOwner(question string) (string, error) {
	answer, _, err := s.waitOwnerUntil(question, 0)
	return answer, err
}

// waitOwnerUntil is waitOwner with a deadline. A deadline of zero is no deadline. When the deadline passes first, the answer is empty and timedOut is true.
func (s *script) waitOwnerUntil(question string, deadline time.Duration) (answer string, timedOut bool, err error) {
	item := s.in.Item
	if err := show(s.ctx, item, questionKey, s.e.redact(question), "its question"); err != nil {
		return "", false, err
	}

	s.e.announce(s.ctx, s.in.Project, item, question)

	answer, timedOut, err = s.receiveAnswer(deadline)
	if err == nil {
		err = dbos.SetEvent(s.ctx, questionKey, "")
	}

	if err != nil {
		return "", false, fmt.Errorf("item %s waits for the owner: %w. Answer with beehest answer %s <text>", item, err, item)
	}

	return answer, timedOut, nil
}

// show sets an event of the run that status reads. what names the event for the error.
func show[T any](ctx dbos.Context, item, key string, value T, what string) error {
	if err := dbos.SetEvent(ctx, key, value); err != nil {
		return fmt.Errorf("item %s cannot show %s: %w", item, what, err)
	}

	return nil
}

// receiveAnswer waits for the answer of the owner: the first answer that names no wait. An answer to a wait that names people is not one.
// The end of the deadline is a recorded step, so a replay waits no longer than the first run did.
func (s *script) receiveAnswer(deadline time.Duration) (answer string, timedOut bool, err error) {
	end, err := s.endOf(deadline)
	if err != nil {
		return "", false, err
	}

	for {
		v, got, late, err := s.nextVoice(end)

		switch {
		case err != nil:
			return "", false, err
		case late:
			return "", true, nil
		case got && v.Wait == "":
			return v.Text, false, nil
		}
	}
}
