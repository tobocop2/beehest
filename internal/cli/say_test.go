package cli_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/flow"
)

// Say records the message. When the test set spoken, it also reports there, because the follow view calls Say from another goroutine.
func (s *fakeSteering) Say(target string, msg flow.TalkMessage) (string, error) {
	call := "say " + target + " " + msg.Key + " " + msg.Sender + " " + msg.Text

	if s.spoken != nil {
		s.spoken <- call

		return "id-1", s.err
	}

	s.calls = append(s.calls, call)

	return "id-1", s.err
}

// Listening returns the first run of the item, or listeningErr.
func (s *fakeSteering) Listening(target string) (flow.TalkRun, error) {
	return flow.TalkRun{ID: "item-" + target + "-r1", Item: target}, s.listeningErr
}

func TestSay_StoresTheWordsAsOneMessageAndPrintsTheID(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.env["USER"] = "ann"

	code, stdout, stderr := rig.execute(t.Context(), "say", "12", "--key", "k1", "use", "the blue one")
	require.Equal(t, 0, code, stderr)

	assert.Equal(t, []string{"say 12 k1 cli:ann use the blue one"}, rig.steering.calls)
	assert.Equal(t, "id-1\n", stdout)
}

func TestSay_NeedsARunAndAText(t *testing.T) {
	t.Parallel()

	rig := newRig(t)

	code, _, stderr := rig.execute(t.Context(), "say", "12")

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "requires at least 2 arg(s)")
	assert.Empty(t, rig.steering.calls)
}

func TestSay_ReportsTheRefusalOfTheRunAndPrintsNoID(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.err = errors.New("item 12 has no open run")

	code, stdout, stderr := rig.execute(t.Context(), "say", "12", "hello")

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "item 12 has no open run")
	assert.Empty(t, stdout)
}

// typed runs the follow view on a terminal where a person types keys. The follow waits until the view stored the given number of lines.
func typed(t *testing.T, rig *flowRig, keys string, lines int) (stdout string, said []string) {
	t.Helper()

	return followOn(t, rig, func() (io.Reader, bool) { return strings.NewReader(keys), true }, lines)
}

// followOn runs the follow view on a console, and waits as typed does.
func followOn(t *testing.T, rig *flowRig, console cli.Console, lines int) (stdout string, said []string) {
	t.Helper()

	rig.steering.spoken = make(chan string)
	rig.steering.during = func() {
		for range lines {
			said = append(said, <-rig.steering.spoken)
		}
	}

	var out, stderr bytes.Buffer

	info := cli.BuildInfo{
		Modules: modules(), Registry: registry(), Version: "v9", Flow: rig.factory(),
		Console: console, InterruptIgnored: rig.interruptIgnored,
	}
	code := cli.Execute(context.WithoutCancel(t.Context()), []string{"status", "fix-a", "--follow", "--config", rig.dir}, info, rig.env, &out, &stderr)
	require.Equal(t, 0, code, stderr.String())

	return out.String(), said
}

const typeHint = "-- type a line and press Enter to send it to the agent. Each line is one message. Ctrl-C leaves this view, and the run goes on\n"

func TestStatusFollow_SendsEachTypedLineToTheOpenRun(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.env["USER"] = "ann"

	stdout, said := typed(t, rig, "use the blue one\n\n  \nand stop\n", 2)

	assert.Equal(t, []string{"say item-fix-a-r1  cli:ann use the blue one", "say item-fix-a-r1  cli:ann and stop"}, said, "an empty line sends nothing")
	assert.Equal(t, typeHint+strings.Repeat("-- sent. This view shows when the agent has it\n", 2), stdout)
}

func TestStatusFollow_WithAnIgnoredInterruptTheViewNamesTheCommandThatLeavesIt(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.interruptIgnored = true

	stdout, _ := typed(t, rig, "", 0)

	assert.Contains(t, stdout, "Ctrl-C was ignored when beehest started, so to leave this view, run kill "+strconv.Itoa(os.Getpid())+" in another shell. The run goes on\n")
	assert.NotContains(t, stdout, "Ctrl-C leaves")
}

func TestStatusFollow_SaysWhenALineCouldNotBeSent(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.err = errFake

	stdout, _ := typed(t, rig, "hello\n", 1)

	assert.Contains(t, stdout, "-- not sent: fake failure\n")
}

func TestStatusFollow_ALineThatTheStoreCanHaveNamesTheCommandThatRepeatsIt(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.err = &flow.UnsureSendError{Key: "k1", Cause: errFake}

	stdout, _ := typed(t, rig, "don't stop\n", 1)

	assert.Contains(t, stdout, "-- not known if sent: fake failure. To send it again with no second copy, run this in a shell: beehest say --config '"+rig.dir+"' --key k1 item-fix-a-r1 -- 'don'\\''t stop'\n")
	assert.NotContains(t, stdout, "not sent")
}

func TestStatusFollow_ARunThatTakesNoMessageIsFollowedReadOnly(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.listeningErr = errFake
	rig.steering.followed = []flow.FollowedEntry{entry("p1", 1, flow.EntryText, "LINE-ONE")}

	stdout, said := typed(t, rig, "hello\n", 0)

	assert.Equal(t, "-- p1, try 1\nLINE-ONE\n", stdout)
	assert.Empty(t, said)
}

func TestStatusFollow_WithNoTerminalTheViewIsReadOnly(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.followed = []flow.FollowedEntry{entry("p1", 1, flow.EntryText, "LINE-ONE")}

	stdout, said := followOn(t, rig, func() (io.Reader, bool) { return strings.NewReader("hello\n"), false }, 0)

	assert.Equal(t, "-- p1, try 1\nLINE-ONE\n", stdout)
	assert.Empty(t, said)
}

func TestStatusFollow_AWaitOnATerminalNamesTheCommandThatAnswers(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.followed = []flow.FollowedEntry{{AgentEntry: flow.AgentEntry{Kind: flow.EntryWait, Text: "go?"}}}

	stdout, _ := typed(t, rig, "", 0)

	assert.Equal(t, typeHint+"-- waiting for an answer to: go?\n-- a line that you type here does not answer it. Run beehest answer fix-a <answer>\n", stdout)
}

func TestStatusFollow_TheTextOfAnAgentCannotSteerTheTerminal(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.followed = []flow.FollowedEntry{
		entry("p1", 1, flow.EntryText, "\x1b[2Jone\r\ttab\nnext \x1b]0;title\a\u009b31mred \u202eback\x1b"),
		entry("p1", 1, flow.EntryText, "[1Asplit"),
		entry("p1", 1, flow.EntryCall, "Bash: ls \x1b[8m"),
	}

	code, stdout, stderr := rig.execute(t.Context(), "status", "fix-a", "--follow")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "-- p1, try 1\n[2Jone\ttab\nnext ]0;title31mred back\n[1Asplit\n> Bash: ls [8m\n", stdout)
}

func TestStatusFollow_ShowsWhatBecameOfEachMessage(t *testing.T) {
	t.Parallel()

	about := func(phase string, kind flow.EntryKind, reason string) flow.FollowedEntry {
		one := entry(phase, 1, kind, "hi")
		one.Message = &flow.TalkNote{Sender: "cli:ann", Reason: reason}

		return one
	}

	rig := newRig(t)
	rig.steering.followed = []flow.FollowedEntry{about("p1", flow.EntryHeld, "a review"), about("p2", flow.EntryTold, ""), about("p2", flow.EntryCut, "reached a cap"), about("", flow.EntryUnread, "")}

	code, stdout, stderr := rig.execute(t.Context(), "status", "fix-a", "--follow")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "-- p1, try 1\n-- the agent did not get the message of cli:ann (a review). It waits for the next step that can take it: hi\n"+
		"-- p2, try 1\n-- the agent has the message of cli:ann: hi\n"+
		"-- the agent gave no complete answer to the message of cli:ann: the turn for it reached a cap. The step keeps the result that it had before: hi\n-- the run ended before an agent got the message of cli:ann: hi\n", stdout)
}
