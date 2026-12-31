package gitreads

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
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

	cmd := exec.Command(program, "-p") //nolint:gosec,noctx // the program is resolved from the PATH before the call, and the timer ends it
	cmd.Env = environ
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = limit

	out, err := outputWithinLimit(cmd, limit)
	folder := strings.TrimSpace(string(out))

	if info, statErr := os.Stat(folder); err != nil || statErr != nil || !info.IsDir() || !filepath.IsAbs(folder) {
		return ""
	}

	return folder
}

// outputWithinLimit runs cmd, kills it when it outlasts limit, and returns its standard output.
func outputWithinLimit(cmd *exec.Cmd, limit time.Duration) ([]byte, error) {
	var out bytes.Buffer

	cmd.Stdout = &out

	if err := cmd.Start(); err != nil {
		return nil, err
	}

	// The timer is armed after Start has set the process, so the kill reads no field that the start still writes.
	timer := time.AfterFunc(limit, func() { _ = cmd.Process.Kill() }) //nolint:errcheck // a process that ended already needs no kill
	defer timer.Stop()

	err := cmd.Wait()

	return out.Bytes(), err
}
