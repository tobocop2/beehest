package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
)

// errTextMoved is the error of an edit whose expected text is not the text on the pull request.
var errTextMoved = errors.New("the text changed since the workflow read it")

// Edit replaces the title and the body of the open pull request of the item with the text of the call. A merged or closed pull request is not edited.
// It reads each part that the call gives and refuses the whole call, before any write, when a part has a text that is neither the expected text nor the new text.
// It then writes the body and the title, each only when its text differs. The writes refuse a pull request of another author, so the old text is in the result only after that check passed.
// The read and the write are two calls to the forge, so a change in between is not seen.
// When a write fails after another write went through, the result still shows the write that went through with its old text, next to the error.
func (p pulls) Edit(ctx context.Context, project, item string, req flow.EditRequest) (flow.EditResult, error) {
	built, err := p.forgeOf(project)
	if err != nil {
		return flow.EditResult{}, err
	}

	number, err := openPull(ctx, built, item)
	if err != nil {
		return flow.EditResult{}, err
	}

	parts := newEditParts(built, req)

	err = parts.run(ctx, number)
	if err != nil && !parts.wrote() {
		return flow.EditResult{}, err
	}

	return parts.result(number), err
}

// newEditParts builds the two parts of a call with the reads and the writes of the forge.
func newEditParts(built opened, req flow.EditRequest) editParts {
	return editParts{
		body:  &editPart{name: "body", want: req.Body, expect: req.ExpectBody, read: built.PRBody, write: built.SetBody},
		title: &editPart{name: "title", want: req.Title, expect: req.ExpectTitle, read: built.Title, write: built.SetTitle},
	}
}

// openPull is the number of the open pull request of the item. An item with no open pull request is an error that matches forge.ErrNoPull.
func openPull(ctx context.Context, built opened, item string) (int, error) {
	number, err := listed(ctx, built, item, "open")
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

// run reads both parts and refuses the call if one text moved, and only then writes the body and the title.
func (e editParts) run(ctx context.Context, number int) error {
	parts := []*editPart{e.body, e.title}

	for _, part := range parts {
		if err := part.look(ctx, number); err != nil {
			return err
		}
	}

	for _, part := range parts {
		if err := part.put(ctx, number); err != nil {
			return err
		}
	}

	return nil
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

// look reads the current text. It refuses a text that is neither the expected text nor the new text, when the call expects one.
func (e *editPart) look(ctx context.Context, number int) error {
	if e.want == "" {
		return nil
	}

	current, err := e.read(ctx, number)
	if err != nil {
		return fmt.Errorf("read the %s of pull request %d: %w", e.name, number, err)
	}

	e.current = current
	if e.expect != "" && !sameText(current, e.want) && !sameText(current, e.expect) {
		return fmt.Errorf("%w: the %s of pull request %d is not the text that the call expects", errTextMoved, e.name, number)
	}

	return nil
}

// put writes the new text unless the pull request has it already. The text is written as given.
func (e *editPart) put(ctx context.Context, number int) error {
	if e.want == "" || sameText(e.current, e.want) {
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

// sameText compares two texts with a line ending of CRLF read as LF, because the web editor of a forge can give a body with CRLF.
func sameText(a, b string) bool {
	return strings.ReplaceAll(a, "\r\n", "\n") == strings.ReplaceAll(b, "\r\n", "\n")
}
