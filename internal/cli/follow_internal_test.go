package cli

import (
	"bytes"
	"os"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/flow"
)

func TestFollowPrinter_ALineThatComesAfterTheCloseIsNotSent(t *testing.T) {
	t.Parallel()

	var (
		out  bytes.Buffer
		said []string
	)

	say := func(text string) error {
		said = append(said, text)

		return nil
	}

	printer := newFollowPrinter(&out, "")
	printer.sendLines(strings.NewReader("in time\n"), say)
	printer.close()
	printer.sendLines(strings.NewReader("too late\n"), say)

	assert.Equal(t, []string{"in time"}, said, "the store is closed after the view, so a later line has nowhere to go")
	assert.Equal(t, "-- sent. This view shows when the agent has it\n", out.String())
}

func TestFollowPrinter_AFailedReadOfTheKeyboardSaysSoUnlessTheViewClosed(t *testing.T) {
	t.Parallel()

	const notice = "-- type a line and press Enter to send it to the agent. Each line is one message. Ctrl-C leaves this view, and the run goes on\n"

	for name, test := range map[string]struct {
		folder string
		closed bool
		want   string
	}{
		"open":            {want: notice + "-- this view reads the keyboard no more. Run beehest say fix-a <text> to send a message\n"},
		"a config folder": {folder: "my conf", want: notice + "-- this view reads the keyboard no more. Run beehest say --config 'my conf' fix-a <text> to send a message\n"},
		"closed":          {closed: true, want: notice},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			printer := newFollowPrinter(&out, test.folder)
			printer.talkTo(flow.TalkRun{Item: "fix-a", ID: "item-fix-a-r1"})

			if test.closed {
				printer.close()
			}

			printer.sendLines(iotest.ErrReader(syscall.EIO), func(string) error { return nil })

			assert.Equal(t, test.want, out.String())
		})
	}
}

func TestInForeground_AFileThatIsNoTerminalOfThisProcessGivesNoKeys(t *testing.T) {
	t.Parallel()

	read, write, err := os.Pipe()
	require.NoError(t, err)

	t.Cleanup(func() { _, _ = read.Close(), write.Close() })

	assert.False(t, inForeground(read))
	assert.True(t, inForeground(strings.NewReader("")))
}
