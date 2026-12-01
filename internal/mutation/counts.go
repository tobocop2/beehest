package mutation

import (
	"strconv"
	"strings"
)

// Counts holds the four numbers of the counts line of a whole mutation log.
type Counts struct {
	Applied  int `json:"applied"`
	Killed   int `json:"killed"`
	Lived    int `json:"lived"`
	TimedOut int `json:"timed_out"`
}

const (
	linePrefix  = "mutation-pr: "
	endPrefix   = "mutation-pr: end "
	livedPrefix = "mutation-pr: lived "
	// maxDigits is the longest number that a result line may hold, so that no number is too big to count.
	maxDigits = 9
	// countsWords is the number of words of a counts line: the prefix word and the four numbers.
	countsWords = 5
)

// ReadCounts returns the numbers of the counts line of a log, and whether the log is whole and holds a counts line.
// It reads the same shape as the mutation step of the example workflow: only a line whose trimmed text starts with the prefix counts,
// and a log is whole when its last such line is the end marker, the marker prints as many lines as the log holds lived lines, and a result line comes before it.
// A counts line is a result line, so a log with one has its result line. A log that the target decided as "not applicable" or "no candidate" has no counts line, so it gives no numbers.
func ReadCounts(log string) (Counts, bool) {
	marks := markLines(log)
	if len(marks) == 0 || !isEnd(marks[len(marks)-1], marks) {
		return Counts{}, false
	}

	var (
		counts Counts
		found  bool
	)

	for _, line := range marks[:len(marks)-1] {
		if read, ok := parseCounts(line); ok {
			counts, found = read, true
		}
	}

	return counts, found
}

// markLines returns the lines of the log that start with the prefix, each one trimmed.
func markLines(log string) []string {
	var marks []string

	for _, line := range strings.Split(log, "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, linePrefix) {
			marks = append(marks, line)
		}
	}

	return marks
}

// isEnd reports whether the line is an end marker whose printed number equals the number of lived lines among the marks.
func isEnd(line string, marks []string) bool {
	words := strings.Fields(line)
	if !strings.HasPrefix(line, endPrefix) || len(words) != 4 {
		return false
	}

	if _, ok := number(words[2], "count"); !ok {
		return false
	}

	printed, ok := number(words[3], "printed")
	lived := 0

	for _, mark := range marks {
		if strings.HasPrefix(mark, livedPrefix) {
			lived++
		}
	}

	return ok && printed == lived
}

// parseCounts reads a counts line of the marks: the prefix word and four words of the shape key=digits, in the order of the keys.
func parseCounts(line string) (Counts, bool) {
	words := strings.Fields(line)
	if len(words) != countsWords {
		return Counts{}, false
	}

	var read [4]int

	for i, key := range []string{"applied", "killed", "lived", "timed_out"} {
		var ok bool
		if read[i], ok = number(words[i+1], key); !ok {
			return Counts{}, false
		}
	}

	return Counts{Applied: read[0], Killed: read[1], Lived: read[2], TimedOut: read[3]}, true
}

// number returns the number of a word of the shape key=digits. The digits are the ten ASCII digits, at most maxDigits of them.
func number(word, key string) (int, bool) {
	digits, found := strings.CutPrefix(word, key+"=")
	if !found || digits == "" || len(digits) > maxDigits {
		return 0, false
	}

	for _, char := range []byte(digits) {
		if char < '0' || char > '9' {
			return 0, false
		}
	}

	value, err := strconv.Atoi(digits)

	return value, err == nil
}
