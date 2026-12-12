package model

import (
	"fmt"
	"strings"
)

// KindRound is the first segment of the id of the item that a round starts as: round/<base>. The base is a branch name and holds "/".
const KindRound = "round"

const (
	idSeparator = '-'
	underscore  = '_'
)

// ValidItemID reports whether text has the shape of an item id: the one check that every entry point makes before it takes an id.
// An id is a bare number, a round id, or a prefix and a rest joined by a dash.
func ValidItemID(text string) bool {
	if IsDigits(text) || IsRoundItem(text) {
		return true
	}

	prefix, rest, found := strings.Cut(text, string(idSeparator))

	return found && validPrefix(prefix) && rest != "" && strings.IndexFunc(rest, notIDRune) < 0
}

// BadItemSentence is the one sentence that every entry point gives for a text that is not an item id.
func BadItemSentence(text string) string {
	return fmt.Sprintf("%q: use an item id such as 12 or fix-login", text)
}

// RoundBase returns the base branch of a round item and true. It returns an empty string and false for any other item.
func RoundBase(item string) (string, bool) {
	kind, base, found := strings.Cut(item, "/")
	if !found || kind != KindRound || !ValidBase(base) {
		return "", false
	}

	return base, true
}

// IsRoundItem reports whether item is the id of a round item.
func IsRoundItem(item string) bool {
	_, round := RoundBase(item)

	return round
}

// RoundItem returns the id of the round item of a base branch: round/<base>.
func RoundItem(base string) string { return KindRound + "/" + base }

func validPrefix(prefix string) bool {
	if prefix == "" || strings.IndexFunc(prefix[:1], NotAlnum) >= 0 {
		return false
	}

	return strings.IndexFunc(prefix, func(r rune) bool { return NotAlnum(r) && r != underscore }) < 0
}

// NotAlnum reports whether r is not an ASCII letter or digit.
func NotAlnum(r rune) bool {
	return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9')
}

func notIDRune(r rune) bool {
	return NotAlnum(r) && r != underscore && r != '.' && r != idSeparator
}

// ValidBase reports whether text is the name of a round branch: segments of letters, digits, "_", "." and "-" joined by "/".
// Each segment starts with a letter or a digit, so the name holds no "..", no leading or trailing "/" and no empty segment.
func ValidBase(text string) bool {
	if strings.Contains(text, "..") {
		return false
	}

	for segment := range strings.SplitSeq(text, "/") {
		if segment == "" || NotAlnum(rune(segment[0])) || strings.IndexFunc(segment[1:], notIDRune) >= 0 {
			return false
		}
	}

	return true
}
