package merge

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

// settings refuses a merge with no repository or base.
func (a *attempt) settings() *refusal {
	for _, key := range []struct{ name, value string }{
		{"repository", a.req.Repo}, {"base branch", a.req.Base},
	} {
		if key.value == "" {
			return refuse("REFUSE: the " + key.name + " of the merge is not set.")
		}
	}

	return nil
}

// pin refuses a gated commit id that is not the full 40 characters.
func (a *attempt) pin() *refusal {
	if len(a.req.Gated) != shaLength {
		return refuse(fmt.Sprintf("REFUSE: gated SHA must be the full 40 characters, got '%s'", a.req.Gated))
	}

	return nil
}

// state shows the first read and refuses a pull request that is not open, not on the base, not on the gated head or not mergeable.
func (a *attempt) state() *refusal {
	view := a.view
	if view.IsDraft == nil {
		return transient(fmt.Sprintf("REFUSE: cannot read #%d for its state", a.req.PR))
	}

	state, base, head, mergeable := a.facts.State, a.facts.Base, a.facts.Head, model.Deref(view.Mergeable)
	a.say("before: " + tsvLine(state, strconv.FormatBool(*view.IsDraft), base, head, mergeable))

	return a.readRefusal(state, base, head, mergeable)
}

// readRefusal refuses a first read whose state, base, head or mergeable value is not the one the merge needs.
func (a *attempt) readRefusal(state, base, head, mergeable string) *refusal {
	switch {
	case state != stateOpen && !a.replayed():
		return refuse("REFUSE: state is " + state)
	case base != a.req.Base:
		return refuse("REFUSE: base is not " + a.req.Base).detailed("base of the pull request: " + base)
	case head != a.req.Gated:
		stop := refuse(fmt.Sprintf("REFUSE: head %s is not the gated %s. Re-gate.", head, a.req.Gated))
		stop.other = head

		return stop
	case mergeable == "UNKNOWN" && !a.replayed():
		return &refusal{stop: Refused, reason: Unsettled, lines: []string{"REFUSE: mergeable is UNKNOWN"}}
	case mergeable != "MERGEABLE" && !a.replayed():
		return refuse("REFUSE: mergeable is " + mergeable)
	}

	return nil
}

// held refuses a pull request that carries the hold label of the request. With no hold label, nothing is held.
// Case does not count, as the forge treats label names.
func (a *attempt) held() *refusal {
	for _, label := range a.view.Labels {
		if a.req.Hold != "" && strings.EqualFold(label.Name, a.req.Hold) {
			return refuse(fmt.Sprintf("REFUSE: #%d has the label %s, so it is held. Remove the label to release it.", a.req.PR, a.req.Hold))
		}
	}

	return nil
}

// tsvLine joins values with tabs. A tab, a newline or a backslash inside a value is escaped, so no value splits the line.
func tsvLine(values ...string) string {
	escape := strings.NewReplacer("\\", "\\\\", "\t", "\\t", "\n", "\\n", "\r", "\\r")
	cells := make([]string, len(values))

	for i, value := range values {
		cells[i] = escape.Replace(value)
	}

	return strings.Join(cells, "\t")
}

// draft refuses a draft unless the owner allowed readying it, or the draft is the one that the caller opened. A draft skips its checks, so the checks guard judged nothing.
func (a *attempt) draft() *refusal {
	if !*a.view.IsDraft || a.req.AllowReady || (a.req.OwnDraft != 0 && a.req.PR == a.req.OwnDraft) || a.replayed() {
		return nil
	}

	return refuse(
		fmt.Sprintf("REFUSE: #%d is a draft. Merging it means marking it ready first, which is a separate decision.", a.req.PR),
		"        Pass --allow-ready if readying it is what you mean.",
		"        Its checks are skipped while it is a draft, so the checks guard judged nothing.",
		"        Ready it, let CI run, then run the merge again.",
	)
}
