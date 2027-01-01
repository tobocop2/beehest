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
// A code of another question is refused, and so is a code of this question with a number that no choice has. Any other text returns unchanged.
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
		return "", "", a.refusedCode(word)
	}

	return a.chosenBy(text), "", nil
}

// refusedCode refuses a code that picks no choice of this wait.
func (a Asked) refusedCode(word string) error {
	fault := "the code " + word + " belongs to another question"
	if a.hasLettersOf(word) {
		fault = "the question has no choice with the code " + word
	}

	return fmt.Errorf("%w: %s. %s", errRefusedAnswer, fault, a.howToAnswer())
}

// hasLettersOf reports whether a code has the letters of the codes of this wait.
func (a Asked) hasLettersOf(code string) bool {
	if len(a.Codes) == 0 {
		return false
	}

	_, letters, _ := strings.Cut(a.Codes[0], "-")

	return strings.HasSuffix(strings.ToLower(code), "-"+letters)
}

// howToAnswer shows the code of each choice and then the open question, which can be long.
// A wait that an older build opened stores no codes, so its choices stand alone.
func (a Asked) howToAnswer() string {
	options := slices.Clone(a.Choices)
	for i, code := range a.Codes {
		options[i] = fmt.Sprintf("%s (%s)", code, a.Choices[i])
	}

	return fmt.Sprintf("Answer with %s. The open question is %q.", strings.Join(options, " or "), a.Question)
}
