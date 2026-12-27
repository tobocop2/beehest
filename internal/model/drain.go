package model

import (
	"cmp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxDrainReason is the most bytes that the reason of a drain holds.
	MaxDrainReason = 200
	// maxDrainBy is the most bytes that the name of the person holds.
	maxDrainBy = 100
	// drainFields is the count of parts of a drain marker: the time, the person and the reason.
	drainFields = 3
	// drainTime is the form of the time of a drain in a message.
	drainTime = "2006-01-02 15:04 MST"
)

// DrainNote says who keeps new jobs off a build host, since when and why. The zero value is a drain with no record.
type DrainNote struct {
	Since  time.Time
	By     string
	Reason string
}

// Line is the note as one line of text: the time, the person and the reason. ParseDrainNote reads it.
func (n DrainNote) Line() string {
	by := cmp.Or(strings.Join(strings.Fields(plainText(n.By, maxDrainBy)), "-"), "unknown")

	return strings.TrimSpace(n.Since.UTC().Format(time.RFC3339) + " " + by + " " + plainText(n.Reason, MaxDrainReason))
}

// ParseDrainNote reads the text of a drain marker. A text that Line did not write, such as one that a person wrote by hand, is a reason with no name and no time.
func ParseDrainNote(text string) DrainNote {
	parts := strings.SplitN(strings.TrimSpace(text), " ", drainFields)

	since, err := time.Parse(time.RFC3339, parts[0])
	if err != nil || len(parts) < drainFields-1 {
		return DrainNote{Reason: plainText(text, MaxDrainReason)}
	}

	note := DrainNote{Since: since.UTC(), By: plainText(parts[1], maxDrainBy)}
	if len(parts) == drainFields {
		note.Reason = plainText(parts[2], MaxDrainReason)
	}

	return note
}

// String is the note as a part of a sentence about a host. The reason is in quotes.
func (n DrainNote) String() string {
	text := "drained, with no name on record"
	if n.By != "" {
		text = "drained by " + n.By + " since " + n.Since.UTC().Format(drainTime)
	}

	if n.Reason == "" {
		return text
	}

	return text + ": " + strconv.Quote(n.Reason)
}

// plainText is text on one line with printable characters only, cut at limit bytes between two characters.
func plainText(text string, limit int) string {
	text = OneLine(strings.Map(printable, strings.ToValidUTF8(text, "")))
	if len(text) <= limit {
		return text
	}

	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}

	return strings.TrimSpace(text[:limit])
}

// printable turns each kind of space into a space and drops a character that does not print.
func printable(r rune) rune {
	switch {
	case unicode.IsSpace(r):
		return ' '
	case !unicode.IsPrint(r):
		return -1
	}

	return r
}
