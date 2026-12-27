package opencode_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/opencode"
)

func TestCalls_ARecordedRefusalOf2xIsAProviderLimitWithTheWordsAndTheResetTimeOfTheProvider(t *testing.T) {
	t.Parallel()

	const (
		quota = "You exceeded your current quota, please check your plan and billing details."
		rate  = "Rate limit reached for requests per min (RPM): Limit 3, Used 3. Please try again in 20s."
		usage = "You have reached your usage limit. It resets at 2027-01-01T00:00:00Z."
	)

	lines := fixtureLines(t, "limits-2x.jsonl")
	require.Len(t, lines, 6)

	dated := opencode.New().Calls(lines[0])
	require.NotNil(t, dated.Limit)
	assert.Equal(t, agent.LimitProvider, dated.Limit.Kind)
	assert.Equal(t, quota, dated.Limit.Said)
	assert.Equal(t, 5*time.Hour, dated.Limit.ResetsAt.Sub(lineTime(t, lines[0])), "the header said 18000 seconds")

	for at, said := range map[int]string{1: quota, 2: usage, 3: quota, 4: rate} {
		seen := opencode.New().Calls(lines[at])

		assert.Equal(t, &agent.Limit{Kind: agent.LimitProvider, Said: said}, seen.Limit, lines[at])
		assert.Equal(t, said, seen.Failed, "the error stays, so a run that a limit stopped is no run that went on")
	}

	wrongKey := opencode.New().Calls(lines[5])
	assert.Nil(t, wrongKey.Limit, "no wait cures a wrong key")
	assert.Contains(t, wrongKey.Failed, "Incorrect API key provided")
}

func TestCalls_ARecordedRefusalOf1xIsALimitFromThePluginOrFromTheStatus(t *testing.T) {
	t.Parallel()

	const (
		quota = "You exceeded your current quota, please check your plan and billing details."
		rate  = "Rate limit reached for requests per min (RPM): Limit 3, Used 3. Please try again in 20s."
		busy  = "The model is overloaded. Please try again later."
	)

	lines := fixtureLines(t, "limits-1x.jsonl")
	require.Len(t, lines, 6)

	for at, want := range []struct {
		said string
		wait time.Duration
	}{{quota, 5 * time.Hour}, {rate, time.Hour}} {
		seen := opencode.New().Calls(lines[at])

		require.NotNil(t, seen.Limit, lines[at])
		assert.Equal(t, agent.LimitProvider, seen.Limit.Kind)
		assert.Equal(t, want.said, seen.Limit.Said)
		assert.WithinDuration(t, lineTime(t, lines[at]).Add(want.wait), seen.Limit.ResetsAt, time.Second, "the plugin printed the wait of the header")
	}

	for at, want := range map[int]*agent.Limit{
		2: {Kind: agent.LimitProvider, Said: rate}, 3: {Kind: agent.LimitProvider, Said: quota}, 4: {Kind: agent.LimitOverload, Said: busy},
	} {
		assert.Equal(t, want, opencode.New().Calls(lines[at]).Limit, lines[at])
	}

	wrongKey := opencode.New().Calls(lines[5])
	assert.Nil(t, wrongKey.Limit, "no wait cures a wrong key")
	assert.Contains(t, wrongKey.Failed, "Incorrect API key provided")
}

func TestCalls_AnErrorIsALimitByItsTypeOrItsStatus(t *testing.T) {
	t.Parallel()

	provider, overload := &agent.Limit{Kind: agent.LimitProvider, Said: "m"}, &agent.Limit{Kind: agent.LimitOverload, Said: "m"}

	for name, tc := range map[string]struct {
		err  string
		want *agent.Limit
	}{
		"1.x status 429":          {`{"name":"APIError","data":{"message":"m","statusCode":429}}`, provider},
		"1.x status 402":          {`{"name":"APIError","data":{"message":"m","statusCode":402}}`, provider},
		"1.x status 503":          {`{"name":"APIError","data":{"message":"m","statusCode":503}}`, overload},
		"1.x status 401":          {`{"name":"APIError","data":{"message":"m","statusCode":401}}`, nil},
		"1.x status 500":          {`{"name":"APIError","data":{"message":"m","statusCode":500}}`, nil},
		"1.x no status":           {`{"name":"UnknownError","data":{"message":"m"}}`, nil},
		"2.x status 529":          {`{"type":"provider.internal","message":"m","status":529}`, overload},
		"2.x status 500":          {`{"type":"provider.internal","message":"m","status":500}`, nil},
		"2.x free limit":          {`{"type":"provider.free-limit","message":"m"}`, provider},
		"2.x plan limit":          {`{"type":"provider.chatgpt-limit","message":"m"}`, provider},
		"2.x workspace limit":     {`{"type":"provider.chatgpt-workspace-limit","message":"m"}`, provider},
		"2.x no network":          {`{"type":"provider.transport","message":"m"}`, nil},
		"a status that is a text": {`{"type":"provider.unknown","message":"m","status":"429"}`, nil},
		"an error that is a text": {`"rate limit"`, nil},
	} {
		seen := opencode.New().Calls(`{"type":"error","timestamp":1798293818102,"error":` + tc.err + `}`)

		assert.Equal(t, tc.want, seen.Limit, name)
		assert.NotEmpty(t, seen.Failed, name)
		assert.False(t, seen.Invalid, name)
	}
}

func TestCalls_OnlyAWaitThatAStepCanUseIsAResetTime(t *testing.T) {
	t.Parallel()

	for wait, want := range map[string]time.Duration{
		"-5": 0, "2000": 0, "59999": 0, "60000": time.Minute, "3600000": time.Hour, "2678400000": 31 * 24 * time.Hour, "2678400001": 0, "1e300": 0, `"soon"`: 0,
	} {
		line := `{"type":"error","timestamp":1798293818102,"error":{"type":"provider.rate-limit","message":"m","retryAfterMs":` + wait + `}}`
		limit := opencode.New().Calls(line).Limit

		require.NotNil(t, limit, wait)

		if want == 0 {
			assert.Zero(t, limit.ResetsAt, "%s: the step backs off", wait)

			continue
		}

		assert.Equal(t, want, limit.ResetsAt.Sub(lineTime(t, line)), wait)
	}

	busy := opencode.New().Calls(`{"type":"error","timestamp":1798293818102,"error":{"type":"provider.internal","message":"m","status":503,"retryAfterMs":7200000}}`)
	assert.Equal(t, agent.LimitProvider, busy.Limit.Kind, "a busy provider that names a time is waited for until then")
	assert.False(t, busy.Limit.ResetsAt.IsZero())

	for _, status := range []string{"", `,"status":500`} {
		failed := opencode.New().Calls(`{"type":"error","timestamp":1798293818102,"error":{"type":"provider.internal","message":"m"` + status + `,"retryAfterMs":7200000}}`)
		assert.Nil(t, failed.Limit, "a server error is no limit, whatever wait it names")
	}

	for _, stamp := range []string{"", `"timestamp":"2026-12-26T14:00:00Z",`} {
		seen := opencode.New().Calls(`{"type":"error",` + stamp + `"error":{"type":"provider.quota","message":"m","retryAfterMs":7200000}}`)

		assert.Equal(t, &agent.Limit{Kind: agent.LimitProvider, Said: "m"}, seen.Limit, "a line with no time in milliseconds gives no reset time, and stays valid")
	}
}
