package gemini_test

import (
	"os"
	"testing"

	"github.com/tobocop2/beehest/internal/sandbox/landlock"
)

// TestMain also serves as the helper that Landlock starts inside the sandbox.
func TestMain(m *testing.M) {
	if code, helper := landlock.RunHelper(os.Args, os.Stderr); helper {
		os.Exit(code)
	}

	os.Exit(m.Run())
}
