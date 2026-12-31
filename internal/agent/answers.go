package agent

// Answers is the count of the answers that a session holds from a start time on, each answer once.
// Found is true when it holds at least one answer. Whole is true when the count holds every token that the answers used. It is false when an answer
// has no final count, when an answer was still to come, or when the session holds work that the count leaves out, such as the work of a subagent.
type Answers struct {
	Tokens Tokens
	Found  bool
	Whole  bool
}
