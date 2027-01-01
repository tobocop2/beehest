package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/spf13/cobra"
	"golang.org/x/sys/unix"

	"github.com/tobocop2/beehest/internal/flow"
)

// follow prints the agent output of the run that the command names, as it arrives. On a terminal it sends each line that the person types to the agent.
func (f flowCommands) follow(cmd *cobra.Command, flag, item string, args []string, asJSON bool) error {
	if len(args) != 1 || item != "" || asJSON {
		return errFollowAlone
	}

	printer := newFollowPrinter(cmd.OutOrStdout(), flag)
	printer.interruptIgnored = f.interruptIgnored

	return f.withClient(cmd, flag, func(client Steering) error {
		// The client closes when this function returns, so no line may use it after that.
		defer printer.close()

		f.listenToKeys(client, args[0], printer)

		err := client.Follow(f.ctx, args[0], printer.print)
		// Ctrl-C and the other stop signals cancel f.ctx. They leave the view, so the command does not fail.
		if errors.Is(err, context.Canceled) && f.ctx.Err() != nil {
			return nil
		}

		return err
	})
}

// listenToKeys starts to send the typed lines to the open run of the target. With no terminal, or with no open run, the view stays read-only.
func (f flowCommands) listenToKeys(client Steering, target string, printer *followPrinter) {
	keys, terminal := f.console()
	if !terminal || !inForeground(keys) {
		return
	}

	open, err := client.Listening(target)
	if err != nil {
		return
	}

	printer.talkTo(open)

	// The shell can move the view to the background later. A read of the terminal then fails, where the signal would stop the whole view.
	signal.Ignore(syscall.SIGTTIN)

	// A read of the terminal cannot be stopped, so nothing waits for this goroutine: a closed printer sends nothing, and the goroutine ends with the process.
	go printer.sendLines(keys, func(text string) error {
		_, err := client.Say(open.ID, flow.TalkMessage{Sender: f.person(), Text: text})

		return err
	})
}

// inForeground reports whether a read of keys can give what a person types: a terminal stops a process of the background that reads it. Keys that are no file have no terminal.
func inForeground(keys io.Reader) bool {
	file, isFile := keys.(*os.File)
	if !isFile {
		return true
	}

	group, err := unix.IoctlGetInt(int(file.Fd()), unix.TIOCGPGRP)

	return err == nil && group == unix.Getpgrp()
}

// followPrinter writes the entries of the agent streams: a heading line for each phase and for each new try of a phase, then the entries.
// The lines that a person types come from another goroutine, so each write holds the lock.
type followPrinter struct {
	mu    sync.Mutex
	out   io.Writer
	phase string
	try   int
	// item and run are set when the person can type messages to this run of this item.
	item, run string
	// sayCommand is beehest say with the config folder that the person gave to the view.
	sayCommand string
	// interruptIgnored says that Ctrl-C does not leave the view.
	interruptIgnored bool
	closed           bool
}

func newFollowPrinter(out io.Writer, folder string) *followPrinter {
	printer := &followPrinter{out: out, sayCommand: "beehest say"}
	if folder != "" {
		printer.sayCommand += " --" + configFlag + " " + shellWord(folder)
	}

	return printer
}

// sendLines sends each line of keys with say. When a read fails, it says that the view reads no more lines.
func (p *followPrinter) sendLines(keys io.Reader, say func(text string) error) {
	lines := bufio.NewScanner(keys)
	for lines.Scan() {
		p.send(lines.Text(), say)
	}

	if lines.Err() != nil {
		p.keysLost()
	}
}

// keysLost says that no typed line is sent any more.
func (p *followPrinter) keysLost() {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.closed {
		p.say("-- this view reads the keyboard no more. Run " + p.sayCommand + " " + p.item + " <text> to send a message")
	}
}

// talkTo says how to talk to the agent of the run.
func (p *followPrinter) talkTo(open flow.TalkRun) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.item, p.run = open.Item, open.ID
	p.say("-- type a line and press Enter to send it to the agent. Each line is one message. " + p.leaveHint())
}

// leaveHint says how to leave the view.
func (p *followPrinter) leaveHint() string {
	if p.interruptIgnored {
		return "Ctrl-C was ignored when beehest started, so to leave this view, run kill " + strconv.Itoa(os.Getpid()) + " in another shell. The run goes on"
	}

	return "Ctrl-C leaves this view, and the run goes on"
}

// send gives one typed line to say and prints what became of it. It holds the lock while the line is stored, so close waits for a line that is on its way.
func (p *followPrinter) send(line string, say func(text string) error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed || strings.TrimSpace(line) == "" {
		return
	}

	err := say(line)

	var unsure *flow.UnsureSendError

	switch {
	case err == nil:
		p.say("-- sent. This view shows when the agent has it")
	case errors.As(err, &unsure):
		p.say("-- not known if sent: " + unsure.Cause.Error() + ". To send it again with no second copy, run this in a shell: " + p.sayCommand + " --key " + unsure.Key + " " + p.run + " -- " + shellWord(line))
	default:
		p.say("-- not sent: " + err.Error())
	}
}

// shellWord is a text as one word of a shell command.
func shellWord(text string) string {
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}

// close stops the typed lines: a line that comes later is not sent.
func (p *followPrinter) close() {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.closed = true
}

// print writes one entry.
func (p *followPrinter) print(entry flow.FollowedEntry) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if entry.Phase != "" && (entry.Phase != p.phase || entry.Try != p.try) {
		p.phase, p.try = entry.Phase, entry.Try
		p.say(fmt.Sprintf("-- %s, try %d", entry.Phase, entry.Try))
	}

	p.say(p.lineOf(entry))
}

// lineOf is the line of an entry. A tool call starts with "> ", and a line of beehest itself with "-- ".
func (p *followPrinter) lineOf(entry flow.FollowedEntry) string {
	switch entry.Kind {
	case flow.EntryText:
	case flow.EntryCall:
		return "> " + entry.Text
	case flow.EntryWait:
		return "-- waiting for an answer to: " + entry.Text + p.answerHint()
	case flow.EntryTold:
		return "-- the agent has the message of " + entry.Message.Sender + ": " + entry.Text
	case flow.EntryHeld:
		return "-- the agent did not get the message of " + entry.Message.Sender + " (" + entry.Message.Reason + "). It waits for the next step that can take it: " + entry.Text
	case flow.EntryCut:
		return "-- the agent gave no complete answer to the message of " + entry.Message.Sender + ": the turn for it " + entry.Message.Reason + ". The step keeps the result that it had before: " + entry.Text
	case flow.EntryUnread:
		return "-- the run ended before an agent got the message of " + entry.Message.Sender + ": " + entry.Text
	}

	return entry.Text
}

// answerHint says how to answer, to a person who can type here: a typed line is a message and no answer.
func (p *followPrinter) answerHint() string {
	if p.item == "" {
		return ""
	}

	return "\n-- a line that you type here does not answer it. Run beehest answer " + p.item + " <answer>"
}

// say prints a line with no hidden character, so the text of an agent cannot move the cursor, set the title of the window or hide a line.
// Each character goes by itself, so an escape sequence that two entries share has no effect either.
func (p *followPrinter) say(line string) {
	shown := strings.Map(func(r rune) rune {
		if hidden(r) {
			return -1
		}

		return r
	}, line)

	// A failed write to stdout has no recovery.
	_, _ = fmt.Fprintln(p.out, shown)
}
