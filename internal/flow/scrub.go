package flow

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/workflow"
)

// runRedactor returns the one redactor of an engine or a client. It holds the value of every variable of env whose name marks a secret, and of each export header variable that a run passes to an agent.
// The redactor skips a value shorter than agent.MinSecretLen.
func runRedactor(env map[string]string) func(string) string {
	return agent.Redactor(secretValues(env)...)
}

// secretValues returns the values of the variables of env that mark a secret.
func secretValues(env map[string]string) []string {
	var secrets []string

	for _, name := range secretNames(env) {
		secrets = append(secrets, env[name])
	}

	return secrets
}

// judgedOutputs is the one way that the output of a gate or a gate program gets into a record: its report, its step outputs and the command that ran lose
// the secrets of the run. The failure is a text that a workflow can post, so it holds only what the commands printed, with no login in an address and no
// control character, all removed before the cut.
func (e *Engine) judgedOutputs(passed bool, head, tree, command, report, printed string, steps []GateStep, required []string) map[string]any {
	redact := agent.CutRedactor(secretValues(e.env)...)

	clean := slices.Clone(steps)
	for i := range clean {
		clean[i].Output = redact(clean[i].Output)
	}

	report = redact(report)
	outputs := gateOutputs(passed, head, tree, report, clean, required)

	if !passed {
		shown := func(text string) string { return agent.HideLogins(redact(strings.Map(printable, text))) }
		outputs[failureField] = gateFailure(head, shown(command), clean, shown(printed))
	}

	return outputs
}

// printable drops the control characters, which a terminal reads as commands. A line end and a tab stay.
func printable(r rune) rune {
	if unicode.IsControl(r) && r != '\n' && r != '\t' {
		return -1
	}

	return r
}

// secretNames returns the names of the variables of env that mark a secret and hold a value, sorted.
func secretNames(env map[string]string) []string {
	var names []string

	for name, value := range env {
		if value != "" && (workflow.SecretEnv(name, value) || agent.ExportSecret(name)) {
			names = append(names, name)
		}
	}

	slices.Sort(names)

	return names
}

// warnShortSecrets logs one warning for each secret variable whose value is too short to redact. The warning names the variable and never the value.
func warnShortSecrets(logger *slog.Logger, env map[string]string) {
	for _, name := range secretNames(env) {
		if len(env[name]) < agent.MinSecretLen {
			logger.Warn("the value of a secret variable is shorter than the minimum, so beehest does not remove it from the output", "variable", name, "minimum_bytes", agent.MinSecretLen)
		}
	}
}

// redactedCommands runs the programs of command calls and removes the secrets of the run from what they print.
// track gives the context that records the programs that start on this machine, and the function that forgets them.
type redactedCommands struct {
	inner  commands
	redact func(string) string
	track  func(ctx context.Context) (context.Context, func())
}

// HostJobs passes the host job runner of the inner commands on. The engine removes the secrets from the output of a host job in awaitHostJob.
func (c redactedCommands) HostJobs() HostJobRunner { return c.inner.HostJobs() } //nolint:ireturn // the commands contract of the engine returns the interface

func (c redactedCommands) Run(ctx context.Context, request CommandRequest) (CommandOutput, error) {
	tracked, forget := c.track(ctx)
	defer forget()

	out, err := c.inner.Run(tracked, request)
	out.Stdout, out.Stderr = c.redact(out.Stdout), c.redact(out.Stderr)

	return out, err
}

// scrubbedError is a step error whose text has no secret. It keeps the cause for errors.Is and errors.As.
type scrubbedError struct {
	text  string
	cause error
}

func (s *scrubbedError) Error() string { return s.text }

func (s *scrubbedError) Unwrap() error { return s.cause }

// scrub returns err with the secrets removed from its text. DBOS stores the text of a step error in the database, so the redaction of the log does not cover it.
func (e *Engine) scrub(err error) error {
	if err == nil {
		return nil
	}

	text := e.redact(err.Error())
	if text == err.Error() {
		return err
	}

	return &scrubbedError{text: text, cause: err}
}

// stepKey is the run id and the step id of the step that ctx belongs to, joined by a colon. A step that runs again after a crash has the same key.
// A context that is outside a run has no key.
func stepKey(ctx context.Context) string {
	step, _ := ctx.(dbos.Context) //nolint:errcheck // a context that is no step reads as nil, and nil has no run
	run, runErr := dbos.GetWorkflowID(step)
	id, idErr := dbos.GetStepID(step)

	if runErr != nil || idErr != nil {
		return ""
	}

	key := run + ":" + strconv.Itoa(id)
	if state := stateID(ctx); state != "" {
		key += ":" + state
	}

	return key
}

// withJobKey returns the context of a step with the job key. It stays a step context, so the readers of the run in the step body still find it.
func withJobKey(ctx context.Context, key string) context.Context {
	step, _ := ctx.(dbos.Context) //nolint:errcheck // the workflow library runs every step body with a DBOS context

	return dbos.From(step, host.WithJobKey(step, key))
}

// withPlace returns the context of a step with the place of its call in the queue. It stays a step context, as withJobKey does.
func withPlace(ctx context.Context, place uint) context.Context {
	step, _ := ctx.(dbos.Context) //nolint:errcheck // the workflow library runs every step body with a DBOS context

	return dbos.From(step, host.WithPlace(step, place))
}

// runStep runs fn as the step name, with its error redacted, and records the failure of a step whose record the store refused.
func runStep[T any](e *Engine, ctx dbos.Context, name string, fn func(context.Context) (T, error), opts ...dbos.StepOption) (T, error) { //nolint:ireturn // the step returns the caller's own type
	var (
		ran bool
		own error
	)

	out, err := dbos.RunAsStep(ctx, func(c context.Context) (T, error) {
		out, fnErr := fn(withJobKey(c, stepKey(c)))
		e.adviseMissingCommit(fnErr, workflowID(ctx))

		ran, own = true, e.scrub(fnErr)

		return out, own
	}, append([]dbos.StepOption{dbos.WithStepName(name)}, opts...)...)
	if err != nil && ran && ctx.Err() == nil && !errors.Is(err, own) {
		e.recordRefusedStep(ctx, name, err)
	}

	return out, err
}

// recordRefusedStep records refused as the failure of the step name, in a step of the same name at the next step id.
func (e *Engine) recordRefusedStep(ctx dbos.Context, name string, refused error) {
	failure := e.scrub(refused)

	_, err := dbos.RunAsStep(ctx, func(context.Context) (struct{}, error) { return struct{}{}, failure }, dbos.WithStepName(name))
	if err != failure { //nolint:errorlint // a DBOS error matches any error of its code under errors.Is, and only the recorded failure itself is a success
		e.logger.Warn("cannot record the failure of a step whose record the store refused; beehest resume of this run can fail at this step", "step", name, "error", err)
	}
}
