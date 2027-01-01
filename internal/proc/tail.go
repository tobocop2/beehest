package proc

import (
	"bytes"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

// droppedStart is the line that stands for the start of an output that is longer than the limit.
const droppedStart = "[the start of the output is dropped: it is longer than the limit]"

// Tail is a writer that keeps the last limit bytes written to it. It holds at most twice the limit, so an endless output stays bounded.
// Make one with NewTail; a Tail from the zero value keeps nothing.
type Tail struct {
	data  []byte
	limit int
	cut   bool
}

// NewTail returns a Tail that keeps the last limit bytes.
func NewTail(limit int) *Tail {
	return &Tail{limit: limit}
}

// Write adds p to the tail and always accepts all of it.
func (t *Tail) Write(p []byte) (int, error) {
	t.data = append(t.data, p...)

	if len(t.data) > 2*t.limit {
		t.data = append(t.data[:0], t.data[len(t.data)-t.limit:]...)
		t.cut = true
	}

	return len(p), nil
}

// Cut reports whether more than limit bytes were written, so Text and WholeLines do not give all of them.
func (t *Tail) Cut() bool {
	return t.cut || len(t.data) > t.limit
}

// Text returns the last limit bytes, without a cut character at the start.
func (t *Tail) Text() string {
	data := t.data[max(len(t.data)-t.limit, 0):]

	return strings.ToValidUTF8(string(data), "")
}

// MarkedText returns Text, after a line that stands for what is dropped when the output is longer than the limit.
// The text then starts with no part of a token, as model.KeptEnd gives it: a half of a secret has no known shape.
func (t *Tail) MarkedText() string {
	switch {
	case !t.Cut():
		return string(t.data)
	case len(t.data) > t.limit:
		return droppedStart + "\n" + model.KeptEnd(string(t.data), t.limit)
	}

	// An earlier write dropped the byte before the text, so the first word can be a part of one.
	return droppedStart + "\n" + model.AfterToken(t.Text())
}

// WholeLines returns the last limit bytes, or the whole output when it is not longer. A line of its own stands for what is dropped, also for the line that the limit cuts:
// a part of a secret at the cut has no redactor that knows it.
func (t *Tail) WholeLines() string {
	if !t.Cut() {
		return string(t.data)
	}

	_, whole, _ := bytes.Cut(t.data[len(t.data)-t.limit:], []byte("\n"))

	return droppedStart + "\n" + string(whole)
}
