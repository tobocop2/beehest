package agent

// Answers is the count of the answers that a session holds from a start time on, each answer once.
// Found is true when it holds at least one answer. Whole is true when the count holds every token that the answers used. It is false when an answer
// has no final count, when an answer was still to come, when the answers come from more than one model, or when the session holds work that the count
// leaves out, such as the work of a subagent.
type Answers struct {
	Tokens Tokens
	// WriteSurcharge is the input tokens to pay on top of Tokens, because a write to the cache costs more than an input token.
	WriteSurcharge int64
	// Model is the model of the answers, or "" when they name none or more than one.
	Model string
	Found bool
	Whole bool
}

// Priced is the tokens to price: the counted ones and the surcharge of the cache writes.
func (a Answers) Priced() Tokens {
	tokens := a.Tokens
	tokens.Input += a.WriteSurcharge

	return tokens
}
