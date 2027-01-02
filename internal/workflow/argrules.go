package workflow

import (
	"errors"
	"fmt"
	"regexp"
	"slices"

	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/ciruns"
	"github.com/tobocop2/beehest/internal/model"
)

// The functions of this file own the rules for the text and list arguments of the command, sandbox and item builtins.
// The run and the check both call them.

// NotEmpty returns an error that names the argument when its value is empty.
func NotEmpty(name, value string) error {
	if value == "" {
		return errors.New(name + " must not be empty")
	}

	return nil
}

// filledRule is the rule of a text keyword that must not be empty.
func filledRule(name string) func(starlark.Value) error {
	return func(v starlark.Value) error {
		text, _ := starlark.AsString(v) // the unpack check has refused a value that is not text

		return NotEmpty(name, text)
	}
}

// filled is a required text keyword that must not be empty.
func filled(name string) Param {
	return Param{Name: name, Kind: KindText, Required: true, Rule: filledRule(name)}
}

// fullCommitID matches a full commit id: 40 lower-case hexadecimal digits.
var fullCommitID = regexp.MustCompile(`^[0-9a-f]{40}$`)

// FullCommitID returns an error that names the argument when its value is not a full 40-character commit id.
func FullCommitID(name, value string) error {
	if !fullCommitID.MatchString(value) {
		return fmt.Errorf("%s must be a full 40-character commit id of lower-case hexadecimal digits", name)
	}

	return nil
}

// fullCommit is a required text keyword that must be a full commit id.
func fullCommit(name string) Param {
	return Param{Name: name, Kind: KindText, Required: true, Rule: func(v starlark.Value) error {
		text, _ := starlark.AsString(v) // the unpack check has refused a value that is not text

		return FullCommitID(name, text)
	}}
}

// ReviewEventWords lists the values of the event argument of a pr_review call.
func ReviewEventWords() []string {
	var words []string

	for _, event := range model.ReviewEvents() {
		words = append(words, string(event))
	}

	return words
}

// EditText is the rule of the text keywords of a pr_edit call: it gives a title or a body, and an expected text needs the text that it guards.
// The check and the run pass whether each keyword has a non-empty text.
func EditText(title, body, expectTitle, expectBody bool) error {
	switch {
	case !title && !body:
		return errors.New("pr_edit: give title, body or both")
	case expectBody && !body:
		return errors.New("pr_edit: expect_body needs body")
	case expectTitle && !title:
		return errors.New("pr_edit: expect_title needs title")
	}

	return nil
}

// TagKeywords is the rule of the keywords of an issue_edit call: it gives at least one of add, remove, milestone and copy_from.
// The check and the run pass whether each keyword gives something to change.
func TagKeywords(add, remove, milestone, copyFrom bool) error {
	if !add && !remove && !milestone && !copyFrom {
		return errors.New("issue_edit: give add, remove, milestone or copy_from")
	}

	return nil
}

// The keywords of gate and preflight that a rule ties together, and the keyword host of command and gate.
const (
	hostKeyword      = "host"
	baseKeyword      = "base"
	stackedOnKeyword = "stacked_on"
	// buildHost is the only value of the keyword host of command and gate.
	buildHost = "build"
)

// HostWord is the rule of the keyword host of command and gate: it is empty for this machine, or "build" for the build host of the project.
func HostWord(host string) error {
	if host == "" || host == buildHost {
		return nil
	}

	return fmt.Errorf("host is %q. The only value is \"build\", the build host of the project. Write host = \"build\", or remove host", host)
}

// hostRule is HostWord for a literal value.
func hostRule(v starlark.Value) error {
	host, _ := starlark.AsString(v) // the unpack check has refused a value that is not text

	return HostWord(host)
}

// GateProgramOnly is the rule that timeout and host of a gate call need run. With no program the gate of the project runs, which reads neither.
func GateProgramOnly(hasRun, hasTimeout, hasHost bool) error {
	switch {
	case hasRun:
		return nil
	case hasTimeout:
		return errors.New("gate: timeout limits the program in run, and the call gives no run. Add run = [...] to the call, or remove timeout")
	case hasHost:
		return errors.New("gate: host says where the program in run runs, and the call gives no run. Add run = [...] to the call, or remove host")
	}

	return nil
}

// StackedOnNeedsBase is the rule that preflight reads stacked_on with base only.
func StackedOnNeedsBase(hasStackedOn, hasBase bool) error {
	if hasStackedOn && !hasBase {
		return errors.New("preflight: stacked_on is read with base only. Add base = ... to the call, or remove stacked_on")
	}

	return nil
}

// ThreadStates lists the values of the state argument of a pr_feedback call.
func ThreadStates() []string { return []string{"unresolved", "resolved", "all"} }

// CISweepKinds lists the values of the kind argument of a ci_sweep call: the kinds of branch that ciruns.Decide knows.
func CISweepKinds() []string { return []string{ciruns.Lane, ciruns.Integration, ciruns.Trunk} }

// EnvAssignments reads the env dict of a command or write call as NAME=value pairs, sorted by name. An absent dict is empty.
func EnvAssignments(v starlark.Value) ([]string, error) {
	dict, ok := Optional[*starlark.Dict](v)
	if !ok {
		return nil, errors.New("env must be a dict of strings. Write env = {\"NAME\": \"value\"}")
	}

	if dict == nil {
		return nil, nil
	}

	return envPairs(dict)
}

// envPairs makes the sorted NAME=value pairs of an env dict.
func envPairs(dict *starlark.Dict) ([]string, error) {
	var pairs []string

	for _, pair := range dict.Items() {
		assignment, err := envAssignment(pair[0], pair[1])
		if err != nil {
			return nil, err
		}

		pairs = append(pairs, assignment)
	}

	slices.Sort(pairs)

	return pairs, nil
}

// envAssignment makes one NAME=value pair of an env dict.
func envAssignment(key, val starlark.Value) (string, error) {
	name, nameOK := starlark.AsString(key)
	value, valueOK := starlark.AsString(val)

	switch {
	case !nameOK || !valueOK:
		return "", fmt.Errorf("env must hold strings only, and %s is not. Write the value in quotes", key)
	case ReservedEnvName(name):
		return "", fmt.Errorf("env cannot set `%s`. %s", name, ReservedEnvAdvice())
	case name == model.SSHAgentVar:
		return "", agentSocketError(name)
	}

	return name + "=" + value, nil
}

// agentSocketError is the refusal of the SSH agent variable in the env of a call. No step gets the agent of the owner.
func agentSocketError(name string) error {
	return fmt.Errorf("env cannot set `%s`. No step gets the SSH agent of the owner. Remove it", name)
}

// AgentSocketRead returns the refusal of a read of the SSH agent variable by the env builtin, and nil for any other name.
// With it no workflow value can carry the path of the socket.
func AgentSocketRead(name string) error {
	if name != model.SSHAgentVar {
		return nil
	}

	return fmt.Errorf("env cannot read `%s`. No step gets the SSH agent of the owner. Remove the call", name)
}

// patchNamePattern is the text of a patch name: the name ends in the step name DBOS.patch-<name>, so it holds no character that a step name uses as a separator.
var patchNamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]*$`)

// CheckPatchName refuses a patch name that is empty or holds a character other than a letter, a digit, a dot, a dash or an underscore.
func CheckPatchName(name string) error {
	if err := NotEmpty(nameKeyword, name); err != nil {
		return err
	}

	if !patchNamePattern.MatchString(name) {
		return fmt.Errorf("name %q holds a character other than a letter, a digit, a dot, a dash or an underscore", name)
	}

	return nil
}

// patchNameRule is the rule of the name argument of the patched builtin.
func patchNameRule(v starlark.Value) error {
	name, _ := starlark.AsString(v) // the unpack check has refused a value that is not text

	return CheckPatchName(name)
}

// ChainEndedLabel is the name of the host_teardown step that the engine records for its own stop of a host. A resume reads that step as no work of the workflow file, so no call has this name.
const ChainEndedLabel = "chain-ended"

// CheckTeardownName refuses the name of the step that the engine records for its own stop of a host.
func CheckTeardownName(name string) error {
	if name == ChainEndedLabel {
		return fmt.Errorf("name %q belongs to the engine. Use another name", name)
	}

	return nil
}

// teardownNameRule is the rule of the name argument of host_teardown.
func teardownNameRule(v starlark.Value) error {
	name, _ := starlark.AsString(v) // the unpack check has refused a value that is not text

	return CheckTeardownName(name)
}

// leaseKeyword is the keyword of lease_take and lease_release that names the lease.
const leaseKeyword = "lease"

// leaseNamePattern is the text of a lease name. The name is a part of the id of the run that holds the lease, so it holds no separator of a step name.
var leaseNamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]*$`)

// CheckLeaseName refuses a lease name that is empty or holds a character other than a letter, a digit, a dot, a dash or an underscore.
func CheckLeaseName(name string) error {
	if err := NotEmpty(leaseKeyword, name); err != nil {
		return err
	}

	if !leaseNamePattern.MatchString(name) {
		return fmt.Errorf("lease %q holds a character other than a letter, a digit, a dot, a dash or an underscore", name)
	}

	return nil
}

// leaseNameRule is the rule of the lease argument of lease_take and lease_release.
func leaseNameRule(v starlark.Value) error {
	name, _ := starlark.AsString(v) // the unpack check has refused a value that is not text

	return CheckLeaseName(name)
}

// envReadRule is the rule of the name argument of the env builtin.
func envReadRule(v starlark.Value) error {
	name, _ := starlark.AsString(v) // the unpack check has refused a value that is not text

	return AgentSocketRead(name)
}

func envRule(v starlark.Value) error {
	_, err := EnvAssignments(v)

	return err
}

// NetworkDomains reads the network list of a sandbox call: domain names.
func NetworkDomains(v starlark.Value) ([]string, error) {
	domains, err := Words("network", v)
	if err != nil {
		return nil, err
	}

	return domains, model.CheckNetwork(domains)
}

func networkRule(v starlark.Value) error {
	_, err := NetworkDomains(v)

	return err
}
