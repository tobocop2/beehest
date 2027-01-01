package localmodelcli_test

import (
	"log"
	"path/filepath"
	"testing"

	"github.com/tobocop2/beehest/exampletest/workdir"
)

// TestMain runs the tests in the example folder that they check.
func TestMain(m *testing.M) {
	if err := workdir.Enter(filepath.Join("..", "..", "examples", "local-model-cli")); err != nil {
		log.Fatal(err)
	}

	m.Run()
}
