package agent_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/agent"
)

func TestCutRedactor_TheEndOfASecretAtTheStartOfALineIsRemoved(t *testing.T) {
	t.Parallel()

	const (
		password = "correct horse battery staple"
		key      = "-----BEGIN KEY-----\nfirstlineofthekey\nsecondlineofthekey\n-----END KEY-----"
	)

	redact := agent.CutRedactor(password, key, "p@ss/w0rd+with.marks", "short")

	for name, c := range map[string]struct{ text, want string }{
		"a text with no secret stays":              {text: "ok\nall good\n", want: "ok\nall good\n"},
		"a whole secret":                           {text: "the password is " + password, want: "the password is [redacted]"},
		"the end of a secret at the start":         {text: "horse battery staple: denied", want: "[redacted]: denied"},
		"the end of a secret after a cut note":     {text: "The start of this output is cut.\nw0rd+with.marks refused\n", want: "The start of this output is cut.\n[redacted] refused\n"},
		"the end of a line of a long secret":       {text: "lineofthekey\nsecondlineofthekey\nnext", want: "[redacted]\n[redacted]\nnext"},
		"the end of a long secret over its lines":  {text: "ofthekey\nsecondlineofthekey\n-----END KEY-----\nnext", want: "[redacted]\n[redacted]\n[redacted]\nnext"},
		"an end of fewer bytes than the least":     {text: "staple: denied", want: "staple: denied"},
		"the end of a secret inside a line stays":  {text: "the horse battery staple", want: "the horse battery staple"},
		"the last line has no line end":            {text: "battery staple", want: "[redacted]"},
		"an empty text":                            {text: "", want: ""},
		"a later line with no cut before it stays": {text: "all good\nbattery staple\n", want: "all good\nbattery staple\n"},
		"the end of a secret after a dropped start": {
			text: "ok\n[the start of the output is dropped: it is longer than the limit]\nbattery staple: denied",
			want: "ok\n[the start of the output is dropped: it is longer than the limit]\n[redacted]: denied",
		},
		"the end of a secret after a kept note": {
			text: "Only the last 16384 bytes of the output are kept.\nbattery staple: denied",
			want: "Only the last 16384 bytes of the output are kept.\n[redacted]: denied",
		},
		"the longest end of all the secrets":       {text: "+with.marks and more", want: "[redacted] and more"},
		"a token shape is removed as it always is": {text: "x ghp_0123456789abcdefghij", want: "x [redacted]"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.want, redact(c.text))
		})
	}
}
