package flow

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/workflow"
)

// ofKeyword is the keyword of item_read that names the item to read: the item of the run or its parent.
const ofKeyword = "of"

// errNoReader is the refusal of an item_read call on a build with no reader. It offers the trackers that the build says can read.
func errNoReader(trackers []string) error {
	return &absentError{
		message: fmt.Sprintf("this tracker cannot read the comments or the parent of an item. Use the %s tracker, or remove the item_read call", workflow.QuotedNames(trackers)),
		step:    "read the comments and the parent of an item",
	}
}

// itemRead reads the fields, the comments and the parent of the item of the run, or of its parent when of = "parent".
// The read is a recorded step, so a replay reads the answer of the first start and not the tracker again. The fields are the ones that the tracker declares for an item.
// An item with no parent gives found = False and empty values when of = "parent".
// The title and the body of an item that another account wrote, and the text of a comment that another account wrote, are empty unless the run may hold foreign text. Each has foreign set.
func (s *script) itemRead(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	of, label := "self", ""

	if err := unpack(b, args, kwargs, map[string]any{ofKeyword: &of, nameKeyword: &label}); err != nil {
		return nil, err
	}

	if !slices.Contains(workflow.ItemTargets(), of) {
		return nil, fmt.Errorf("`%s` is %q. Use one of: %s", ofKeyword, of, strings.Join(workflow.ItemTargets(), ", "))
	}

	if s.e.deps.Reader == nil {
		return nil, errNoReader(s.e.deps.ReaderTrackers)
	}

	return s.durable("item_read", label, func(ctx context.Context, _ string) (stepResult, error) {
		outputs, err := s.readItem(ctx, of)

		return stepResult{Outputs: outputs}, err
	})
}

// readItem reads the item that of names. The item of the run is read through the same path as the fields of main.
func (s *script) readItem(ctx context.Context, of string) (map[string]any, error) {
	id := s.in.Item

	// A round item has no tracker issue, so it has no fields, no comments and no parent to find.
	if model.IsRoundItem(id) {
		return readOutputs(nil, false), nil
	}

	if of == "parent" {
		parent, err := s.e.deps.Reader.Parent(ctx, s.in.Project, id)
		if err != nil || parent == "" {
			return readOutputs(nil, false), err
		}

		id = parent
	}

	return s.readFound(ctx, id)
}

// itemView is the item that item_read found: its fields, its comments, its parent, and whether another account wrote the item.
type itemView struct {
	id       string
	fields   map[string]string
	comments []model.ItemComment
	parent   string
	foreign  bool
}

// foreignRows says whether another account wrote the item or one of its comments.
func (v *itemView) foreignRows() bool {
	return v.foreign || slices.ContainsFunc(v.comments, func(c model.ItemComment) bool { return c.Association.Foreign() })
}

// readFound reads the item id, then withholds the text that another account wrote unless the run may hold foreign text.
func (s *script) readFound(ctx context.Context, id string) (map[string]any, error) {
	view, err := s.readView(ctx, id)
	if err != nil {
		return nil, err
	}

	view.foreign = s.authorIsForeign(ctx, id)

	return readOutputs(view, s.e.withholdForeign(ctx, s.in, view.foreignRows())), nil
}

// readView reads the fields, the comments and the parent of the item id.
func (s *script) readView(ctx context.Context, id string) (*itemView, error) {
	fields, err := s.e.deps.Items.Fields(ctx, s.in.Project, id)
	if err != nil {
		return nil, fmt.Errorf("read the fields of item %s: %w", id, err)
	}

	comments, err := s.e.deps.Reader.Comments(ctx, s.in.Project, id)
	if err != nil {
		return nil, fmt.Errorf("read the comments of item %s: %w", id, err)
	}

	above, err := s.parentOf(ctx, id)
	if err != nil {
		return nil, err
	}

	return &itemView{id: id, fields: fields, comments: comments, parent: above}, nil
}

// parentOf reads the parent of the item id. A tracker with no parent link has no parent for any item: the read gives an empty parent, and only of = "parent" refuses.
func (s *script) parentOf(ctx context.Context, id string) (string, error) {
	above, err := s.e.deps.Reader.Parent(ctx, s.in.Project, id)
	if errors.Is(err, model.ErrNoParentRead) {
		return "", nil
	}

	if err != nil {
		return "", fmt.Errorf("read the parent of item %s: %w", id, err)
	}

	return above, nil
}

// authorIsForeign says whether another account wrote the issue of the item. A read of the author that fails counts as foreign and does not fail the read.
func (s *script) authorIsForeign(ctx context.Context, id string) bool {
	issue, err := s.e.issueAuthor(ctx, s.in.Project, id)
	_, foreign := foreignPart(model.Origin{Issue: issue}, err)

	return foreign
}

// readComment is one comment in the result of item_read. Text is empty when the comment is withheld. Engine is true for a comment that beehest wrote.
type readComment struct {
	Text    string `json:"text"`
	Foreign bool   `json:"foreign"`
	Engine  bool   `json:"engine"`
}

// readOutputs makes the outputs of item_read. A nil view is an item that was not found. A list or a dict that is nil becomes an empty one, so a workflow file never meets None.
// When withhold is true, the title and the body of a foreign item and the text of each foreign comment are empty.
func readOutputs(view *itemView, withhold bool) map[string]any {
	if view == nil {
		view = &itemView{}
	}

	fields := maps.Clone(view.fields)
	if fields == nil {
		fields = map[string]string{}
	}

	if view.foreign && withhold {
		fields[titleKeyword], fields[bodyKeyword] = "", ""
	}

	return map[string]any{foundField: view.id != "", "id": view.id, "fields": fields, "comments": readComments(view.comments, withhold), "parent": view.parent, "foreign": view.foreign}
}

// readComments makes the rows of the comments, in the order of the tracker. A foreign comment has no text when withhold is true.
func readComments(comments []model.ItemComment, withhold bool) []readComment {
	rows := make([]readComment, len(comments))

	for i, comment := range comments {
		foreign := comment.Association.Foreign()
		rows[i] = readComment{Text: unlessWithheld(comment.Text, foreign && withhold), Foreign: foreign, Engine: comment.Engine}
	}

	return rows
}
