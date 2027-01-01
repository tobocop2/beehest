package examples_test

import (
	"log"
	"path/filepath"
	"testing"

	"github.com/tobocop2/beehest/exampletest/workdir"
)

// TestMain runs the tests in the folder of the examples.
func TestMain(m *testing.M) {
	if err := workdir.Enter(filepath.Join("..", "examples")); err != nil {
		log.Fatal(err)
	}

	m.Run()
}
