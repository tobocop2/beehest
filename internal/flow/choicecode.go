package flow

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

const (
	// codeLetters are the letters of a code: 20 consonants, so the letters make no word.
	codeLetters = "bcdfghjklmnpqrstvwxz"
	// codeLength is the count of letters of a code.
	codeLength = 4
)

// choiceCodes returns one code for each choice, such as 2-kfmt: the number of the choice, a dash and the letters of the question with its choices in their order.
// A wait with no choices has no codes.
func choiceCodes(question string, choices []string) []string {
	if len(choices) == 0 {
		return nil
	}

	raw, _ := json.Marshal(append([]string{question}, choices...)) //nolint:errcheck // strings always encode
	sum := sha256.Sum256(raw)
	rest := binary.BigEndian.Uint64(sum[:])

	var letters [codeLength]byte

	for i := range letters {
		letters[i] = codeLetters[rest%uint64(len(codeLetters))]
		rest /= uint64(len(codeLetters))
	}

	codes := make([]string, len(choices))
	for i := range codes {
		codes[i] = strconv.Itoa(i+1) + "-" + string(letters[:])
	}

	return codes
}

// IsCode reports whether the word has the form of a code, whatever question it belongs to.
func IsCode(word string) bool {
	number, letters, found := strings.Cut(strings.ToLower(word), "-")
	_, err := strconv.ParseUint(number, 10, 32)

	return found && err == nil && len(letters) == codeLength && strings.Trim(letters, codeLetters) == ""
}

// pick reads the text of an answer to a wait with choices, and returns the choice and the reason that the text gives after a code.
// A text that is a choice stands for itself. A first word that is a code of this wait names its choice. A number alone names the choice by its place.
// A code of another question is refused. Any other text returns unchanged.
func (a Asked) pick(text string) (choice, reason string, err error) {
	if len(a.Choices) == 0 || slices.Contains(a.Choices, text) {
		return text, "", nil
	}

	word, rest := text, ""
	if at := strings.IndexFunc(text, unicode.IsSpace); at >= 0 {
		word, rest = text[:at], strings.TrimSpace(text[at:])
	}

	if at := slices.Index(a.Codes, strings.ToLower(word)); at >= 0 {
		return a.Choices[at], rest, nil
	}

	if IsCode(word) {
		return "", "", fmt.Errorf("%w: the code %s belongs to another question. %s", errRefusedAnswer, word, a.howToAnswer())
	}

	return a.chosenBy(text), "", nil
}

// howToAnswer shows the open question and the code of each choice.
func (a Asked) howToAnswer() string {
	options := make([]string, len(a.Codes))
	for i, code := range a.Codes {
		options[i] = fmt.Sprintf("%s (%s)", code, a.Choices[i])
	}

	return fmt.Sprintf("The open question is %q. Answer with %s.", a.Question, strings.Join(options, " or "))
}
