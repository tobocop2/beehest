package agent

// Spend is the cost of one run, or the sum of several runs, together with what is known about it. Every place that shows, records or sums a cost holds
// a Spend, so no place can drop a mark. The JSON keys are the output names of an agent call.
//
// Cost is the dollars. Estimated is true when some of them are an estimate that beehest made from the tokens and the price table, not a cost that the CLI reported.
// Unknown is true when some run used tokens of a model that has no price: Cost then holds no dollars for that run, and is not the cost of it. A run that
// cost nothing has neither mark.
//
// Unreadable is true when a recorded cost cannot be read, which also sets Unknown. It names the cause of an unknown cost, and no record holds it.
//
// The four token counts are disjoint, as the CLI reports them: InputTokens is the input that no cache served, CacheReadTokens and CacheWriteTokens are the cached
// input, and OutputTokens is every output token, thinking and reasoning included. They have no effect on the cost or its marks.
type Spend struct {
	Cost             float64 `json:"cost_usd,omitempty"`
	Estimated        bool    `json:"cost_estimated,omitempty"`
	Unknown          bool    `json:"cost_unknown,omitempty"`
	InputTokens      int64   `json:"input_tokens,omitempty"`
	OutputTokens     int64   `json:"output_tokens,omitempty"`
	CacheReadTokens  int64   `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int64   `json:"cache_write_tokens,omitempty"`
	Unreadable       bool    `json:"-"`
}

// Plus is the sum of two spends: the dollars and the token counts add, and each mark is set when either side sets it.
func (s Spend) Plus(other Spend) Spend {
	return Spend{
		Cost: s.Cost + other.Cost, Estimated: s.Estimated || other.Estimated, Unknown: s.Unknown || other.Unknown, Unreadable: s.Unreadable || other.Unreadable,
		InputTokens: s.InputTokens + other.InputTokens, OutputTokens: s.OutputTokens + other.OutputTokens,
		CacheReadTokens: s.CacheReadTokens + other.CacheReadTokens, CacheWriteTokens: s.CacheWriteTokens + other.CacheWriteTokens,
	}
}

// WithTokens returns the spend with the four counts of the tokens set. Input of the tokens holds the cached tokens, so the counts of the spend are the disjoint parts.
func (s Spend) WithTokens(t Tokens) Spend {
	s.InputTokens = max(t.Input-t.CachedInput-t.CacheWrite, 0)
	s.OutputTokens = t.Output
	s.CacheReadTokens = t.CachedInput
	s.CacheWriteTokens = t.CacheWrite

	return s
}
