package gitreads

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// developerLookup is the time that xcode-select has to name the developer folder.
const developerLookup = 10 * time.Second

// DeveloperFolder returns the developer folder that xcode-select names for environ, the environment of the engine, or "" when it names none that exists.
// DEVELOPER_DIR in environ wins, as xcode-select documents. The engine calls it once at start, before any head code runs.
func DeveloperFolder(environ []string) string {
	return developerFolderWithin(environ, developerLookup)
}

// developerFolderWithin is DeveloperFolder with a limit on the time that xcode-select runs.
func developerFolderWithin(environ []string, limit time.Duration) string {
	program, err := exec.LookPath("xcode-select")
	if err != nil {
		return ""
	}

	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()

	// The context kills xcode-select at the limit, and the engine start has no context of its own to inherit.
	cmd := exec.CommandContext(ctx, program, "-p") //nolint:gosec // the program is resolved from the PATH before the call
	cmd.Env = environ
	cmd.WaitDelay = limit

	out, err := cmd.Output()
	folder := strings.TrimSpace(string(out))

	if info, statErr := os.Stat(folder); err != nil || statErr != nil || !info.IsDir() || !filepath.IsAbs(folder) {
		return ""
	}

	return folder
}
