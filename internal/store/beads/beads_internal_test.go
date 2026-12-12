package beads

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReadableID_RefusesWhatIsMissing(t *testing.T) {
	t.Parallel()

	id, err := readableID("i")
	require.NoError(t, err)
	require.Equal(t, "i", id)

	_, err = readableID("")
	require.ErrorContains(t, err, "no readable id")
}

func TestClaims_TheRowTokenOfEachItemIsTheTokenOfTheOlderEngine(t *testing.T) {
	t.Parallel()

	tests := map[string]string{"12": "gh", "0412": "gh", "p-9": "bd", "bd-x7": "bd", "PROJ-123": "bd", "round/main": "round", "round/integration/s1": "round"}
	for item, want := range tests {
		require.Equal(t, want, rowToken(item), item)
	}
}
