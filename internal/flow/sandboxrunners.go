package flow

import (
	"fmt"
	"strings"
)

// noSandboxRemedy stands in each refusal whose remedy is to run the step with no sandbox.
const noSandboxRemedy = `sandbox = "off"`

// ownSandboxAdvice is the second half of that remedy for a call whose own sandbox keyword gives the step its sandbox, which no setting of the project takes away.
const ownSandboxAdvice = " The call sets sandbox itself, so to run it with no sandbox, also remove the sandbox keyword of the call."

// checkRunners refuses the call when a runner that is known before the render step cannot run it: for its skill, or for the sandbox of the step.
func (s *script) checkRunners(a *agentArgs, login string) error {
	if err := s.checkSkillLines(a.skill, login, a.runner, a.fallback.Runner); err != nil {
		return err
	}

	return s.checkSandboxRunners(a)
}

// checkSandboxRunners refuses the call when the sandbox of the step stops its runner or its fallback runner, before the render step and any agent start.
// It does nothing for an engine whose deps have no SandboxCheck. A call that resumes a session has no fallback.
func (s *script) checkSandboxRunners(a *agentArgs) error {
	check := s.e.deps.SandboxCheck
	if check == nil {
		return nil
	}

	own := "the runner " + a.runner + " cannot run this step"
	if a.runner == "" {
		own = "no runner of the config can run this step"
	}

	if err := a.sandboxRefused(own, check(a.runner, a.box != nil)); err != nil || !a.fallbackActive() {
		return err
	}

	return a.sandboxRefused("the fallback runner "+a.fallback.Runner+" cannot run this step", check(a.fallback.Runner, a.box != nil))
}

// sandboxRefused is the error of a call that starts with what, for the reason why. An empty why is no error.
func (a agentArgs) sandboxRefused(what, why string) error {
	if why == "" {
		return nil
	}

	if a.box != nil && a.sandbox.set && strings.Contains(why, noSandboxRemedy) {
		why = strings.TrimSuffix(why, ".") + "." + ownSandboxAdvice
	}

	return fmt.Errorf("%s: %s", what, why)
}
