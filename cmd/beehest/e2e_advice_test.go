package main

import (
	"flag"
	"io"
	"strings"
	"testing"

	"github.com/rogpeppe/go-internal/testscript"
	"github.com/stretchr/testify/assert"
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

// commandEnd are the words that follow a command in the sentence of a hint and are no part of it.
var commandEnd = map[string]bool{"to": true, "again": true, "or": true, "and": true, "first": true}

// advisedCommands reads the commands that the last error names, each as the words that follow beehest.
func advisedCommands(ts *testscript.TestScript, item, after string) [][]string {
	// A stop text names the plain resume as the command that does not help, so it is no advice.
	said := strings.ReplaceAll(ts.ReadFile("stderr"), "plain beehest resume", "plain resume")
	advice := ""

	for line := range strings.Lines(said) {
		if len(saidCommands(line, item)) > 0 {
			advice = line
		}
	}

	if _, rest, found := strings.Cut(advice, after); found && after != "" {
		advice = rest
	}

	commands := saidCommands(advice, item)
	if len(commands) == 0 {
		ts.Fatalf("the error names no command: %s", said)
	}

	return commands
}

// saidCommands returns each command that the text names, as the words that follow beehest. A command ends at a punctuation mark or at a word of commandEnd,
// so each word of it is run as written: a wrong item, a wrong word after the item and a command that beehest does not have all make the run fail.
// The placeholders "<item>" and "for the item" stand for item.
func saidCommands(text, item string) [][]string {
	text = strings.ReplaceAll(text, "for the item", item)
	text = strings.ReplaceAll(text, "<item>", item)

	var commands [][]string

	parts := strings.Split(text, "beehest ")
	for _, part := range parts[1:] {
		var words []string

		for _, word := range strings.Fields(part) {
			bare := strings.TrimRight(word, ".,;:)\"'")
			if commandEnd[bare] {
				break
			}

			words = append(words, bare)

			if bare != word {
				break
			}
		}

		if len(words) > 0 {
			commands = append(commands, words)
		}
	}

	return commands
}

func TestSaidCommands_ReadsEachWordOfEachCommand(t *testing.T) {
	t.Parallel()

	for said, want := range map[string][][]string{
		"Run beehest run day-3 shop to start again":                  {{"run", "day-3", "shop"}},
		"Run beehest run day-3x to start again":                      {{"run", "day-3x"}},
		"Run beehest run day-3 now please.":                          {{"run", "day-3", "now", "please"}},
		"run beehest redo day-3, then beehest run day-3.":            {{"redo", "day-3"}, {"run", "day-3"}},
		"Run beehest resume day-3 --on-this-build to continue it":    {{"resume", "day-3", "--on-this-build"}},
		"run beehest resume <item>, then beehest cancel for the item": {{"resume", "day-3"}, {"cancel", "day-3"}},
	} {
		assert.Equal(t, want, saidCommands(said, "day-3"), said)
	}
}
