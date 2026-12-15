package seatbelt

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/sandbox"
)

// systemEnv is an environment whose PATH holds the system folders, on macOS and on Linux.
var systemEnv = []string{"PATH=/usr/bin:/bin"}

// invalidPlan holds a deny pattern that is not absolute, so Plan.Check refuses it.
var invalidPlan = sandbox.Plan{DenyRead: []string{"relative/pattern"}}

func TestAdmit_RefusesAnEmptyCommandBeforeCheckingThePlan(t *testing.T) {
	t.Parallel()

	for name, plan := range map[string]sandbox.Plan{"valid_plan": {}, "invalid_plan": invalidPlan} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			program, err := admit(plan, sandbox.Command{Env: systemEnv})

			require.EqualError(t, err, "the sandbox plan has no command")
			assert.Empty(t, program)
		})
	}
}

func TestAdmit_RefusesAPlanWithALoopbackPortOutsideTheRange(t *testing.T) {
	t.Parallel()

	for _, plan := range []sandbox.Plan{{Loopback: []int{0}}, {Loopback: []int{103213}}, {Listen: 65536}} {
		program, err := admit(plan, sandbox.Command{Argv: []string{"sh"}, Env: systemEnv})

		require.ErrorIs(t, err, sandbox.ErrLoopbackPort, "sandbox-exec never gets a port that it cannot read")
		assert.Empty(t, program)
	}
}

func TestAdmit_RefusesAnInvalidPlanBeforeLookingForTheProgram(t *testing.T) {
	t.Parallel()

	program, err := admit(invalidPlan, sandbox.Command{Argv: []string{"beehest-no-such-program"}, Env: systemEnv})

	require.ErrorIs(t, err, sandbox.ErrDenyPattern)
	assert.NotErrorAs(t, err, new(missingProgram), "the plan is refused before the program is looked up")
	assert.Contains(t, err.Error(), "relative/pattern")
	assert.Empty(t, program)
}

func TestAdmit_ReportsAProgramThatThePathDoesNotHoldAsAMissingProgram(t *testing.T) {
	t.Parallel()

	for name, cmd := range map[string]sandbox.Command{
		"a_name_that_the_path_does_not_hold": {Argv: []string{"beehest-no-such-program"}, Env: systemEnv},
		"a_path_that_does_not_exist":         {Argv: []string{"/usr/bin/beehest-no-such-program"}, Env: systemEnv},
		"an_empty_path_finds_nothing":        {Argv: []string{"sh"}, Env: []string{"PATH="}},
		"no_path_finds_nothing":              {Argv: []string{"sh"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			program, err := admit(sandbox.Plan{}, cmd)

			var missing missingProgram

			require.ErrorAs(t, err, &missing)
			assert.Contains(t, err.Error(), cmd.Argv[0])
			assert.Empty(t, program)
		})
	}
}

func TestAdmit_ReturnsThePathOfAProgramThatThePathOfTheCommandHolds(t *testing.T) {
	t.Parallel()

	program, err := admit(sandbox.Plan{}, sandbox.Command{Argv: []string{"sh"}, Env: systemEnv})

	require.NoError(t, err)
	assert.Contains(t, []string{"/usr/bin/sh", "/bin/sh"}, program)
}

func TestAdmit_RefusesAnAppleShimWhenThePlanHoldsNoDeveloperFolder(t *testing.T) {
	t.Parallel()

	require.FileExists(t, shimExample, "the test needs the program that stands for the shims")

	cmd := sandbox.Command{Argv: []string{shimExample}, Env: systemEnv}

	_, err := admit(sandbox.Plan{}, cmd)

	require.Error(t, err)
	assert.NotErrorAs(t, err, new(missingProgram))
	assert.Contains(t, err.Error(), shimExample+" is an Apple developer-tools shim")
	assert.Contains(t, err.Error(), "xcode-select --install")

	program, err := admit(sandbox.Plan{Developer: "/Library/Developer/CommandLineTools"}, cmd)

	require.NoError(t, err, "a plan with a developer folder runs the shim")
	assert.Equal(t, shimExample, program)

	program, err = admit(sandbox.Plan{}, sandbox.Command{Argv: []string{"/bin/sh"}, Env: systemEnv})

	require.NoError(t, err, "a program that is not a shim is never refused")
	assert.Equal(t, "/bin/sh", program)
}

func TestAdmit_RefusesAnInvalidPlanBeforeTheShimRefusal(t *testing.T) {
	t.Parallel()

	require.FileExists(t, shimExample, "the test needs the program that stands for the shims")

	_, err := admit(invalidPlan, sandbox.Command{Argv: []string{shimExample}, Env: systemEnv})

	require.ErrorIs(t, err, sandbox.ErrDenyPattern)
}
