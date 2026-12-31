package examples_test

import (
	"log"
	"os"
	"path/filepath"
	"testing"
)

// TestMain runs the tests in the folder of the examples.
func TestMain(m *testing.M) {
	if err := os.Chdir(filepath.Join("..", "examples")); err != nil {
		log.Fatal(err)
	}

	m.Run()
}
