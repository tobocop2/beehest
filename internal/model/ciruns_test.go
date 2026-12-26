package model_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/model"
)

func TestProject_CIOnceIsOnOnlyForABoolTrue(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		vars map[string]any
		want bool
	}{
		{"true", map[string]any{"ci_once": true}, true},
		{"false", map[string]any{"ci_once": false}, false},
		{"text", map[string]any{"ci_once": "true"}, false},
		{"missing", map[string]any{"ci_wait": true}, false},
		{"no_vars", nil, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, model.Project{Vars: tc.vars}.CIOnce())
		})
	}
}

func TestProject_AllowNoChecksIsOnOnlyForABoolTrue(t *testing.T) {
	t.Parallel()

	assert.True(t, model.Project{Vars: map[string]any{"allow_no_checks": true}}.AllowNoChecks())
	assert.False(t, model.Project{Vars: map[string]any{"allow_no_checks": false}}.AllowNoChecks())
	assert.False(t, model.Project{Vars: map[string]any{"allow_no_checks": "true"}}.AllowNoChecks(), "text")
	assert.False(t, model.Project{Vars: map[string]any{"ci_once": true}}.AllowNoChecks(), "another var")
	assert.False(t, model.Project{}.AllowNoChecks())
}
