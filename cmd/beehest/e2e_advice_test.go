package main

import (
	"flag"
	"io"
	"regexp"
	"strings"

	"github.com/rogpeppe/go-internal/testscript"
)

// cmdAdvised is "advised [-after <text>] [-answer <text>] <item>": it runs each command that the error of the last command names, as written and in the order of the text.
// The commands come from the last line of stderr that names one. -after limits them to the text that follows it. -answer answers the question of the item before the advised run.
// Each command has to be accepted.
func cmdAdvised(ts *testscript.TestScript, _ bool, args []string) {
	flags := flag.NewFlagSet("advised", flag.ContinueOnError)
	flags.SetOutput(io.Discard)

	after := flags.String("after", "", "")
	answer := flags.String("answer", "", "")

	ts.Check(flags.Parse(args))

	if flags.NArg() != 1 {
		ts.Fatalf("usage: advised [-after <text>] [-answer <text>] <item>")
	}

	for _, words := range advisedCommands(ts, flags.Arg(0), *after) {
		if words[0] == "run" && *answer != "" {
			ts.Check(ts.Exec("beehestreal", "answer", flags.Arg(0), *answer))
		}

		ts.Logf("the advice: beehest %s", strings.Join(words, " "))
		ts.Check(ts.Exec("beehestreal", words...))
	}
}

// advisedCommands reads the commands that the last error names, each as the words that follow beehest.
func advisedCommands(ts *testscript.TestScript, item, after string) [][]string {
	// A stop text names the plain resume as the command that does not help, so it is no advice.
	said := strings.ReplaceAll(ts.ReadFile("stderr"), "plain beehest resume", "plain resume")
	named := regexp.MustCompile(`beehest (run|resume|cancel)(?: (` + regexp.QuoteMeta(item) + `|<item>|for the item))?((?: --[a-z-]+)*)`)
	advice := ""

	for line := range strings.Lines(said) {
		if named.MatchString(line) {
			advice = line
		}
	}

	if _, rest, found := strings.Cut(advice, after); found && after != "" {
		advice = rest
	}

	var commands [][]string

	for _, call := range named.FindAllStringSubmatch(advice, -1) {
		words := []string{call[1]}
		if call[2] != "" {
			words = append(words, item)
		}

		commands = append(commands, append(words, strings.Fields(call[3])...))
	}

	if len(commands) == 0 {
		ts.Fatalf("the error names no command: %s", said)
	}

	return commands
}
