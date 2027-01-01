package model

import (
	"strconv"
	"strings"
)

const (
	// CutNote is the line before an output whose start is cut.
	CutNote = "The start of this output is cut.\n"

	// DroppedStart is the line that stands for the start of an output that is longer than the limit of a command.
	DroppedStart = "[the start of the output is dropped: it is longer than the limit]"

	keptNoteStart = "Only the last "
	keptNoteEnd   = " bytes of the output are kept.\n"
)

// KeptNote is the line before the last limit bytes of an output.
func KeptNote(limit int) string {
	return keptNoteStart + strconv.Itoa(limit) + keptNoteEnd
}

// IsCutNote reports whether line, with its line end, says that the start of the text after it is cut.
func IsCutNote(line string) bool {
	return line == CutNote || line == DroppedStart+"\n" || strings.HasPrefix(line, keptNoteStart) && strings.HasSuffix(line, keptNoteEnd)
}

// LogEnd returns a read of the last limit bytes of a log with no part of a word at its start. A read of limit bytes can be cut, so a line then says that.
func LogEnd(read string, limit int) string {
	if len(read) < limit {
		return read
	}

	return CutNote + AfterToken(read)
}
