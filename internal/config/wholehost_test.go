package config_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
)

func TestConfig_TheWholeHostIsRefusedWhereNoLockCanHoldIt(t *testing.T) {
	t.Parallel()

	local := hostProject + `,build_host = "local", host = host(disk_floor_gb = 50, slots = {"bench": "all"})`

	for name, test := range map[string]struct{ text, words string }{
		"slurm":                 {clusterProject + `, host = host(provider = "slurm", disk_floor_gb = 50, slots = {"bench": "all"})`, "`host.slots` class \"bench\" is \"all\", and only the provider ssh takes it. Use a count."},
		"skypilot":              {clusterProject + ", host = " + hostCall(`, slots = {"bench": "all"}`), "`host.slots` class \"bench\" is \"all\", and only the provider ssh takes it. Use a count."},
		"local":                 {local, "`host.slots` class \"bench\" is \"all\", and beehest cannot hold back the agents on this machine. Use a count."},
		"another case":          {clusterProject + ", host = " + sshCall(`, slots = {"bench": "ALL"}`), "`host.slots` class \"bench\" is \"ALL\", want a whole number above zero or \"all\""},
		"an empty text":         {clusterProject + ", host = " + sshCall(`, slots = {"bench": ""}`), "`host.slots` class \"bench\" is \"\", want a whole number above zero or \"all\""},
		"a number in a text":    {clusterProject + ", host = " + sshCall(`, slots = {"bench": "1"}`), "`host.slots` class \"bench\" is \"1\", want a whole number above zero or \"all\""},
		"the number inside all": {clusterProject + ", host = " + sshCall(`, slots = {"bench": -1}`), "`host.slots` class \"bench\" must be above zero and at most 1048576; got -1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, problems := loadProjectText(t, call(test.text))

			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], config.ErrRefused)
			require.ErrorContains(t, problems[0], test.words)
		})
	}
}
