package model

import (
	"fmt"
	"strings"
)

// KindRound is the first segment of the id of the item that a round starts as: round/<base>. The base is a branch name and holds "/".
const KindRound = "round"

// KindStream is the first segment of the id of the item that a stream of a round starts as: stream/<name>/<base>.
const KindStream = "stream"

// streamNameMost is the most characters in a stream name.
const streamNameMost = 32

// keySeparator joins the stream and the base in the key of a stream round. No base and no stream name holds it.
const keySeparator = ":"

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

// RoundBase returns the base branch of a round item or a stream item and true. It returns an empty string and false for any other item.
func RoundBase(item string) (string, bool) {
	if _, base, stream := StreamParts(item); stream {
		return base, true
	}

	kind, base, found := strings.Cut(item, "/")
	if !found || kind != KindRound || !ValidBase(base) {
		return "", false
	}

	return base, true
}

// IsRoundItem reports whether item is the id of a round item or of a stream item.
func IsRoundItem(item string) bool {
	_, round := RoundBase(item)

	return round
}

// RoundItem returns the id of the round item of a base branch: round/<base>.
func RoundItem(base string) string { return KindRound + "/" + base }

// StreamItem returns the id of the item of a stream of a round: stream/<name>/<base>.
func StreamItem(name, base string) string { return KindStream + "/" + name + "/" + base }

// StreamParts returns the stream name and the base branch of a stream item and true. It returns false for any other item.
func StreamParts(item string) (name, base string, ok bool) {
	rest, found := strings.CutPrefix(item, KindStream+"/")
	if !found {
		return "", "", false
	}

	name, base, found = strings.Cut(rest, "/")
	if !found || !ValidStreamName(name) || !ValidBase(base) {
		return "", "", false
	}

	return name, base, true
}

// ValidStreamName reports whether text is a stream name: letters, digits, "_" and "-", the first a letter or a digit, at most 32 characters.
func ValidStreamName(text string) bool {
	if text == "" || len(text) > streamNameMost || NotAlnum(rune(text[0])) {
		return false
	}

	return strings.IndexFunc(text, func(r rune) bool { return NotAlnum(r) && r != underscore && r != idSeparator }) < 0
}

// RoundKey returns the key of the round of an item and true: the base of a round item, and <name>:<base> of a stream item.
// The ledger and the ids of the passes key a round by it, so two streams on one base keep two rounds.
func RoundKey(item string) (string, bool) {
	if name, base, stream := StreamParts(item); stream {
		return StreamKey(name, base), true
	}

	return RoundBase(item)
}

// StreamKey returns the key of the round of a stream on a base.
func StreamKey(name, base string) string { return name + keySeparator + base }

// SplitKey returns the stream and the base of a round key. The stream is empty for the key of a round item.
func SplitKey(key string) (stream, base string) {
	stream, base, found := strings.Cut(key, keySeparator)
	if !found {
		return "", key
	}

	return stream, base
}

// KeyItem returns the id of the item that a round key names.
func KeyItem(key string) string {
	stream, base := SplitKey(key)
	if stream == "" {
		return RoundItem(base)
	}

	return StreamItem(stream, base)
}

// KeyArgs returns the arguments of a round command for a round key: the base, then --stream <name> for a stream.
func KeyArgs(key string) string {
	stream, base := SplitKey(key)
	if stream == "" {
		return base
	}

	return base + " --stream " + stream
}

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
