package proc

import (
	"bytes"
	"io"
)

// stream is one output stream of a command: the writer that the command gets, and the text that the result holds of it.
type stream struct {
	to   io.Writer
	text func() string
}

// keeping returns a new output stream that holds what the result keeps of it.
func (r ExecRunner) keeping() stream {
	if r.KeepEnd > 0 {
		tail := NewTail(r.KeepEnd)

		return stream{to: tail, text: tail.WholeLines}
	}

	buffer := &bytes.Buffer{}
	if r.KeepBytes > 0 {
		return stream{to: &head{into: buffer, left: r.KeepBytes}, text: buffer.String}
	}

	return stream{to: buffer, text: buffer.String}
}
