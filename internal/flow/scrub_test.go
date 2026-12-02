package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRunRedactor_RemovesTheValueOfAnExportHeadersVariable(t *testing.T) {
	t.Parallel()

	redact := runRedactor(map[string]string{
		"OTEL_EXPORTER_OTLP_HEADERS":        "Authorization=Bearer abcdefgh1",
		"OTEL_EXPORTER_OTLP_TRACES_HEADERS": "Authorization=Bearer abcdefgh2",
		"OTEL_EXPORTER_OTLP_ENDPOINT":       "http://collector.example:4318",
	})

	assert.Equal(t, "a [redacted] b [redacted] c", redact("a Authorization=Bearer abcdefgh1 b Authorization=Bearer abcdefgh2 c"))
	assert.Equal(t, "http://collector.example:4318", redact("http://collector.example:4318"), "the endpoint is not a secret")
}

func TestEngine_TheRedactorOfAnEngineRemovesBothExportHeadersValuesAndKeepsTheEndpoint(t *testing.T) {
	t.Parallel()

	const headers, traceHeaders = "Authorization=Bearer headers1235", "x-api-key=traces1235,tenant=acme"

	h := newHarness(t)
	h.opts.Env = map[string]string{"OTEL_EXPORTER_OTLP_HEADERS": headers, "OTEL_EXPORTER_OTLP_TRACES_HEADERS": traceHeaders, "OTEL_EXPORTER_OTLP_ENDPOINT": "http://collector.example:4318"}
	engine := h.engine(t)

	assert.Equal(t, "a [redacted] b [redacted] c", engine.redact("a "+headers+" b "+traceHeaders+" c"))
	assert.Equal(t, "http://collector.example:4318", engine.redact("http://collector.example:4318"), "the endpoint is not a secret")
	assert.Equal(t, "token headers1235", engine.redact("token headers1235"), "the redactor removes the whole value only, not a part of it alone")
}

func TestEngine_AnExportHeadersValueUnderEightBytesStaysAndTheStartNamesItsVariableWithoutTheValue(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.opts.Env = map[string]string{"OTEL_EXPORTER_OTLP_HEADERS": "k=v1235"}
	engine := h.engine(t)

	assert.Equal(t, "sent k=v1235", engine.redact("sent k=v1235"), "a value under the minimum stays in the output")

	text := logText(t, h)
	assert.Contains(t, text, "OTEL_EXPORTER_OTLP_HEADERS")
	assert.NotContains(t, text, "k=v1235", "the warning never holds the value")
}
