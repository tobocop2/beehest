package proc

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"

	"github.com/tobocop2/beehest/internal/model"
)

// stream is one output stream of a command: the writer that the command gets, and the text that the result holds of it.
type stream struct {
	to   io.Writer
	text func() string
	// tooLong reports whether the stream lost output that the caller asked to have whole.
	tooLong func() bool
}

// keeping returns a new output stream that holds what the result keeps of it. No stream holds more than a limit, so an endless output stays bounded.
func (r ExecRunner) keeping(ctx context.Context) stream {
	if limit, ok := ctx.Value(keptEndContext{}).(int); ok {
		return markedEnd(limit)
	}

	if r.KeepEnd > 0 {
		tail := NewTail(r.KeepEnd)

		return stream{to: tail, text: tail.WholeLines, tooLong: never}
	}

	if r.KeepBytes > 0 {
		buffer := &bytes.Buffer{}

		return stream{to: &head{into: buffer, left: r.KeepBytes}, text: buffer.String, tooLong: never}
	}

	tail := NewTail(r.wholeLimit())

	return stream{to: tail, text: tail.WholeLines, tooLong: tail.Cut}
}

// markedEnd returns a stream that holds the end of an output, with a line that says when the start is dropped.
func markedEnd(limit int) stream {
	tail := NewTail(limit)

	return stream{to: tail, text: tail.MarkedText, tooLong: never}
}

func never() bool { return false }

// wholeLimit is the most that the result holds of a stream that the caller reads whole.
func (r ExecRunner) wholeLimit() int {
	return cmp.Or(r.Limit, model.OutputLimit)
}

// tooLongNote says that stdout was longer than the limit, after the note of the run when it has one.
func (r ExecRunner) tooLongNote(code int, note string) string {
	long := fmt.Sprintf("printed more than %d MiB on stdout and ended with exit code %d, so the output is not whole", r.wholeLimit()/model.MiB, code)
	if note == "" {
		return long
	}

	return note + "; " + long
}
