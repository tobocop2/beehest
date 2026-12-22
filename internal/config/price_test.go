package config_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestLoadFolder_EachPriceCallDeclaresThePriceOfOneModel(t *testing.T) {
	t.Parallel()

	cfg, problems := loadRunnersText(t, `price(model = "myhost/local-coder", input = 0, output = 0)
price(model = "vendor/big", input = 3, cached_input = 0.3, output = 15)
`)

	require.Empty(t, problems)
	assert.Equal(t, map[string]model.Price{
		"myhost/local-coder": {},
		"vendor/big":         {Input: 3, CachedInput: 0.3, Output: 15},
	}, cfg.Prices)
}

func TestLoadFolder_ARunnersFileWithNoPriceCallDeclaresNoPrice(t *testing.T) {
	t.Parallel()

	cfg, problems := loadRunnersText(t, goodRunner)

	require.Empty(t, problems)
	assert.Empty(t, cfg.Prices)
}

func TestLoadFolder_ABadPriceCallIsRefusedAndNamesTheModelAndTheArgument(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name, text string
		want       []string
	}{
		{"negative_input", `price(model = "m/a", input = -1, output = 0)`, []string{"the price of the model `m/a`: `input` is -1", "a finite number, 0 or more"}},
		{"negative_cached_input", `price(model = "m/a", input = 0, cached_input = -1, output = 0)`, []string{"`m/a`: `cached_input` is -1"}},
		{"input_that_is_not_a_number", `price(model = "m/a", input = float("nan"), output = 0)`, []string{"`m/a`: `input` is NaN"}},
		{"infinite_output", `price(model = "m/a", input = 0, output = float("inf"))`, []string{"`m/a`: `output` is +Inf"}},
		{"model_declared_twice", "price(model = \"m/a\", input = 0, output = 0)\nprice(model = \"m/a\", input = 1, output = 2)", []string{"runners.star:2:6: the model `m/a` has two price calls. Keep one."}},
		{"empty_model", `price(model = "", input = 0, output = 0)`, []string{"`model` must be a non-empty string"}},
		{"missing_model", `price(input = 0, output = 0)`, []string{"price: missing argument for model"}},
		{"missing_input", `price(model = "m/a", output = 0)`, []string{"price: missing argument for input", "The call is for the model `m/a`."}},
		{"missing_output", `price(model = "m/a", input = 0)`, []string{"price: missing argument for output", "The call is for the model `m/a`."}},
		{"unknown_argument", `price(model = "m/a", input = 0, output = 0, outptu = 1)`, []string{`unexpected keyword argument "outptu"`, "The call is for the model `m/a`."}},
		{"price_of_the_wrong_type", `price(model = "m/a", input = "3", output = 0)`, []string{`for parameter "input": got string`, "The call is for the model `m/a`."}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			_, problems := loadRunnersText(t, c.text)

			require.Len(t, problems, 1)

			for _, want := range c.want {
				require.ErrorContains(t, problems[0], want)
			}
		})
	}
}

func TestLoadFolder_AProjectFileTakesNoPriceCall(t *testing.T) {
	t.Parallel()

	_, problems := loadProjectText(t, `price(model = "m/a", input = 0, output = 0)`)

	require.NotEmpty(t, problems)
	require.ErrorContains(t, problems[0], "undefined: price")
}
