package flow

import (
	"context"
	"errors"

	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/workflow"
)

// pushTagKind is the step kind and the builtin name of push_tag, and tagKeyword names the tag it pushes.
const (
	pushTagKind = "push_tag"
	tagKeyword  = "tag"
)

// pushTag pushes a lightweight tag at a head of the clone of the project, from the engine process, and never moves a tag.
// The run must hold a trusted claim, so a run that lost its item pushes nothing.
// A push of a tag that is at the head already lands nothing and is no error, so a replay after a crash between the push and the step record passes.
func (s *script) pushTag(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	var tag, head, label string

	err := unpack(b, args, kwargs, map[string]any{tagKeyword: &tag, headKeyword: &head, nameKeyword: &label})
	if err == nil {
		err = errors.Join(workflow.NotEmpty(tagKeyword, tag), workflow.FullCommitID(headKeyword, head))
	}

	if err != nil {
		return nil, err
	}

	return s.durable(pushTagKind, label, func(ctx context.Context, _ string) (stepResult, error) {
		return stepResult{Outputs: pushTagOutputs(tag, head)}, s.writes().PushTag(ctx, s.in.Project, s.in.Item, tag, head)
	})
}
