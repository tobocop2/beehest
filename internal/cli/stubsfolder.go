package cli

import (
	"fmt"
	"io"
	"path/filepath"

	"github.com/tobocop2/beehest/internal/step"
	"github.com/tobocop2/beehest/internal/stubgen"
)

// refreshStubs brings the stubs folder of the config folder up to date before an engine starts. A failure prints one line to stderr and never stops the engine.
func refreshStubs(stderr io.Writer, modules []step.Module, configDir string) {
	folder := filepath.Join(configDir, stubgen.FolderName)

	if _, err := stubgen.Sync(folder, modules); err != nil {
		// A failed write to stderr has no recovery.
		_, _ = fmt.Fprintf(stderr, "%s: the editor stubs in %s are not refreshed: %v\n", commandName, folder, err)
	}
}
