package cli_test

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
)

// postgresEnvironment points the rig at a Postgres address that no server answers. The pool opens its connections on demand, so the commands of these tests never dial it.
func postgresEnvironment(env map[string]string) {
	address := url.URL{Scheme: "postgres", User: url.UserPassword("beehest", "secret"), Host: "127.0.0.1:1", Path: "/none"}
	env["BEEHEST_DATABASE_URL"] = address.String()
}

func TestGate_TheCommandKeepsThePoolOfTheDatabaseOpenForTheOwnerCommandAndClosesItWhenItEnds(t *testing.T) {
	t.Parallel()

	rig := newOwnRig(t)
	postgresEnvironment(rig.env)

	code, _, stderr := rig.run(t.Context(), "gate", "--own-program", "7")

	require.Equal(t, 0, code, stderr)
	require.NoError(t, rig.poolDuring, "the client of the gate command closed before the owner command, and the owner command still has the pool")

	_, err := rig.owned.Pool(t.Context())
	require.ErrorContains(t, err, "closed", "the command closes the pool once, when it ends")
}

func TestCommands_ACommandThatOpensAClientOrAnEngineOnOneDatabaseClosesItsPoolOnceWhenItEnds(t *testing.T) {
	t.Parallel()

	for _, command := range [][]string{{"run", "12"}, {"status"}} {
		t.Run(command[0], func(t *testing.T) {
			t.Parallel()

			rig := newRig(t)
			postgresEnvironment(rig.env)

			code, _, stderr := rig.execute(t.Context(), command...)
			require.Equal(t, 0, code, stderr)

			_, err := rig.options.Database.Pool(t.Context())
			require.ErrorContains(t, err, "closed")
		})
	}
}
