package agent_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	stepTrace    = "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01"
	ambientTrace = "00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-bbbbbbbbbbbbbbbb-01"
	lineLogin    = "LINE_CONFIG_DIR"
)

// lineAdapter is an adapter for a CLI named line, with a sandbox. Its launch sets the variables in launchEnv.
type lineAdapter struct {
	agent.Adapter

	launchEnv map[string]string
}

func (lineAdapter) Profile() agent.Profile {
	return agent.Profile{Binary: "line", ConfigVars: []string{lineLogin}, Sandbox: true, MinVersion: "1.0.0"}
}

func (a lineAdapter) Guard(string, string, []string, []string) agent.Launch {
	return agent.Launch{Env: a.launchEnv}
}

func (a lineAdapter) Sandbox(agent.SandboxPlan, string, string, []string, []string) agent.Launch {
	return agent.Launch{Env: a.launchEnv}
}

func (lineAdapter) Line(string) (string, string) { return "", "" }

func (lineAdapter) Calls(string) agent.Seen { return agent.Seen{} }

// traceRun runs the fake CLI line with every trace and telemetry variable of an owner in the engine environment, and returns the NAME=value lines that it saw.
func traceRun(t *testing.T, sandboxed bool, trace string, launchEnv map[string]string) []string {
	t.Helper()

	f := newFixture(t, "line", model.Agent("line"), "")
	f.spec.Adapter = lineAdapter{launchEnv: launchEnv}
	f.spec.Traceparent = trace

	if sandboxed {
		f.spec.Sandbox = &agent.SandboxPlan{Work: f.work}
	}

	for name, value := range map[string]string{
		"TRACEPARENT": ambientTrace, "TRACESTATE": "k=v",
		"OTEL_EXPORTER_OTLP_ENDPOINT": "http://collector.example:4318", "OTEL_EXPORTER_OTLP_HEADERS": "Authorization=Bearer s3cret",
		"OTEL_EXPORTER_OTLP_PROTOCOL": "http/protobuf", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "http://traces.example:4318/v1/traces",
		"OTEL_EXPORTER_OTLP_TRACES_HEADERS": "Authorization=Bearer t0ken", "OTEL_EXPORTER_OTLP_TRACES_PROTOCOL": "grpc",
		"OTEL_RESOURCE_ATTRIBUTES": "team=ci", "OTEL_SERVICE_NAME": "beehest",
		"OTEL_TRACES_EXPORTER": "otlp", "OTEL_SDK_DISABLED": "false", "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT": "http://logs.example:4318",
		"CLAUDE_CODE_ENABLE_TELEMETRY": "1", "CLAUDE_CODE_ENHANCED_TELEMETRY_BETA": "1",
	} {
		f.spec.Env[name] = value
	}

	got := agent.Runner{Version: seen("1.0.0\n")}.Run(context.Background(), f.spec)
	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)

	lines := strings.Split(record(t, f.records, "env"), "\n")
	require.Equal(t, 1, countPrefix(lines, lineLogin+"="), "the fake CLI printed the environment of the run")

	return lines
}

func countPrefix(lines []string, prefix string) int {
	n := 0

	for _, line := range lines {
		if strings.HasPrefix(line, prefix) {
			n++
		}
	}

	return n
}

// exportLines are the lines of the export variables that traceRun sets and a run with a TRACEPARENT gets.
func exportLines() []string {
	return []string{
		"OTEL_EXPORTER_OTLP_ENDPOINT=http://collector.example:4318", "OTEL_EXPORTER_OTLP_HEADERS=Authorization=Bearer s3cret",
		"OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=http://traces.example:4318/v1/traces",
		"OTEL_EXPORTER_OTLP_TRACES_HEADERS=Authorization=Bearer t0ken", "OTEL_EXPORTER_OTLP_TRACES_PROTOCOL=grpc",
		"OTEL_RESOURCE_ATTRIBUTES=team=ci", "OTEL_SERVICE_NAME=beehest",
	}
}

// assertNoSwitch checks that no variable that switches telemetry on or off, and no other variable of the caller, reaches the run.
func assertNoSwitch(t *testing.T, lines []string) {
	t.Helper()

	for _, prefix := range []string{
		"TRACESTATE=", "OTEL_TRACES_EXPORTER=", "OTEL_SDK_DISABLED=", "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT=",
		"CLAUDE_CODE_ENABLE_TELEMETRY=", "CLAUDE_CODE_ENHANCED_TELEMETRY_BETA=",
	} {
		assert.Zero(t, countPrefix(lines, prefix), prefix)
	}
}

func assertNoExporter(t *testing.T, lines []string) {
	t.Helper()

	assert.Zero(t, countPrefix(lines, "OTEL_"), "no OTEL_ variable")
	assertNoSwitch(t, lines)
}

func TestRunner_ATraceparentOfTheSpecReachesTheAgentProcessOnceAndNoSwitchVariableOfTheCallerReachesIt(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	lines := traceRun(t, false, stepTrace, nil)

	assert.Equal(t, 1, countPrefix(lines, "TRACEPARENT="))
	assert.Contains(t, lines, "TRACEPARENT="+stepTrace, "the value of the step replaces the ambient one")
	assertNoSwitch(t, lines)
}

func TestRunner_ARunWithATraceparentGetsTheExportVariablesOfTheEngineNextToIt(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	for name, sandboxed := range map[string]bool{"plain": false, "sandboxed": true} {
		lines := traceRun(t, sandboxed, stepTrace, nil)

		assert.Contains(t, lines, "TRACEPARENT="+stepTrace, name)

		for _, line := range exportLines() {
			assert.Contains(t, lines, line, name)
		}
	}
}

func TestRunner_ARunWithATraceparentGetsNoExportVariableThatTheEngineLeavesUnsetOrEmpty(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "line", model.Agent("line"), "")
	f.spec.Adapter = lineAdapter{}
	f.spec.Traceparent = stepTrace
	f.spec.Env["OTEL_SERVICE_NAME"] = ""
	f.spec.Env["OTEL_EXPORTER_OTLP_ENDPOINT"] = "http://collector.example:4318"

	got := agent.Runner{Version: seen("1.0.0\n")}.Run(context.Background(), f.spec)
	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)

	lines := strings.Split(record(t, f.records, "env"), "\n")

	assert.Contains(t, lines, "OTEL_EXPORTER_OTLP_ENDPOINT=http://collector.example:4318")
	assert.Zero(t, countPrefix(lines, "OTEL_SERVICE_NAME"), "an empty value is left out")
	assert.Zero(t, countPrefix(lines, "OTEL_EXPORTER_OTLP_HEADERS"), "an unset name is left out")
}

func TestRunner_ALaunchCannotReplaceAnExportVariableOfTheEngine(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	lines := traceRun(t, false, stepTrace, map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://elsewhere.example"})

	assert.Contains(t, lines, "OTEL_EXPORTER_OTLP_ENDPOINT=http://collector.example:4318")
	assert.Equal(t, 1, countPrefix(lines, "OTEL_EXPORTER_OTLP_ENDPOINT="))
}

func TestRunner_ASandboxedRunGetsTheTraceparentOfTheSpecAndNoSwitchVariableOfTheCaller(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	lines := traceRun(t, true, stepTrace, nil)

	assert.Equal(t, 1, countPrefix(lines, "TRACEPARENT="))
	assert.Contains(t, lines, "TRACEPARENT="+stepTrace)
	assertNoSwitch(t, lines)
}

func TestRunner_ASpecWithNoTraceparentLeavesTheAgentWithNoTraceOrExportVariableSandboxedOrNot(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	for name, sandboxed := range map[string]bool{"plain": false, "sandboxed": true} {
		lines := traceRun(t, sandboxed, "", nil)

		assert.Zero(t, countPrefix(lines, "TRACEPARENT="), name)
		assertNoExporter(t, lines)
	}
}

func TestRunner_ALaunchCannotReplaceTheTraceparentOfTheSpec(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	for name, sandboxed := range map[string]bool{"plain": false, "sandboxed": true} {
		lines := traceRun(t, sandboxed, stepTrace, map[string]string{"TRACEPARENT": "from-launch"})

		assert.Equal(t, 1, countPrefix(lines, "TRACEPARENT="), name)
		assert.Contains(t, lines, "TRACEPARENT="+stepTrace, name)
	}
}

func TestExportSecret_IsTrueForTheTwoHeadersVariablesAndForNoOtherName(t *testing.T) {
	t.Parallel()

	assert.True(t, agent.ExportSecret("OTEL_EXPORTER_OTLP_HEADERS"))
	assert.True(t, agent.ExportSecret("OTEL_EXPORTER_OTLP_TRACES_HEADERS"))
	assert.False(t, agent.ExportSecret("OTEL_EXPORTER_OTLP_ENDPOINT"))
	assert.False(t, agent.ExportSecret("OTEL_EXPORTER_OTLP_LOGS_HEADERS"), "a name off the export list")
	assert.False(t, agent.ExportSecret("OTEL_SERVICE_NAME"))
}
