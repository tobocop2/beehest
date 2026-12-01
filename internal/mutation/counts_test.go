package mutation

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

const (
	endClean   = "mutation-pr: end count=0 printed=0\n"
	countsLine = "mutation-pr: applied=8 killed=4 lived=2 timed_out=2\n"
	livedLine  = "mutation-pr: lived a.go:3 ARITHMETIC_BASE\n"
)

func TestReadCounts_AWholeLogGivesTheFourNumbersOfItsCountsLine(t *testing.T) {
	t.Parallel()

	eight := Counts{Applied: 8, Killed: 4, Lived: 2, TimedOut: 2}

	for name, test := range map[string]struct {
		log  string
		want Counts
	}{
		"a pass":                                           {"mutation-pr: applied=8 killed=6 lived=0 timed_out=2\n" + endClean, Counts{Applied: 8, Killed: 6, Lived: 0, TimedOut: 2}},
		"a lived mutant":                                   {countsLine + "finding: a.go:3: a mutant lived: X\n" + livedLine + livedLine + "mutation-pr: end count=2 printed=2\n", eight},
		"the tool noise around the lines":                  {"noise\n" + countsLine + "more noise\n" + endClean, eight},
		"indented lines and carriage return":               {"  mutation-pr: applied=8 killed=4 lived=2 timed_out=2\r\n\t" + endClean, eight},
		"a nine-digit number":                              {"mutation-pr: applied=999999999 killed=0 lived=0 timed_out=0\n" + endClean, Counts{Applied: 999999999}},
		"a note with the prefix inside it follows the end": {countsLine + endClean + "see mutation-pr: lived a.go:1 X\n", eight},
		"a no-break space starts each line":                {"\u00a0mutation-pr: applied=8 killed=4 lived=2 timed_out=2\n\u00a0mutation-pr: end count=0 printed=0\n", eight},
		"two counts lines take the last":                   {"mutation-pr: applied=1 killed=1 lived=0 timed_out=0\n" + countsLine + endClean, eight},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, ok := ReadCounts(test.log)

			assert.True(t, ok)
			assert.Equal(t, test.want, got)
		})
	}
}

func TestReadCounts_ALogThatTheTargetDecidedHasNoNumbers(t *testing.T) {
	t.Parallel()

	for name, log := range map[string]string{
		"not applicable": "mutation-pr: not applicable: no source change\n" + endClean,
		"no candidate":   "mutation-pr: no candidate: no changed line sits in a function\n" + endClean,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, ok := ReadCounts(log)

			assert.False(t, ok, "the reader never decides the result: the target does")
			assert.Equal(t, Counts{}, got)
		})
	}
}

func TestReadCounts_ACutLogGivesNoNumbers(t *testing.T) {
	t.Parallel()

	for name, log := range map[string]string{
		"nothing":                                 "",
		"blank lines":                             "\n  \n",
		"no mutation-pr line":                     "the tool ran\n",
		"counts and no end marker":                countsLine,
		"a line follows the end marker":           countsLine + endClean + "mutation-pr: note\n",
		"the marker prints fewer than lived":      countsLine + livedLine + livedLine + "mutation-pr: end count=2 printed=1\n",
		"the marker prints more than lived":       countsLine + livedLine + "mutation-pr: end count=1 printed=2\n",
		"a word for a number":                     "mutation-pr: applied=x killed=1 lived=0 timed_out=0\n" + endClean,
		"a counts line has a sixth word":          countsLine[:len(countsLine)-1] + " extra\n" + endClean,
		"a counts line has a signed number":       "mutation-pr: applied=+1 killed=0 lived=0 timed_out=0\n" + endClean,
		"four words":                              "mutation-pr: applied=1 killed=1 lived=0\n" + endClean,
		"keys out of order":                       "mutation-pr: applied=1 lived=0 killed=1 timed_out=0\n" + endClean,
		"an empty number":                         "mutation-pr: applied= killed=0 lived=0 timed_out=0\n" + endClean,
		"ten digits":                              "mutation-pr: applied=1000000000 killed=0 lived=0 timed_out=0\n" + endClean,
		"an Arabic digit":                         "mutation-pr: applied=٣ killed=0 lived=0 timed_out=0\n" + endClean,
		"the prefix sits inside a word":           "x" + countsLine + "x" + endClean,
		"the end marker counts a word":            countsLine + "mutation-pr: end count=x printed=0\n",
		"the end marker prints a signed number":   countsLine + "mutation-pr: end count=0 printed=+0\n",
		"the end marker has a fifth word":         countsLine + "mutation-pr: end count=0 printed=0 more\n",
		"the end marker lacks its printed word":   countsLine + "mutation-pr: end count=0\n",
		"the end marker starts with another word": countsLine + "mutation-pr: bogus count=0 printed=0\n",
		"the end marker comes first":              endClean + countsLine,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, ok := ReadCounts(log)

			assert.False(t, ok)
			assert.Equal(t, Counts{}, got)
		})
	}
}
