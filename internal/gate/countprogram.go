package gate

import (
	_ "embed"
	"regexp"
)

//go:embed junitcount.awk
var junitCount string

// countProgramVar is the shell variable of the job that holds the program that counts the reports.
const countProgramVar = "bhawk"

// awkComment matches a line of the program that is only a comment.
var awkComment = regexp.MustCompile(`(?m)^#.*\n`)

// countProgram is the program that counts the reports, as the job text holds it.
func countProgram() string {
	return awkComment.ReplaceAllString(junitCount, "")
}
