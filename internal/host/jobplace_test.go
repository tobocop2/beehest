package host_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/host"
)

func TestPlace_ReturnsThePlaceThatWithPlacePutInTheContextAndZeroForAPlainContext(t *testing.T) {
	t.Parallel()

	assert.Zero(t, host.Place(t.Context()))
	assert.Equal(t, uint(4), host.Place(host.WithPlace(t.Context(), 4)))
}
