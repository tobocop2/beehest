package model_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/model"
)

func TestKeptEnd_TheStartHoldsNoPartOfAToken(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		text  string
		limit int
		want  string
	}{
		"a text that fits is whole":                   {text: "abc def", limit: 7, want: "abc def"},
		"a cut at the start of a word keeps it":       {text: "abc def", limit: 3, want: "def"},
		"a cut inside a word drops its rest":          {text: "abc def ghi", limit: 6, want: "ghi"},
		"a cut at the end of a word drops the space":  {text: "abc def", limit: 4, want: "def"},
		"a long line keeps what follows a mark":       {text: `{"token":"ghp_secretsecret","msg":"boom"}`, limit: 22, want: `,"msg":"boom"}`},
		"a line with no mark after the cut is empty":  {text: "abcdefghij", limit: 4, want: ""},
		"an equal sign is a part of the token":        {text: "token=abcdefgh ok", limit: 11, want: "ok"},
		"a cut through a letter of two bytes":         {text: "xé end", limit: 5, want: " end"},
		"a letter that is not ASCII ends the token":   {text: "abcdefé end", limit: 8, want: " end"},
		"an underscore and a dash are part of a word": {text: "ghp_ab-cd next", limit: 10, want: "next"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.want, model.KeptEnd(c.text, c.limit))
		})
	}
}

func TestAfterToken_TheFirstWordGoesWithTheMarkAfterIt(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "next line", model.AfterToken("rstuvwxyz\nnext line"))
	assert.Equal(t, "b", model.AfterToken("a€b"))
	assert.Empty(t, model.AfterToken("onlyoneword"))
}
