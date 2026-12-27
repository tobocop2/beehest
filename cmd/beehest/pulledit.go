package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// errTextMoved is the error of an edit whose expected text is not the text on the pull request.
var errTextMoved = errors.New("the text changed since the workflow read it")

// Edit replaces the title and the body of the open pull request of the item with the text of the call. A merged or closed pull request is not edited.
// It reads each part that the call gives and refuses the whole call, before any write, when a part has a text that is neither the expected text nor the new text.
// It then writes the body and the title, each only when its text differs. The writes refuse a pull request of another author, so the old text is in the result only after that check passed.
// The read and the write are two calls to the forge, so a change in between is not seen.
// When a write fails after another write went through, the result still shows the write that went through with its old text, next to the error.
// When the call wrote nothing because a text moved or a write failed, the result shows the texts on a pull request of the owner next to the error, so the caller knows what stands there. On any other pull request the result is empty.
func (p pulls) Edit(ctx context.Context, project, item string, req flow.EditRequest) (flow.EditResult, error) {
	built, err := p.forgeOf(project)
	if err != nil {
		return flow.EditResult{}, err
	}

	number, err := openPull(ctx, built, item)
	if err != nil {
		return flow.EditResult{}, err
	}

	return editNumber(ctx, built, number, newEditParts(built, req))
}

// editNumber reads and writes the parts of the pull request with the number, and gives the result that Edit describes.
func editNumber(ctx context.Context, built opened, number int, parts editParts) (flow.EditResult, error) {
	if err := parts.look(ctx, number); err != nil {
		return flow.EditResult{}, err
	}

	err := parts.put(ctx, number)
	if err != nil && !parts.wrote() && !shown(ctx, built, number, err) {
		return flow.EditResult{}, err
	}

	return parts.result(number), err
}

// shown is true when the result of a call that wrote nothing may hold the texts that it read: no author check refused the pull request, and the owner wrote it. A failed read of the author shows nothing.
func shown(ctx context.Context, built opened, number int, cause error) bool {
	var refused *model.NotAuthorError
	if errors.As(cause, &refused) {
		return false
	}

	author, err := built.Association(ctx, number)

	return err == nil && !author.Foreign()
}

// bodyPart is the name of the body in the errors of an edit.
const bodyPart = "body"

// newEditParts builds the two parts of a call with the reads and the writes of the forge.
func newEditParts(built opened, req flow.EditRequest) editParts {
	return editParts{
		body:  &editPart{name: bodyPart, want: req.Body, expect: req.ExpectBody, read: built.PRBody, write: built.SetBody},
		title: &editPart{name: "title", want: req.Title, expect: req.ExpectTitle, read: built.Title, write: built.SetTitle},
	}
}

// openPull is the number of the open pull request of the item. An item with no open pull request is an error that matches forge.ErrNoPull.
func openPull(ctx context.Context, built opened, item string) (int, error) {
	rows, err := itemPulls(ctx, built, item)
	if err != nil {
		return 0, err
	}

	number, err := numberIn(rows, item, "open")
	if err != nil {
		return 0, err
	}

	if number == 0 {
		return 0, fmt.Errorf("%w: item %s has no open pull request", forge.ErrNoPull, item)
	}

	return number, nil
}

// editParts is the two texts of a pull request that pr_edit may replace.
type editParts struct{ body, title *editPart }

// look reads both parts, so a refusal of one of them can still show both texts.
func (e editParts) look(ctx context.Context, number int) error {
	return errors.Join(e.body.look(ctx, number), e.title.look(ctx, number))
}

// put refuses the call if one text moved, and only then writes the body and the title.
func (e editParts) put(ctx context.Context, number int) error {
	if err := errors.Join(e.body.moved(number), e.title.moved(number)); err != nil {
		return err
	}

	if err := e.body.put(ctx, number); err != nil {
		return err
	}

	return e.title.put(ctx, number)
}

// wrote is true when a part was written, so a call that failed later still changed the pull request.
func (e editParts) wrote() bool { return e.body.wrote || e.title.wrote }

// result is the answer of the call after run. After a failed write it holds the writes that went through, with their old text.
func (e editParts) result(number int) flow.EditResult {
	return flow.EditResult{
		Number: number, Changed: e.wrote(), Title: e.title.after(), Body: e.body.after(), OldTitle: e.title.before(), OldBody: e.body.before(),
	}
}

// editPart is one text of a pull request that pr_edit may replace. A part with an empty want is left alone and never read.
type editPart struct {
	name, want, expect, current string
	read                        func(context.Context, int) (string, error)
	write                       func(context.Context, int, string) error
	wrote                       bool
}

// look reads the current text of a part that the call gives.
func (e *editPart) look(ctx context.Context, number int) error {
	if e.want == "" {
		return nil
	}

	current, err := e.read(ctx, number)
	if err != nil {
		return fmt.Errorf("read the %s of pull request %d: %w", e.name, number, err)
	}

	e.current = current

	return nil
}

// moved refuses a text that is neither the expected text nor the new text, when the call expects one.
func (e *editPart) moved(number int) error {
	if e.want != "" && e.expect != "" && !flow.SameText(e.current, e.want) && !e.expected() {
		return fmt.Errorf("%w: the %s of pull request %d is not the text that the call expects", errTextMoved, e.name, number)
	}

	return nil
}

// expected is true when the pull request has the text that the call expects. A run that v0.1.0-alpha.11 started can expect a body with one more line break at its end, because that build recorded the body of GitHub so.
func (e *editPart) expected() bool {
	return flow.SameText(e.current, e.expect) || e.name == bodyPart && flow.SameText(e.current+"\n", e.expect)
}

// put writes the new text unless the pull request has it already. The text is written as given.
func (e *editPart) put(ctx context.Context, number int) error {
	if e.want == "" || flow.SameText(e.current, e.want) {
		return nil
	}

	if err := e.write(ctx, number, e.want); err != nil {
		return err
	}

	e.wrote = true

	return nil
}

// after is the text of the part on the pull request after the call. It is empty for a part that the call left alone.
func (e *editPart) after() string {
	if e.wrote {
		return e.want
	}

	return e.current
}

// before is the text that this call replaced. It is empty for a part that this call did not write.
func (e *editPart) before() string {
	if e.wrote {
		return e.current
	}

	return ""
}
