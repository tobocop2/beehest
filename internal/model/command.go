package model

import "strings"

// CommandResult is what one call of an outside command (bd or gh) returned.
type CommandResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
	// SetupErr is set when the runner could not set up the call (a process cap that cannot be counted or set). The command did not start. It is never set from the output of the command.
	// It is also set when the scope of a command that ran could not be stopped after the command ended: the exit code is then the one of the command, and processes of the step can be alive.
	SetupErr error
	// TimedOut is set when the time limit of the runner killed the command. A command that exits 124 on its own does not set it.
	TimedOut bool
	// OutputOpen is set when the command ended with exit code 0 and another process kept its output open past the wait of the runner. The output can be incomplete.
	OutputOpen bool
}

// ExitTimedOut is the code that a runner gives a command that its own time limit killed. It is not an exit code of the command, so a command that exits 124
// on its own is a failure, and a command that the limit killed is unresolved. It is never the success code.
const ExitTimedOut = -2

// ExitOutputOpen is the code that the git runner gives a call whose output stayed open after git ended with exit code 0. It is not an exit code of git.
const ExitOutputOpen = -3

// ExitOutputTooLong is the code of a call whose stdout is longer than the limit of its runner, so the result does not hold all of it. It is not an exit code of the command.
const ExitOutputTooLong = -4

// ExitTooLongAtTimeLimit is ExitOutputTooLong for a sandboxed command call that also reached its time limit.
const ExitTooLongAtTimeLimit = -5

// OutputLimit is the most bytes of one output stream of a program that beehest holds in memory, for a caller that reads the whole output.
const OutputLimit = 16 * MiB

// GitOutputLimit is OutputLimit for a git call, whose lists of files and diffs grow with the repository.
const GitOutputLimit = 64 * MiB

// MiB is the unit of the output limits.
const MiB = 1 << 20

// SandboxFailed is the exit code of a command that the sandbox could not start. The command ran no code.
const SandboxFailed = 1

// ReportLimit is the most bytes of command output that beehest keeps. The tail of an output holds the findings.
const ReportLimit = 16 * 1024

// IsDigits reports whether text is a non-empty run of ASCII digits.
func IsDigits(text string) bool {
	if text == "" {
		return false
	}

	for _, r := range text {
		if r < '0' || r > '9' {
			return false
		}
	}

	return true
}

// IsRepoPart reports whether text is a run of letters, digits, dots, underscores and hyphens. It is not empty, ".", or "..".
func IsRepoPart(text string) bool {
	return text != "" && text != "." && text != ".." && strings.IndexFunc(text, notRepoRune) < 0
}

func notRepoRune(r rune) bool {
	return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '.' && r != '_' && r != '-'
}

// ExitDiskFull is the code of a gate command on this machine that has no result because the temporary folder is under the disk floor.
const ExitDiskFull = 1000

// TempExpr is the shell word for the temporary folder of a job: TMPDIR, or /tmp when it is empty or unset.
const TempExpr = `"${TMPDIR:-/tmp}"`
