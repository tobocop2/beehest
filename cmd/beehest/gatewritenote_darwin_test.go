package main

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/check/shell"
)

func TestSandboxRead_APathBelowAGateAllowWriteFolderInAnotherSpellingStopsEachStep(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ folder, read, write string }{
		"another Unicode form":        {"caf\u00e9/plain", "caf\u00e9/plain", "cafe\u0301"},
		"a letter with two forms":     {"store/plain", "\u017ftore/plain", "store"},
		"another case":                {"store/plain", "STORE/plain", "store"},
		"a second path of the folder": {"store/plain", "/System/Volumes/Data", "store"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newSandboxRig(t)
			folder := r.folder(t, tc.folder)
			read := filepath.Join(r.home, tc.read)

			if filepath.IsAbs(tc.read) {
				read = filepath.Join(tc.read, shell.RealPath(folder))
			}

			r.both(read, []string{filepath.Join(r.home, tc.write)}, nil)

			assert.DirExists(t, read)
			r.assertRefused(t, "The project lists the sandbox_read path "+read+", which lies below the gate_allow_write path ")
		})
	}
}
