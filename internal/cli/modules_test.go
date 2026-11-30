package cli_test

import (
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/mutation"
	"github.com/tobocop2/beehest/internal/step"
)

// modules is the step module list that a test binary passes to the check and the run commands.
func modules() []step.Module { return []step.Module{flow.StepModule(), mutation.StepModule()} }
