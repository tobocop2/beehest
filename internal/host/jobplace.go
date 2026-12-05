package host

import "context"

// jobPlaceContext is the context key of the place of a job.
type jobPlaceContext struct{}

// WithPlace returns a context that carries the place in the queue of the call that waits for a host job. The disk guard of the host reads it when the wait begins. Zero means the place is not known.
func WithPlace(ctx context.Context, place uint) context.Context {
	return context.WithValue(ctx, jobPlaceContext{}, place)
}

// Place returns the place that WithPlace put in ctx, or zero when it holds none.
func Place(ctx context.Context) uint {
	// A context value is untyped, and a context with no place gives nil, which reads as zero.
	place, found := ctx.Value(jobPlaceContext{}).(uint)
	if !found {
		return 0
	}

	return place
}
