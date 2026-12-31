package localmodelcli_test

import (
	"log"
	"os"
	"path/filepath"
	"testing"
)

// TestMain runs the tests in the example folder that they check.
func TestMain(m *testing.M) {
	if err := os.Chdir(filepath.Join("..", "..", "examples", "local-model-cli")); err != nil {
		log.Fatal(err)
	}

	m.Run()
}
