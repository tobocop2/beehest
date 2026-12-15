package merge_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
)

func TestFoldChecks_JudgesTheStateOfTheChecksOfAHead(t *testing.T) {
	t.Parallel()

	const (
		pass, fail, pend, skip = model.CheckPass, model.CheckBucket("fail"), model.CheckPending, model.CheckSkipping
	)

	cases := map[string]struct {
		checks  []model.Check
		require []string
		moved   bool
		want    merge.State
	}{
		"a head that moved is pending even when a check failed": {rows(fail), nil, true, merge.StatePending},
		"a failed check":                                        {rows(pass, fail), nil, false, merge.StateFailure},
		"a canceled check":                                      {rows(pass, "cancel"), nil, false, merge.StateFailure},
		"a failure outranks a pending check":                    {rows(fail, pend), nil, false, merge.StateFailure},
		"a pending check":                                       {rows(pass, pend), nil, false, merge.StatePending},
		"a required name that no check has":                     {rows(pass), []string{"lint"}, false, merge.StatePending},
		"no check at all":                                       {nil, nil, false, merge.StatePending},
		"only skipped checks are a success with nothing passed": {rows(skip), nil, false, merge.StateSuccess},
		"a passed check that the call requires":                 {[]model.Check{{Name: "ci", Bucket: pass}}, []string{"ci"}, false, merge.StateSuccess},
	}

	for name, one := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, state := merge.FoldChecks(one.checks, one.require, one.moved)

			assert.Equal(t, one.want, state)
		})
	}
}
