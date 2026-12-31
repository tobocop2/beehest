package merge

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

// Protections is what the merge reads to learn what the forge requires of the base. A forge that also implements Protections lets the merge refuse a base
// that would not require the gate and the review. A forge that cannot read it returns an error with the cause model.ErrNoCapability.
type Protections interface {
	Protection(ctx context.Context, branch string) (model.Protection, error)
}

// protected refuses before any write when the protection of the base does not match the project. A project with credentials needs a base that requires
// both beehest statuses and a pull request, because the forge, not beehest, enforces them. A project with no credentials posts no status, so a base that
// requires one would block every merge, and the merge says so. A read that fails for such a project does not refuse: the forge still enforces its own rules.
func (a *attempt) protected() *refusal {
	reads, ok := a.forge.(Protections)
	if !ok {
		return a.unreadable(nil)
	}

	protection, err := reads.Protection(a.ctx, a.req.Base)
	if err != nil {
		return a.unreadable(err)
	}

	if !a.req.Credentialed {
		return a.needsCredentials(protection)
	}

	return incomplete(a.req.Base, protection, "run the merge again")
}

// RefuseBase is the refusal that the merge gives a project with credentials for its base, for a caller that reads the base before any merge.
// again says what to do once the rule is there. The result is nil for a base that has each rule.
func RefuseBase(ctx context.Context, forge any, base, forgeName, again string) error {
	reads, ok := forge.(Protections)
	if !ok {
		return unreadableBase(base, forgeName, nil).then(again).err()
	}

	protection, err := reads.Protection(ctx, base)
	if err != nil {
		return unreadableBase(base, forgeName, err).then(again).err()
	}

	if refused := incomplete(base, protection, again); refused != nil {
		return refused.err()
	}

	return nil
}

// baseRefusal is the error that holds the lines of a refusal of a base.
type baseRefusal string

func (r baseRefusal) Error() string { return string(r) }

// err is the refusal as an error, with its lines and its detail.
func (r *refusal) err() error {
	return baseRefusal(strings.Join(slices.Concat(r.lines, r.detail), "\n"))
}

// then adds what to do next to the detail of the refusal.
func (r *refusal) then(again string) *refusal { return r.detailed("        Then " + again + ".") }

// incomplete refuses a base whose protection lacks a pull request rule or a required status. The refusal names the base, the missing pieces and the fix.
func incomplete(base string, protection model.Protection, again string) *refusal {
	missing := protection.Missing(false)
	if len(missing) == 0 {
		return nil
	}

	return refuse(
		fmt.Sprintf("REFUSE: the base %s does not require %s.", base, strings.Join(missing, " and ")),
		fmt.Sprintf("        The project has `credentials`, so the forge must enforce the gate and the review of %s. Without that rule a member could merge with no verdict.", base),
		fmt.Sprintf("        Add a ruleset on %s that requires a pull request and the statuses %s (docs/design/trust.md, section \"The ruleset\"), then %s.", base, strings.Join(model.RequiredContexts(), " and "), again),
	)
}

// unreadable is the answer when the protection of the base was not read. A project with credentials is refused. A failed read is a cause that can pass,
// and a forge that cannot read at all is not. A project with no credentials goes on.
func (a *attempt) unreadable(err error) *refusal {
	if !a.req.Credentialed {
		return nil
	}

	return unreadableBase(a.req.Base, a.req.ForgeName, err)
}

// unreadableBase is the refusal of a project with credentials whose base was not read.
func unreadableBase(base, forgeName string, err error) *refusal {
	if err != nil && !errors.Is(err, model.ErrNoCapability) {
		return transient("REFUSE: cannot read the protection of the base " + base).detailed(err.Error())
	}

	return refuse(
		fmt.Sprintf("REFUSE: the forge %s cannot read the protection of the base %s.", forgeName, base),
		"        The project has `credentials`, and merge needs the protection to prove that the forge requires the gate and the review.",
		"        Use a forge that can read it, or remove `credentials` from the project to keep the guards of a project with no writer.",
	)
}

// needsCredentials refuses a project with no credentials when the base requires a status that beehest posts. Nothing posts it, so no merge could pass.
func (a *attempt) needsCredentials(protection model.Protection) *refusal {
	for _, name := range model.RequiredContexts() {
		if !slices.Contains(protection.RequiredStatuses, name) {
			continue
		}

		return refuse(
			fmt.Sprintf("REFUSE: the base %s requires the status %s, and the project has no `credentials` key, so beehest cannot post it.", a.req.Base, name),
			"        The project needs credentials: add a `writer` entry to `credentials` (docs/design/trust.md, section \"Credential config\"), then run the merge again.",
		)
	}

	return nil
}
