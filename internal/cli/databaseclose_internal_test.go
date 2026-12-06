package cli

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestCloseWithin_ReturnsWhenTheCloseEndsAndAfterTheWaitWhenItDoesNot(t *testing.T) {
	t.Parallel()

	closed := false

	closeWithin(time.Minute, func() { closed = true })
	assert.True(t, closed, "a close that ends returns at once")

	release := make(chan struct{})
	t.Cleanup(func() { close(release) })

	start := time.Now()

	closeWithin(50*time.Millisecond, func() { <-release })
	assert.Less(t, time.Since(start), 5*time.Second, "a close that hangs ends after the wait")
}
