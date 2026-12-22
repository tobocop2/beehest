package agent

import (
	"bytes"
	_ "embed" // the price table is a data file in this folder
	"encoding/json"
	"fmt"
	"maps"

	"github.com/tobocop2/beehest/internal/model"
)

// tokensPerPrice is the number of tokens that a price in the table covers.
const tokensPerPrice = 1_000_000

// priceData is the price table that ships with beehest. A person updates it by hand. Its rows are estimates, never a bill.
//
//go:embed prices.json
var priceData []byte

// Prices maps a model name to its price. It estimates the cost of a run of a CLI that reports tokens and no dollars.
type Prices struct {
	Models map[string]model.Price `json:"models"`
}

// ParsePrices reads a price table. It refuses an unknown field, a negative price and a row with no output price, so a typo never turns into a wrong estimate.
func ParsePrices(raw []byte) (Prices, error) {
	var prices Prices

	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&prices); err != nil {
		return Prices{}, fmt.Errorf("read the price table: %w", err)
	}

	for name, price := range prices.Models {
		if price.Input < 0 || price.CachedInput < 0 || price.Output <= 0 {
			return Prices{}, fmt.Errorf("read the price table: the model %q needs a positive output price and no negative price", name)
		}
	}

	return prices, nil
}

// DefaultPrices returns the price table that ships with beehest. A test reads the file, so it always parses; a table that did not parse would give no estimate.
func DefaultPrices() Prices {
	prices, _ := ParsePrices(priceData) //nolint:errcheck // a test parses the same file

	return prices
}

// With returns the table with the declared rows on top of its own.
func (p Prices) With(declared map[string]model.Price) Prices {
	models := map[string]model.Price{}
	maps.Copy(models, p.Models)
	maps.Copy(models, declared)

	return Prices{Models: models}
}

// Has says whether the table holds a price for the model.
func (p Prices) Has(name string) bool {
	_, known := p.Models[name]

	return known
}

// Estimate returns the dollars that the tokens cost for the model, and false when it has no price for the model or the run used no tokens.
// The estimate never guesses: an unknown model gives no number.
func (p Prices) Estimate(name string, tokens Tokens) (float64, bool) {
	price, known := p.Models[name]
	if !known || tokens == (Tokens{}) {
		return 0, false
	}

	cached := max(tokens.CachedInput, 0)

	cachedPrice := price.CachedInput
	if cachedPrice == 0 {
		cachedPrice = price.Input
	}

	fresh := max(tokens.Input-cached, 0)
	dollars := float64(fresh)*price.Input + float64(cached)*cachedPrice + float64(tokens.Output)*price.Output

	return dollars / tokensPerPrice, true
}
