package proc

import "context"

// keptEndContext is the context key of the size that WithKeptEnd sets.
type keptEndContext struct{}

// WithKeptEnd returns a context that says that the caller reads only the end of each output of the call it is given to. A longer output keeps
// its last limit bytes, also a part of a line but no part of a token, after a line that says that the start is dropped. The call then does not fail for the length.
func WithKeptEnd(ctx context.Context, limit int) context.Context {
	return context.WithValue(ctx, keptEndContext{}, limit)
}
