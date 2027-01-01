package flow

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/landing"
	"github.com/tobocop2/beehest/internal/model"
)

// errForeignHost is returned when a run that holds a foreign item names a build host whose block is not credentials = "none".
var errForeignHost = errors.New(`a run that holds a foreign item builds only on a build host with credentials = "none"`)

// originStepName is the recorded step before the claim of every run: it reads who wrote the item and refuses a foreign item that the run may not hold.
const originStepName = "origin"

// The outcomes that a refusal of a foreign item names: at the start of a run, and at a later read of its pull request.
const (
	startRefused = "was not started"
	readRefused  = "stopped"
)

// origin runs the recorded step that refuses an item from another account before the claim, unless the run may hold one.
// It records and returns the cluster that a foreign run is pinned to, and empty for an own item.
func (e *Engine) origin(ctx dbos.Context, in ItemInput) (string, error) {
	return runStep(e, ctx, originStepName, func(c context.Context) (string, error) {
		origin, err := e.readOrigin(c, in)

		return e.admit(c, workflowID(ctx), in, startRefused, origin, err)
	})
}

// readOrigin reads who wrote the item: its issue, which the reader finds when the tracker keeps its items as issues on the forge, and, for a project
// with a forge, the pull request that the one read of its facts finds. A build with no reader reads nothing for a project with no forge.
func (e *Engine) readOrigin(ctx context.Context, in ItemInput) (model.Origin, error) {
	issue, err := e.issueAuthor(ctx, in.Project, in.Item)
	if err != nil || e.facts(in.Project).Forge == "" {
		return model.Origin{Issue: issue}, err
	}

	facts, err := e.deps.Preflight.ReadPull(ctx, in.Project, in.Item, true)

	return model.Origin{Issue: issue, Pull: facts.Authored()}, err
}

// issueAuthor reads who wrote the issue of the item. A build with no reader reads nothing for a project with no forge, and fails for a project with one.
func (e *Engine) issueAuthor(ctx context.Context, project, item string) (model.Authored, error) {
	if e.deps.Preflight != nil {
		return e.deps.Preflight.IssueAuthor(ctx, project, item)
	}

	if e.facts(project).Forge != "" {
		return model.Authored{}, errNoPreflight
	}

	return model.Authored{}, nil
}

// admit refuses the item of the run when another account wrote its issue or its pull request, or when the read failed, unless the run
// is in the sandbox and the project declares a build host with credentials = "none" that passes its check.
// An admitted foreign item gives the first such cluster of the project: the run builds there only. An own item gives empty.
func (e *Engine) admit(ctx context.Context, run string, in ItemInput, outcome string, origin model.Origin, read error) (string, error) {
	from, by := foreignPart(origin, read)
	if from == "" {
		return "", nil
	}

	fix, allowed := e.mayHoldForeign(ctx, in)
	if allowed {
		return e.facts(in.Project).FreeHost(), nil
	}

	return "", fmt.Errorf(`item %s %s: %s. A foreign item runs only in the sandbox on a build host with credentials = "none". %s. %s%s`, in.Item, outcome, from, fix, startOverStep(run, in.Item, in.Project), e.listHint(in.Project, by))
}

// foreignPart says which part of the item another account wrote, and gives that account. A failed read counts as foreign and gives no account. An own item gives an empty text.
func foreignPart(origin model.Origin, read error) (string, model.Account) {
	switch {
	case read != nil:
		return fmt.Sprintf("beehest cannot read who wrote it (%v)", read), model.Account{}
	case origin.Issue.Foreign() && origin.Issue.Number == 0:
		return fmt.Sprintf("the item comes from another account (%s)", writtenBy(origin.Issue)), origin.Issue.Account
	case origin.Issue.Foreign():
		return fmt.Sprintf("its issue #%d comes from another account (%s)", origin.Issue.Number, writtenBy(origin.Issue)), origin.Issue.Account
	case origin.Pull.Foreign():
		return fmt.Sprintf("its pull request #%d comes from another account (%s)", origin.Pull.Number, writtenBy(origin.Pull)), origin.Pull.Account
	}

	return "", model.Account{}
}

// mayHoldForeign says whether the run may hold a foreign item: its mode is on and the project declares a build host with credentials = "none" that passes its check.
// When it may not, the text says what to change.
func (e *Engine) mayHoldForeign(ctx context.Context, in ItemInput) (string, bool) {
	if in.Sandbox != model.SandboxOn {
		return `Remove sandbox = "off" from the project and declare the host`, false
	}

	if e.deps.Hosts == nil {
		return "Use a build that can check the build host", false
	}

	if err := e.deps.Hosts.CheckCredentials(ctx, in.Project); err != nil {
		return fmt.Sprintf("Fix the build host: %v", err), false
	}

	return "", true
}

// admittedPull is the number of a pull request whose code may enter the worktree of the run. Only admitPull makes one, and the fetch of a pull request
// takes one, so no step fetches the code of a pull request with no check of its author.
type admittedPull struct{ number int }

// codeRefusal says why the code of a pull request may not enter the worktree of the run: the account that wrote it, or the cause of a failed read of it.
// hint says how a project lists that account. Only the error of a step shows it: a text that a workflow can post names no account.
type codeRefusal struct {
	author model.Authored
	cause  error
	hint   string
}

// admitPull is the one check of every step that brings the code of a pull request into a worktree: the pull request pr, or that of the item when pr is 0.
// A run that is pinned to a build host with credentials = "none" may hold any code. Every other run can build on this machine, now or in a later run of
// the item in the same worktree, so it takes only a pull request of the owner or of an account that the project lists. A pull request that is not there and a failed read are refused.
func (s *script) admitPull(ctx context.Context, item string, pr int) (admittedPull, *codeRefusal) {
	if s.foreignHost != "" {
		return admittedPull{number: pr}, nil
	}

	if s.e.deps.Preflight == nil {
		return admittedPull{}, &codeRefusal{cause: errNoPreflight}
	}

	author, err := s.e.deps.Preflight.PullAuthor(ctx, s.in.Project, item, pr)
	if err != nil || author.Number == 0 || author.Foreign() {
		return admittedPull{}, &codeRefusal{author: author, cause: err, hint: s.e.listHint(s.in.Project, author.Account)}
	}

	return admittedPull{number: pr}, nil
}

// ofFetch is the error of a fetch of the pull request pr that the run refuses.
func (r *codeRefusal) ofFetch(pr int) error {
	const fix = `This run holds an item of the owner, so its commands can run on this machine. Review it in a run of its own item, on a build host with credentials = "none": beehest run <item>`

	switch {
	case r.cause != nil:
		return fmt.Errorf("pull request #%d was not fetched: beehest cannot read who wrote it (%w). %s", pr, r.cause, fix)
	case r.author.Number == 0:
		return fmt.Errorf("pull request #%d was not fetched: beehest found no such pull request. %s", pr, fix)
	}

	return fmt.Errorf("pull request #%d was not fetched: it comes from another account (%s). %s%s", pr, writtenBy(r.author), fix, r.hint)
}

// ofMember is the reason that a batch refuses a member. A workflow can post it under the credential of the owner, so it holds no text of a failed read.
func (r *codeRefusal) ofMember() string {
	switch {
	case r.cause != nil:
		return "beehest cannot read who wrote its pull request. The log of the engine has the cause. Run the batch again"
	case r.author.Number == 0:
		return "it has no pull request, so nothing says who wrote its code"
	}

	return fmt.Sprintf("its pull request comes from another account (%s), and a batch builds only pull requests of the owner and of the accounts that the project lists", r.author.Association)
}

// refusedMembers lists the members of a batch whose code the run may not hold, each with the reason. The cause of a failed read goes to the log.
func (s *script) refusedMembers(ctx context.Context, members []string) []landing.Outcome {
	refused := []landing.Outcome{}

	for _, member := range members {
		_, refusal := s.admitPull(ctx, member, 0)
		if refusal == nil {
			continue
		}

		if refusal.cause != nil {
			s.e.logger.WarnContext(ctx, "cannot read who wrote the pull request of a member; the batch refuses it", "item", s.in.Item, "member", member, "error", refusal.cause)
		}

		refused = append(refused, landing.Outcome{Item: member, Reason: refusal.ofMember()})
	}

	return refused
}

// itemOf is the item that a later read with the id reads: the id, or the item of the run when the id is empty. An id that the run refuses as an item is refused.
func (s *script) itemOf(id string) (string, error) {
	item := cmp.Or(id, s.in.Item)

	return item, checkItemID(item)
}

// owns reports whether a later read of the item judges its author: the project has a forge, and the item is the item of the run as its tracker keys it.
func (s *script) owns(item string) (bool, error) {
	if s.e.facts(s.in.Project).Forge == "" {
		return false, nil
	}

	if item == s.in.Item {
		return true, nil
	}

	same, err := s.e.deps.Preflight.SameItem(s.in.Project, item, s.in.Item)
	if err != nil {
		return false, fmt.Errorf("ask the tracker whether item %s is item %s: %w", item, s.in.Item, err)
	}

	return same, nil
}

// admitOwn applies the rule of the start again to the pull request that a later read of the item of the run found, because a pull request can open
// after the start. The check judges the pull request of that one read, which carries its author. A read that is not own passes.
// It gives the cluster that an admitted foreign pull request pins the run to, for the record of the read, and empty otherwise.
func (s *script) admitOwn(ctx context.Context, own bool, pull model.Authored) (string, error) {
	if !own {
		return "", nil
	}

	return s.e.admit(ctx, workflowID(s.ctx), s.in, readRefused, model.Origin{Pull: pull}, nil)
}

// buildHostWord is the host keyword of a call that runs on the build host of the run.
const buildHostWord = "build"

// pinCall sends a command or gate call that names no host to the build host of a run that holds a foreign item, so no program runs in the folder
// of the item on this machine. It says whether it did. A write step is refused instead (noForeignWrite): it runs under the credentials of the owner.
func (s *script) pinCall(host *string) bool {
	if *host != "" || s.foreignHost == "" {
		return false
	}

	*host = buildHostWord

	return true
}

// pinRefusal names the pin in the refusal of a call that pinCall sent to the build host, because the call itself names no host.
func (s *script) pinRefusal(pinned bool, err error) error {
	if !pinned || err == nil {
		return err
	}

	return fmt.Errorf("a run that holds a foreign item runs a command or a gate with no host on its credential-free build host %s: %w", s.foreignHost, err)
}

// pinTo keeps the cluster that a recorded step pinned the run to. The first pin holds; an empty one changes nothing.
func (s *script) pinTo(cluster string) {
	s.foreignHost = cmp.Or(s.foreignHost, cluster)
}

// buildCluster is the cluster that a build step of the run names: the cluster of host_up, checked against the pin of a foreign run.
func (s *script) buildCluster() (string, error) {
	return s.pinned(s.hostChosen)
}

// pinned is the cluster that a foreign run uses for a build step that names cluster: its pin when cluster is empty, and cluster when its host block
// is credentials = "none". Any other cluster is refused. A run of an own item uses cluster as it is.
func (s *script) pinned(cluster string) (string, error) {
	switch {
	case s.foreignHost == "":
		return cluster, nil
	case cluster == "":
		return s.foreignHost, nil
	case s.e.facts(s.in.Project).IsFree(cluster):
		return cluster, nil
	}

	return "", fmt.Errorf("%w: the build host %s is not declared credentials = \"none\". Name %s, or name no build host", errForeignHost, cluster, s.foreignHost)
}

// withholdForeign says whether a list read withholds the text of its foreign rows: at least one row is foreign, and the run may not hold foreign text.
func (e *Engine) withholdForeign(ctx context.Context, in ItemInput, foreign bool) bool {
	if !foreign {
		return false
	}

	_, allowed := e.mayHoldForeign(ctx, in)

	return !allowed
}
