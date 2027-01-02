package agent

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/tobocop2/beehest/internal/model"
)

// DroppedLine is the text that replaces an output line which is longer than the limit.
const DroppedLine = "[line dropped: longer than the limit]"

const (
	redacted     = "[redacted]"
	droppedLine  = DroppedLine + "\n"
	maxLineBytes = 16 << 20
	tailBytes    = 4 << 10
	// MinSecretLen is the shortest secret value that a redactor removes. A shorter value would mask common words.
	MinSecretLen = 8
	// providerTextLimit is the number of characters that a message keeps of the text of a provider.
	providerTextLimit = 300
)

// tokenShape matches an Anthropic key, the forge token prefixes ghp_, gho_, ghs_, github_pat_ and glpat-, and the Atlassian token prefix ATATT3. An Atlassian token ends in = and a checksum.
var tokenShape = regexp.MustCompile(`(?:sk-ant-|ghp_|gho_|ghs_|github_pat_|glpat-|ATATT3)[A-Za-z0-9_=-]{8,}`)

// addressLogin matches the start of an address that holds a user or a password: the scheme, then everything up to the last @ before a blank.
var addressLogin = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)\S+@`)

// HideLogins removes the user and the password from each address in text.
func HideLogins(text string) string { return addressLogin.ReplaceAllString(text, "$1"+redacted+"@") }

// redactor removes secrets from text: the exact values it holds, any token shaped like an Anthropic key or a forge token, and then whatever next removes.
type redactor struct {
	replacer *strings.Replacer
	// forms holds each text that replacer removes, the longest first.
	forms []string
	next  func(string) string
}

// newRedactor holds each secret of MinSecretLen bytes or more in four forms: as it is, JSON-escaped (with and without the escape of <, > and &), and URL-escaped.
// A secret of several lines is also held one line at a time. The replacer tries the longest form first, in a fixed order, so a secret that starts another one never leaves a suffix.
func newRedactor(secrets ...string) redactor {
	forms := map[string]bool{}

	for _, secret := range secrets {
		for _, part := range parts(secret) {
			for _, form := range []string{part, jsonText(part, true), jsonText(part, false), url.QueryEscape(part), url.PathEscape(part)} {
				forms[form] = true
			}
		}
	}

	ordered := slices.Sorted(maps.Keys(forms))
	slices.SortStableFunc(ordered, func(a, b string) int { return len(b) - len(a) })

	var pairs []string //nolint:prealloc // the list is built once at start

	for _, form := range ordered {
		pairs = append(pairs, form, redacted)
	}

	return redactor{replacer: strings.NewReplacer(pairs...), forms: ordered}
}

// parts returns the text of a secret that a redactor must find: the whole secret, and each line of a secret of several lines. A part shorter than MinSecretLen is left out.
func parts(secret string) []string {
	var found []string

	if len(secret) >= MinSecretLen {
		found = append(found, secret)
	}

	if !strings.Contains(secret, "\n") {
		return found
	}

	for line := range strings.Lines(secret) {
		if line = strings.TrimSpace(line); len(line) >= MinSecretLen {
			found = append(found, line)
		}
	}

	return found
}

// jsonText returns the text as it stands inside a JSON string. escapeHTML says whether <, > and & become \u escapes.
func jsonText(text string, escapeHTML bool) string {
	var out bytes.Buffer

	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(escapeHTML)

	_ = encoder.Encode(text) //nolint:errcheck,errchkjson // a string always encodes

	return strings.TrimSuffix(strings.TrimSuffix(out.String(), "\n"), `"`)[1:]
}

func (r redactor) redact(text string) string {
	text = tokenShape.ReplaceAllString(r.replacer.Replace(text), redacted)
	if r.next != nil {
		return r.next(text)
	}

	return text
}

// Redactor returns a function that removes the given secrets of MinSecretLen bytes or more and any token shaped like an Anthropic key from text. It builds the replacer once.
func Redactor(secrets ...string) func(string) string {
	return newRedactor(secrets...).redact
}

// CutRedactor is Redactor for a text that a size limit can have cut: it also removes an end of a secret, of MinSecretLen bytes or more, where a cut can have left one,
// at the start of the text and of the line after a line that says that the start is cut.
func CutRedactor(secrets ...string) func(string) string {
	r := newRedactor(secrets...)

	return func(text string) string { return r.withoutEnds(r.redact(text)) }
}

// withoutEnds replaces the end of a secret that stands at the start of text, or of a line after a cut note.
func (r redactor) withoutEnds(text string) string {
	var out strings.Builder

	for cut := true; text != ""; {
		if cut {
			text = r.withoutEnd(text)
		}

		next := strings.IndexByte(text, '\n') + 1
		if next == 0 {
			next = len(text)
		}

		cut = model.IsCutNote(text[:next])

		out.WriteString(text[:next])
		text = text[next:]
	}

	return out.String()
}

// withoutEnd replaces the end of a secret that stands at the start of text.
func (r redactor) withoutEnd(text string) string {
	if n := r.endAt(text); n > 0 {
		return redacted + text[n:]
	}

	return text
}

// endAt returns the length of the longest end of a secret, of MinSecretLen bytes or more and shorter than the secret, that text starts with, or 0.
func (r redactor) endAt(text string) int {
	longest := 0

	for _, form := range r.forms {
		for from := 1; len(form)-from >= max(MinSecretLen, longest+1); from++ {
			if strings.HasPrefix(text, form[from:]) {
				longest = len(form) - from

				break
			}
		}
	}

	return longest
}

// redactWriter passes whole lines through a redactor, one write at a time. A line past the limit is dropped, so a secret never splits across two writes.
type redactWriter struct {
	// echo, when set, marks the end of what the writer keeps, and echoing is true after it.
	echo     *Echo
	echoing  bool
	out      io.Writer
	redactor redactor
	mu       sync.Mutex
	pending  []byte
	dropping bool
	limit    int
}

func (w *redactWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.pending = append(w.pending, data...)

	if bytes.IndexByte(data, '\n') >= 0 {
		if err := w.drain(); err != nil {
			return 0, err
		}
	}

	// The start of a dropped line stays, because it can mark the echo.
	if len(w.pending) > w.limit {
		w.pending, w.dropping = w.pending[:w.limit], true
	}

	return len(data), nil
}

// drain writes each complete line of the pending bytes.
func (w *redactWriter) drain() error {
	for {
		end := bytes.IndexByte(w.pending, '\n')
		if end < 0 {
			return nil
		}

		line := w.pending[:end+1]
		w.pending = w.pending[end+1:]

		if err := w.emit(string(line)); err != nil {
			return err
		}
	}
}

func (w *redactWriter) emit(line string) error {
	switch {
	case w.echoing:
		return nil
	case w.echo.begins(line):
		w.echoing = true
		line = w.echo.Instead + "\n"
	case w.dropping:
		line = droppedLine
	}

	w.dropping = false

	_, err := io.WriteString(w.out, w.redactor.redact(line))

	return err
}

// flush writes the last line when the stream ended without a newline.
func (w *redactWriter) flush() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	rest := string(w.pending)
	w.pending = nil

	if rest == "" {
		return nil
	}

	return w.emit(rest)
}

// Echo marks the place where a CLI starts to print its config in its error output. The config can hold any text, so from the first line that starts with a text of
// Begin to the end of the output, the writer keeps nothing. The line Instead stands in its place.
type Echo struct {
	Begin   []string
	Instead string
}

// begins reports whether the CLI starts to print its config at line.
func (e *Echo) begins(line string) bool {
	return e != nil && slices.ContainsFunc(e.Begin, func(begin string) bool { return strings.HasPrefix(line, begin) })
}
