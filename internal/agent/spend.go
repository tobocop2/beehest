package agent

// Spend is the cost of one run, or the sum of several runs, together with what is known about it. Every place that shows, records or sums a cost holds
// a Spend, so no place can drop a mark. The JSON keys are the output names of an agent call.
//
// Cost is the dollars. Estimated is true when some of them are an estimate and not a cost that the CLI reported: from the tokens and the price table, or the cost cap of a run that ended with no report.
// Unknown is true when some run used tokens of a model that has no price, or ended with no report and had no cost cap: Cost then holds no dollars for that run, and is not
// the cost of it. A run that cost nothing has neither mark.
//
// Tokens is the token count of the run or the sum. Its JSON keys are the output names of an agent call too.
// Counted is true when the CLI reported a token count, so a run that reported none differs from a run that reported 0. A sum is counted when any run is.
//
// Unreadable is true when a recorded cost cannot be read, which also sets Unknown. It names the cause of an unknown cost, and no record holds it.
type Spend struct {
	Cost       float64 `json:"cost_usd,omitempty"`
	Estimated  bool    `json:"cost_estimated,omitempty"`
	Unknown    bool    `json:"cost_unknown,omitempty"`
	Counted    bool    `json:"tokens_counted,omitempty"`
	Unreadable bool    `json:"-"`
	// Partial is true for a run with no report of its whole cost: one that beehest stopped after an earlier report, or one with no result line
	// whose count of tokens is not whole or has no price. Cost is then only a lower bound.
	Partial bool `json:"-"`
	// Firm is, in a sum that is estimated, the dollars that are no estimate. Rough gives the rest.
	Firm float64 `json:"-"`

	Tokens
}

// LowerCap returns the lower of two caps in dollars, where 0 means no cap. The cap of a step can lower the global cap and never raise it.
func LowerCap(global, step float64) float64 {
	if global <= 0 {
		return step
	}

	if step <= 0 {
		return global
	}

	return min(global, step)
}

// Rough is the dollars of the spend that are an estimate or a cost cap, and no reported cost.
func (s Spend) Rough() float64 {
	if !s.Estimated {
		return 0
	}

	return s.Cost - s.Firm
}

// Plus is the sum of two spends: the dollars and the tokens add, and each mark is set when either side sets it.
func (s Spend) Plus(other Spend) Spend {
	sum := Spend{Cost: s.Cost + other.Cost, Tokens: s.Add(other.Tokens), Counted: s.Counted || other.Counted, Estimated: s.Estimated || other.Estimated, Unknown: s.Unknown || other.Unknown, Unreadable: s.Unreadable || other.Unreadable}
	if sum.Estimated {
		sum.Firm = sum.Cost - s.Rough() - other.Rough()
	}

	return sum
}
