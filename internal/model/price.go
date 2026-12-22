package model

// Price is the dollars for one million tokens of one model. CachedInput is the price of an input token that the provider served from its cache;
// 0 means there is no separate price, and an estimate then charges the input price for those tokens.
type Price struct {
	Input       float64 `json:"input"`
	CachedInput float64 `json:"cached_input"`
	Output      float64 `json:"output"`
}

// Free says whether the model costs nothing: the input, cached input and output prices are all 0.
func (p Price) Free() bool { return p == Price{} }
