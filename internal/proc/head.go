package proc

import "bytes"

// head is a writer that keeps the first left bytes written to it and accepts all of the rest.
type head struct {
	into *bytes.Buffer
	left int
}

// Write adds to the buffer what still fits of p.
func (h *head) Write(p []byte) (int, error) {
	kept := min(len(p), h.left)
	h.into.Write(p[:kept])
	h.left -= kept

	return len(p), nil
}
