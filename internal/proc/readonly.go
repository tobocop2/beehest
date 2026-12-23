package proc

import "context"

// readOnlyContext is the context key of the mark that WithReadOnly sets.
type readOnlyContext struct{}

// WithReadOnly returns a context that says that the call it is given to only reads, so a runner can make the call again. Give it to that one call only.
func WithReadOnly(ctx context.Context) context.Context {
	return context.WithValue(ctx, readOnlyContext{}, true)
}

// ReadOnly reports whether WithReadOnly marked ctx.
func ReadOnly(ctx context.Context) bool {
	return ctx.Value(readOnlyContext{}) != nil
}
