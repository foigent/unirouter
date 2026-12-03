package enterprisefinance

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/uniroute/unirouter/internal/endpointprotocol"
	"github.com/uniroute/unirouter/internal/money"
)

func TestCustomerMediaAuthorizationRequiresAllExactMeters(t *testing.T) {
	scope, ok := MediaPriceInput("image_to_text", endpointprotocol.ProfileGLMOCR, "1.0.0",
		endpointprotocol.GLMOCR, "cn", "glm", endpointprotocol.GLMChinaMediaOrigin)
	require.True(t, ok)
	rate := func(meter, amount, denominator string) RateComponent {
		return RateComponent{Meter: meter, UnitQuantity: denominator, Amount: Amount{ValueMinor: amount, Currency: "CNY", Scale: requestPricingScale}}
	}
	input := rate("input_tokens", "1", "2")
	output := rate("output_tokens", "1", "2")
	meters, components, hold, err := CustomerMediaAuthorization(scope, []RateComponent{output, input})
	require.NoError(t, err)
	require.Equal(t, endpointprotocol.UnitInputTokens, meters[0].Class)
	require.Equal(t, endpointprotocol.UnitOutputTokens, meters[1].Class)
	require.EqualValues(t, 100_000, hold)
	components[0].Quantity, components[1].Quantity = 1, 1
	cost, err := money.CalculateUnits(components...)
	require.NoError(t, err)
	require.EqualValues(t, 1, cost.TotalMicros, "round the exact aggregate only once")

	for _, rates := range [][]RateComponent{{input}, {input, input}, {input, rate("input_audio_milliseconds", "1", "1")}} {
		_, _, _, err := CustomerMediaAuthorization(scope, rates)
		require.Error(t, err)
	}
	input = rate("input_tokens", "60000000000000", "1")
	output = rate("output_tokens", "60000000000000", "1")
	_, _, _, err = CustomerMediaAuthorization(scope, []RateComponent{input, output})
	require.ErrorIs(t, err, money.ErrOverflow, "each ceiling fits separately, the cash sum does not")
	for _, providerURL := range []string{"https://example.invalid", endpointprotocol.GLMChinaMediaOrigin + "/api/paas/v4"} {
		_, ok := MediaPriceInput("image_to_text", endpointprotocol.ProfileGLMOCR, "1.0.0", endpointprotocol.GLMOCR,
			"cn", "glm", providerURL)
		require.False(t, ok)
	}
}
