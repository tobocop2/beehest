package flow

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/proc"
)

// A forge can give the head from before a push for some seconds after the push. lateReads is the most reads of such a pull request, and lateEvery is the wait between two of them.
const (
	lateReads = 10
	lateEvery = 3 * time.Second
)

// pushedHead is the head that a step expects on the pull request of an item.
type pushedHead struct{ project, item, head string }

// headRead is one read of a pull request. Other is the head that the forge gave, or empty when it is the expected one.
type headRead[T any] struct {
	Value T
	Other string
}

// settledRead returns the last answer of read. While the forge gives the head that the push of want replaced, it reads again, at most lateReads times in all.
// late is true when the last answer still has that head. An answer with any other head is returned at once. The caller runs it in a recorded step, so a replay reads nothing again.
func settledRead[T any](ctx context.Context, e *Engine, want pushedHead, read func(context.Context) (headRead[T], error)) (got headRead[T], late bool, err error) {
	got, err = read(ctx)
	if err != nil || got.Other == "" {
		return got, false, err
	}

	replaced, err := e.replacedBy(want)

	for n := 1; err == nil && replaced != "" && got.Other == replaced; n++ {
		if n == lateReads {
			return got, true, nil
		}

		if err = e.deps.Clock.pause(ctx, lateEvery); err == nil {
			got, err = read(ctx)
		}
	}

	return got, false, err
}

// settledMerge is settledRead for a call of the merge package, which writes nothing when its first read gives another head.
// When the wait ends with the head from before the push, the result is a refusal for a cause that can pass.
func settledMerge(ctx context.Context, e *Engine, want pushedHead, call func(context.Context) (merge.Result, error)) (merge.Result, error) {
	got, late, err := settledRead(ctx, e, want, func(c context.Context) (headRead[merge.Result], error) {
		result, err := call(c)

		return headRead[merge.Result]{Value: result, Other: result.Other}, err
	})
	if late {
		line := "REFUSE: " + lateText(want.head, got.Other)

		return merge.Result{Stop: merge.Refused, Reason: merge.Transient, Lines: []string{line}, Refusal: []string{line}}, nil
	}

	return got.Value, err
}

// pause waits for d inside a step, or until ctx ends.
func (c clock) pause(ctx context.Context, d time.Duration) error {
	if c.Pause != nil {
		return c.Pause(ctx, d)
	}

	return proc.Sleep(ctx, d)
}

// replacedBy returns the head that the newest recorded push of want replaced on its branch. It is empty when no run of the item pushed that head, or when the replaced head is not known.
func (e *Engine) replacedBy(want pushedHead) (string, error) {
	pushes, err := pushesOf(e.store(), want.project, want.item)

	return replacedIn(pushes, want.head), err
}

// replacedIn is replacedBy over pushes, the newest first. A push that named no lease replaced the head that the push before it left on the branch.
// A push to a branch that was already at head replaced nothing, so the push before it is the one that counts.
func replacedIn(pushes []recordedPush, head string) string {
	for at, push := range pushes {
		if push.head != head {
			continue
		}

		if replaced := cmp.Or(push.replaced, headBefore(pushes[at+1:], push)); replaced != "" && replaced != head {
			return replaced
		}
	}

	return ""
}

// headBefore returns the newest head of older on the branch of push that is not the head of push, or an empty text.
func headBefore(older []recordedPush, push recordedPush) string {
	for _, one := range older {
		if strings.EqualFold(one.branch, push.branch) && one.head != push.head {
			return one.head
		}
	}

	return ""
}

// lateText says that the forge still gives the head replaced, from before the push of head.
func lateText(head, replaced string) string {
	return fmt.Sprintf("the forge still gives %s, the head from before the push of %s", replaced, head)
}
