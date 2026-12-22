package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
)

// e2ePrompt is the beehestprompt command of the scripts: it prints the prompt of the fake claude that starts it.
// A step that takes messages keeps the standard input open and gives the prompt as one line of JSON. Any other step gives the plain text and closes the input.
func e2ePrompt() {
	_, _ = fmt.Fprintln(os.Stdout, promptOf(os.Stdin))
}

// promptOf reads the prompt from the standard input of a fake claude.
func promptOf(in io.Reader) string {
	var line struct {
		Message struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
	}

	// The decoder returns at the end of the first value, so it does not wait for the input to close. Text that is not JSON stays in read.
	var read bytes.Buffer

	if err := json.NewDecoder(io.TeeReader(in, &read)).Decode(&line); err == nil && len(line.Message.Content) > 0 {
		return line.Message.Content[0].Text
	}

	if _, err := io.Copy(&read, in); err != nil {
		return err.Error()
	}

	return read.String()
}

func TestPromptOf_ReadsThePromptOfALineThatStaysOpenAndOfPlainText(t *testing.T) {
	t.Parallel()

	in, out := io.Pipe()

	go func() {
		_, _ = fmt.Fprintln(out, `{"type":"user","message":{"content":[{"type":"text","text":"Paint\nthe <door>"}]}}`)
	}()

	assert.Equal(t, "Paint\nthe <door>", promptOf(in), "the input is still open")

	in, out = io.Pipe()

	go func() {
		_, _ = fmt.Fprint(out, "Paint\nthe door")
		_ = out.Close()
	}()

	assert.Equal(t, "Paint\nthe door", promptOf(in))
}
