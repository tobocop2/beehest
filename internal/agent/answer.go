package agent

import (
	"encoding/json"
	"strings"
)

// WithAnswer returns the launch of a CLI that can write no file in a run that may not edit: the answer then carries the outputs, and the end of the prompt asks for them.
// The launch does not change for a run that may edit, or that has no output file.
func (l Launch) WithAnswer(in LaunchInput) Launch {
	if in.Edits || len(in.Write) == 0 {
		return l
	}

	l.AnswerFile = in.Write[0]
	l.PromptEnd = "\n\nThis step cannot write files, so do not try to write " + l.AnswerFile + ". Put its JSON object at the end of your answer instead: " +
		"on one line, alone on the last line, with no code fence and no text after it.\n"

	return l
}

// fills returns the result with file as the output file that its answer fills.
func (r Result) fills(file string) Result {
	r.AnswerFile = file

	return r
}

// Answer returns the last line of the text, which holds the outputs for AnswerFile. It is empty for a run that names no such file or did not end well, and when the line is no JSON object:
// the output file then stays empty, and the step reports that.
func (r Result) Answer() string {
	if r.AnswerFile == "" || r.Outcome != OutcomeExited || r.ExitCode != 0 {
		return ""
	}

	if line := lastLine(r.Text); isObject(line) {
		return line
	}

	return ""
}

// lastLine returns the last line of the text that is not blank, with no space around it.
func lastLine(text string) string {
	text = strings.TrimSpace(text)

	return strings.TrimSpace(text[strings.LastIndex(text, "\n")+1:])
}

// isObject reports whether the text is one JSON object.
func isObject(text string) bool {
	return strings.HasPrefix(text, "{") && json.Valid([]byte(text))
}
