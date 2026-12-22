package agent

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestServedBy_AVersionAtOrAboveTheServerRunsThroughIt(t *testing.T) {
	t.Parallel()

	profile := Profile{Server: fromServer{from: "2.0.0"}}

	cases := []struct {
		name, out string
		want      bool
	}{
		{"below the server", "cli 1.99.99", false},
		{"at the server", "cli 2.0.0", true},
		{"above it", "cli v4.0.0", true},
		{"a text with no number", "next", false},
		{"an empty text", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, servedBy(profile, tc.out))
		})
	}

	assert.False(t, servedBy(Profile{}, "cli 2.0.0"), "a profile with no server runs none")
}
