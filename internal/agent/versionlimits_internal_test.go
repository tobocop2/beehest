package agent

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestVersionArgs_AddsTheEntriesThatTheVersionReaches(t *testing.T) {
	t.Parallel()

	profile := Profile{VersionArgs: []VersionArgs{
		{From: "2.0.0", Args: []string{"--two"}},
		{From: "3.1.0", Args: []string{"--three", "--more"}},
	}}

	cases := []struct {
		name, out string
		want      []string
	}{
		{"below every entry", "cli 1.99.99", nil},
		{"at the first entry", "cli 2.0.0", []string{"--two"}},
		{"between the entries", "cli 3.0.9", []string{"--two"}},
		{"at the second entry", "cli 3.1.0", []string{"--two", "--three", "--more"}},
		{"above both", "cli v4.0.0", []string{"--two", "--three", "--more"}},
		{"a text with no number", "next", nil},
		{"an empty text", "", nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, versionArgs(profile, tc.out))
		})
	}

	assert.Nil(t, versionArgs(Profile{}, "cli 2.0.0"), "a profile with no entries adds nothing")
}
