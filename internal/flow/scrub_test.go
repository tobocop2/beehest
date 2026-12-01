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
