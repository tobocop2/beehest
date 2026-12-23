package flow

import (
	"context"
	"errors"
	"fmt"

	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/model"
	trackerstore "github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/workflow"
)

// writer changes the items of the tracker of a project. Each method is the method of store.Writer with the project in front.
// The tracker adapter must make Create and Comment safe to repeat for one key. A step runs at least once, so a crash between the write and the step record runs the call again.
type writer interface {
	Create(ctx context.Context, project, key string, item trackerstore.NewItem) (id string, created bool, err error)
	SetStatus(ctx context.Context, project, id string, status trackerstore.Status) error
	Comment(ctx context.Context, project, id, key, text string) error
}

// The keywords that the item and pull request writes share.
const (
	assigneeKeyword = "assignee"
	textKeyword     = "text"
	keyKeyword      = "key"
	eventKeyword    = "event"
	parentKeyword   = "parent"
	threadKeyword   = "thread"

	expectTitleKeyword = "expect_title"
	expectBodyKeyword  = "expect_body"
)

var errNoWriter = errors.New("this build cannot write to a tracker. Use a build that sets a tracker writer")

// scoped joins the key of a file to the run id, so two runs never share a key. The run id is the id of the DBOS workflow, which a replay keeps.
func (s *script) scoped(key string) string { return workflowID(s.ctx) + ":" + key }

// create files the item of an item_create call. Without shared, the key is joined to the run id.
// With shared, the key is used as it is, and the call holds the lock of the key in the state folder around the lookup and the create of the tracker,
// so two runs of this engine at the same time file one item. Writers on another host, or with another state folder, do not take this lock.
func (s *script) create(ctx context.Context, key string, shared bool, item trackerstore.NewItem) (id string, created bool, err error) {
	if !shared {
		return s.writes().Create(ctx, s.in.Project, s.scoped(key), item)
	}

	unlock, err := trackerstore.LockKey(ctx, s.e.dir, s.in.Project+"\n"+key)
	if err != nil {
		return "", false, err
	}

	defer func() { err = errors.Join(err, unlock()) }()

	return s.writes().Create(ctx, s.in.Project, key, item)
}

// check returns the first problem of a write call before the step starts: an empty argument, a status that is not known, or a build with no writer.
func (s *script) check(problems ...error) error {
	if s.e.deps.Writer == nil {
		problems = append(problems, errNoWriter)
	}

	return errors.Join(problems...)
}

// checkSeverity refuses a severity that is not one label of P0 to P3. An empty severity files the item with none.
func checkSeverity(severity string) error {
	if severity == "" {
		return nil
	}

	if _, err := model.ParseSeverity(severity); err != nil {
		return fmt.Errorf("severity: %w", err)
	}

	return nil
}

// write records one call of a write builtin as a step. fn returns the outputs of the call.
func (s *script) write(builtin, label string, fn func(ctx context.Context) (map[string]any, error)) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	return s.durable(builtin, label, func(ctx context.Context, _ string) (stepResult, error) {
		outputs, err := fn(ctx)

		return stepResult{Outputs: outputs}, err
	})
}

// createCall holds the arguments of an item_create call. With returns, the step records the cause of a refused write, and refused is the text that forbid_text refuses.
type createCall struct {
	key, label      string
	item            trackerstore.NewItem
	shared, returns bool
	refused         error
}

// createCallOf unpacks and checks the arguments of the item_create builtin.
func (s *script) createCallOf(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (createCall, error) {
	call, failure := createCall{}, string(workflow.FailureRaise)

	rules, err := unpackPosting(b, args, kwargs, map[string]any{
		titleKeyword: &call.item.Title, keyKeyword: &call.key, bodyKeyword: &call.item.Body, parentKeyword: &call.item.Parent, assigneeKeyword: &call.item.Assignee,
		severityField: &call.item.Severity, "operator": &call.item.Operator, "shared": &call.shared, failureKeyword: &failure, nameKeyword: &call.label,
	})
	if err != nil {
		return createCall{}, err
	}

	call.returns = failure == string(workflow.FailureReturn)
	call.refused = rules.refuse(postedText{titleKeyword, call.item.Title}, postedText{bodyKeyword, call.item.Body})

	problems := []error{workflow.NotEmpty("title", call.item.Title), workflow.NotEmpty(keyKeyword, call.key), checkSeverity(call.item.Severity)}
	if !call.returns {
		problems = append(problems, call.refused)
	}

	return call, s.check(problems...)
}

// itemCreate files an item in the tracker of the project. The key makes the call safe to repeat: the same key gives the same item and created = False.
// The engine joins the key to the run id. With shared = True it does not, so every run of this engine that gives the same key gets the same item (see create).
// With failure "return" the cause of a refused write is the field error, a text that forbid_text refuses included. A call with a bad argument is an error in both modes.
func (s *script) itemCreate(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	call, err := s.createCallOf(b, args, kwargs)
	if err != nil {
		return nil, err
	}

	return s.durableWith("item_create", call.label, createZeros(), func(ctx context.Context, _ string) (stepResult, error) {
		return s.createItem(ctx, call)
	})
}

// createItem files the item of the call, and with returns it gives the cause of a refusal as the output error.
func (s *script) createItem(ctx context.Context, call createCall) (stepResult, error) {
	if call.refused != nil {
		return stepResult{Outputs: createOutputs("", false, call.refused.Error())}, nil
	}

	id, created, err := s.create(ctx, call.key, call.shared, call.item)
	if err != nil && call.returns {
		return stepResult{Outputs: createOutputs("", false, s.e.redact(err.Error()))}, nil
	}

	return stepResult{Outputs: createOutputs(id, created, "")}, err
}

// itemStatus sets the status of an item to open, closed or hold. The same status again changes nothing.
func (s *script) itemStatus(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	var id, text, label string

	if err := unpack(b, args, kwargs, map[string]any{
		"id": &id, statusKeyword: &text, nameKeyword: &label,
	}); err != nil {
		return nil, err
	}

	status, parseErr := trackerstore.ParseStatus(text)
	if err := s.check(workflow.NotEmpty("id", id), parseErr); err != nil {
		return nil, err
	}

	return s.write("item_status", label, func(ctx context.Context) (map[string]any, error) {
		return statusOutputs(id, string(status)), s.writes().SetStatus(ctx, s.in.Project, id, status)
	})
}

// itemComment adds a comment to an item. The key makes the call safe to repeat: the same key on the same item adds one comment.
func (s *script) itemComment(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	var id, text, key, label string

	rules, err := unpackPosting(b, args, kwargs, map[string]any{
		"id": &id, textKeyword: &text, keyKeyword: &key, nameKeyword: &label,
	})
	if err != nil {
		return nil, err
	}

	if err = s.check(workflow.NotEmpty("id", id), workflow.NotEmpty(textKeyword, text), workflow.NotEmpty(keyKeyword, key), rules.refuse(postedText{textKeyword, text})); err != nil {
		return nil, err
	}

	return s.write("item_comment", label, func(ctx context.Context) (map[string]any, error) {
		return commentOutputs(id), s.writes().ItemComment(ctx, s.in.Project, id, s.scoped(key), text)
	})
}
