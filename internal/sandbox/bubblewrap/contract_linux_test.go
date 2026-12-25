package bubblewrap_test

import (
	"testing"

	"github.com/tobocop2/beehest/internal/sandbox/bubblewrap"
	"github.com/tobocop2/beehest/internal/sandbox/contract"
)

func TestContract_AFolderStaysInItsPlaceAndAPathStaysClosed(t *testing.T) {
	t.Parallel()

	if err := bubblewrap.New("/usr/bin").Check(); err != nil {
		t.Skipf("bubblewrap cannot run on this machine: %v", err)
	}

	contract.RunClosed(t, bubblewrap.New("/usr/bin"))
}
