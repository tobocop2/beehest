package host_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/host"
)

func TestCleanWorkRoot_AcceptsTheCleanFormsAndRefusesEveryOtherSpelling(t *testing.T) {
	t.Parallel()

	for root, want := range map[string]bool{
		"":               true,
		"~/":             true,
		"~/work":         true,
		"~/a/b":          true,
		"/":              true,
		"/home/ci/work":  true,
		"/a/../work":     false,
		"/a//work":       false,
		"/a/work/":       false,
		"/a/./work":      false,
		"~/gone/../work": false,
		"~/./work":       false,
		"~/.":            false,
		"~/..":           false,
		"~/work/":        false,
		"~//work":        false,
		"~/a//b":         false,
		"/a/work/.":      false,
		"/a/work/..":     false,
		"~/a/./b":        false,
	} {
		assert.Equal(t, want, host.CleanWorkRoot(root), "root %q", root)
	}
}
